// Package kube talks to the Kubernetes API from a pod, with its service
// account's token, for what kubectl cannot do: a VM's screen, a WebSocket
// that the API passes on between the browser and KubeVirt.
package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Client is the Kubernetes API as one service account sees it.
type Client struct {
	URL       *url.URL          // the API server, https://host:port
	TokenFile string            // read for every request: Kubernetes renews it
	Transport http.RoundTripper // trusting the cluster's CA
}

// InCluster is the client of the pod's service account, whose token and CA
// are in dir (token, ca.crt; where kubectl looks for them,
// /var/run/secrets/kubernetes.io/serviceaccount, unless mounted elsewhere),
// at the API server Kubernetes names in the pod's environment.
func InCluster(dir string) (*Client, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not in a pod: KUBERNETES_SERVICE_HOST is not set")
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%s/ca.crt holds no certificate", dir)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	// HTTP/1.1 only: a WebSocket's upgrade does not pass over HTTP/2.
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &Client{URL: &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}, TokenFile: filepath.Join(dir, "token"), Transport: tr}, nil
}

// Proxy passes a request on to path at the API server, as the service
// account: a WebSocket's upgrade too, and then its frames both ways. What
// the browser sent to sign in (cookies, its Authorization) does not go on.
func (c *Client) Proxy(path string) http.Handler {
	return &httputil.ReverseProxy{
		Transport: c.Transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = c.at(path)
			r.Out.Host = c.URL.Host
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Authorization")
			for h := range r.Out.Header {
				// The sign-in's headers (Traefik's forward auth) are the
				// browser's, not for Kubernetes.
				if strings.HasPrefix(strings.ToLower(h), "x-") {
					r.Out.Header.Del(h)
				}
			}
			if token, err := os.ReadFile(c.TokenFile); err == nil {
				r.Out.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
			}
		},
	}
}

// at is path at the API server. (url.JoinPath drops the leading slash of a
// URL without a path: "GET x".)
func (c *Client) at(path string) *url.URL {
	u := *c.URL
	u.Path = path
	return &u
}

// Get reads path at the API server, as the service account.
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, "", nil)
}

// do sends a request to the API server as the service account, with body
// of the content type ctype, and returns the answer's body; an error for
// any answer but 200.
func (c *Client) do(ctx context.Context, method, path, ctype string, body []byte) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.at(path).String(), rd)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	token, err := os.ReadFile(c.TokenFile)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	resp, err := (&http.Client{Transport: c.Transport, Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("%s %s: %s: %.200s", method, path, resp.Status, out)
	}
	return out, nil
}

// VM is a virtual machine (KubeVirt) as the apps list it.
type VM struct {
	Namespace string `json:"-"`
	Name      string `json:"name"`
	// Status is KubeVirt's, in its words: Running, Starting, Stopped,
	// Provisioning (while CDI copies its disk in), ErrorUnschedulable...
	Status string `json:"status"`
	Ready  bool   `json:"ready"`
	// Stopped is who stopped it in the app, and when ("alice
	// 2026-12-14T10:00:00Z"); empty if it was not. The deployer keeps such a
	// VM stopped (StoppedAnnotation) until it is started again.
	Stopped string `json:"stopped,omitempty"`
}

// StoppedAnnotation marks a VM a person stopped: the deployer keeps it
// halted at every deploy until someone starts it again.
const StoppedAnnotation = "garrison.io/stopped"

// VMActions are what a person may do with a VM in the app.
var VMActions = []string{"start", "stop", "restart"}

// VMAction starts, stops or restarts the VM ns/vm, for by, through
// KubeVirt's subresources. Stop marks it (StoppedAnnotation), start
// unmarks it, before KubeVirt is told.
func (c *Client) VMAction(ctx context.Context, ns, vm, action, by string, now time.Time) error {
	path := "/apis/kubevirt.io/v1/namespaces/" + url.PathEscape(ns) + "/virtualmachines/" + url.PathEscape(vm)
	var mark any
	switch action {
	case "stop":
		mark = by + " " + now.UTC().Format(time.RFC3339)
	case "start":
		mark = nil
	case "restart":
	default:
		return fmt.Errorf("no such action %q", action)
	}
	if action != "restart" {
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{StoppedAnnotation: mark}}})
		if _, err := c.do(ctx, http.MethodPatch, path, "application/merge-patch+json", patch); err != nil {
			return err
		}
	}
	_, err := c.do(ctx, http.MethodPut, "/apis/subresources.kubevirt.io/v1/namespaces/"+url.PathEscape(ns)+"/virtualmachines/"+url.PathEscape(vm)+"/"+action, "application/json", []byte("{}"))
	return err
}

// VMs are the VMs of every namespace; none where KubeVirt is not installed.
func (c *Client) VMs(ctx context.Context) ([]VM, error) {
	body, err := c.Get(ctx, "/apis/kubevirt.io/v1/virtualmachines")
	if err != nil {
		if strings.Contains(err.Error(), "404 Not Found") {
			return nil, nil
		}
		return nil, err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name, Namespace string
				Annotations     map[string]string
			}
			Status struct {
				PrintableStatus string
				Ready           bool
			}
		}
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	var out []VM
	for _, v := range list.Items {
		out = append(out, VM{Namespace: v.Metadata.Namespace, Name: v.Metadata.Name, Status: v.Status.PrintableStatus, Ready: v.Status.Ready,
			Stopped: v.Metadata.Annotations[StoppedAnnotation]})
	}
	return out, nil
}

// Console is the VM's serial console over a WebSocket (subprotocol
// plain.kubevirt.io: the bytes as they are), passed on as the service
// account.
func (c *Client) Console(ns, vm string) http.Handler {
	return c.Proxy("/apis/subresources.kubevirt.io/v1/namespaces/" + url.PathEscape(ns) + "/virtualmachineinstances/" + url.PathEscape(vm) + "/console")
}

// Screen is the VM's screen, KubeVirt's VNC over a WebSocket (subprotocol
// plain.kubevirt.io: RFB as it is), passed on as the service account.
func (c *Client) Screen(ns, vm string) http.Handler {
	return c.Proxy("/apis/subresources.kubevirt.io/v1/namespaces/" + url.PathEscape(ns) + "/virtualmachineinstances/" + url.PathEscape(vm) + "/vnc")
}
