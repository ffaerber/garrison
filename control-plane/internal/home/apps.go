package home

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"garrison/control-plane/internal/kube"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/health"
)

// Apps says what runs behind which address: health.Kubernetes.Apps, read
// from the deployer.
type Apps interface {
	Apps(ctx context.Context) ([]health.App, error)
}

// RemoteApps reads the apps from the deployer at base (e.g.
// http://deployer:8090), at most every 10 seconds: the page and the API are
// asked often, and the list changes only with a deploy.
func RemoteApps(base string) Apps {
	return &remoteApps{url: strings.TrimSuffix(base, "/") + "/apps", client: &http.Client{Timeout: 15 * time.Second}}
}

type remoteApps struct {
	url    string
	client *http.Client

	mu   sync.Mutex
	at   time.Time
	apps []health.App
}

func (r *remoteApps) Apps(ctx context.Context) ([]health.App, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.at.IsZero() && time.Since(r.at) < 10*time.Second {
		return r.apps, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the deployer answered %s", resp.Status)
	}
	var apps []health.App
	if err := json.NewDecoder(resp.Body).Decode(&apps); err != nil {
		return nil, fmt.Errorf("the deployer's apps: %w", err)
	}
	r.apps, r.at = apps, time.Now()
	return apps, nil
}

// SeesApp tells whether the person may see a unit's app on the list: the
// platform's are everyone's; a unit's are for those who may read its config,
// which is everyone signed in for a public unit and its people for a
// private one.
func SeesApp(v events.Visibility, unit string) bool {
	return v.All || unit == agents.PlatformUnit || v.Members[unit] || v.Repos[unit+"/config"]
}

// appView is one app on the page and in the API: its addresses as links.
type appView struct {
	Unit        string   `json:"unit"`
	App         string   `json:"app"`
	Environment string   `json:"environment"`
	URLs        []string `json:"urls"`
	Desired     int      `json:"desired"`
	Running     int      `json:"running"`
	State       string   `json:"state"` // up, starting or down
	Stack       string   `json:"stack"` // the environment's stack name
	// Snapshot: this person may take a snapshot of it (a person of the unit,
	// or a root admin; not the platform's own).
	Snapshot bool `json:"snapshot"`
	// VMs are the environment's virtual machines, and Screen whether this
	// person may open their screens (MaySeeScreen).
	VMs    []kube.VM `json:"vms,omitempty"`
	Screen bool      `json:"screen,omitempty"`
	// Access is who may open it: unit (its people), people (with an account), signup or
	// everyone.
	Access string `json:"access"`
	// Share: this person may make links that open it without an account,
	// and Links are those that work now, for the same people (sharing.go).
	Share bool       `json:"share,omitempty"`
	Links []linkView `json:"links,omitempty"`
	// Files: a link may also open one file of it alone.
	Files bool `json:"files,omitempty"`
}

// visibleApps are the apps this person may see, with their state.
func (s *Server) visibleApps(ctx context.Context, v events.Visibility) ([]appView, error) {
	apps, err := s.Apps.Apps(ctx)
	if err != nil {
		return nil, err
	}
	links := s.linksOf(ctx, v)
	out := []appView{}
	for _, a := range apps {
		if !SeesApp(v, a.Unit) {
			continue
		}
		view := appView{Unit: a.Unit, App: a.App, Environment: a.Environment, Desired: a.Desired, Running: a.Running, Stack: a.Stack,
			Snapshot: s.Snapshots != nil && a.Unit != agents.PlatformUnit && (v.All || v.Members[a.Unit])}
		if view.Access = a.Access; view.Access == "" {
			view.Access = "everyone"
		}
		if view.Share = s.Links != nil && mayShare(v, a); view.Share {
			view.Links, view.Files = links[a.Unit+"/"+a.App], a.Files
		}
		for _, h := range s.ownFirst(a.Hosts) {
			view.URLs = append(view.URLs, "https://"+h+"/")
		}
		switch {
		case a.Desired > 0 && a.Running >= a.Desired:
			view.State = "up"
		case a.Running > 0:
			view.State = "starting"
		default:
			view.State = "down"
		}
		out = append(out, view)
	}
	s.withVMs(ctx, out, v)
	return out, nil
}

// Snapshots takes a snapshot of an environment on request: the deployer's.
type Snapshots interface {
	Snapshot(ctx context.Context, unit, stack, by string) (string, error)
}

// takeSnapshot takes a snapshot of an environment (unit, stack), for a
// person of its unit or a root admin, and says what it did.
func (s *Server) takeSnapshot(ctx context.Context, v events.Visibility, unit, stack string) (string, error) {
	if unit == agents.PlatformUnit || !(v.All || v.Members[unit]) {
		return "", refusal{http.StatusForbidden, "only the people of a unit, and root admins, take its snapshots"}
	}
	name, err := s.Snapshots.Snapshot(ctx, unit, stack, v.Person)
	switch {
	case err != nil:
		log.Printf("home: %s: snapshot of %s/%s: %v", v.Person, unit, stack, err)
		return "", err
	case name == "":
		return stack + " holds no data, so there is nothing to snapshot.", nil
	}
	return fmt.Sprintf("Took the snapshot %s of %s. It is kept with the others, and a restore can go back to it.", name, stack), nil
}

// RemoteSnapshots asks the deployer, with the service key.
func RemoteSnapshots(deployer, key string) Snapshots {
	return remoteSnapshots{url: strings.TrimSuffix(deployer, "/"), key: key}
}

type remoteSnapshots struct{ url, key string }

func (d remoteSnapshots) Snapshot(ctx context.Context, unit, stack, by string) (string, error) {
	body, _ := json.Marshal(map[string]string{"by": by})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url+"/snapshots/"+url.PathEscape(unit)+"/"+url.PathEscape(stack), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Garrison-Service", d.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var out struct {
		Snapshot string `json:"snapshot"`
	}
	return out.Snapshot, json.Unmarshal(data, &out)
}

func (s *Server) apiApps(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	apps, err := s.visibleApps(r.Context(), v)
	if err != nil {
		log.Printf("home: api apps: %v", err)
		http.Error(w, "the list of apps cannot be read right now", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, apps)
}
