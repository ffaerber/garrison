package agentapi

import (
	"context"
	"crypto/hmac"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// InternetProxy is the sandboxes' only way out: an HTTP proxy (CONNECT for
// HTTPS, plain requests for HTTP) on the sandboxes' internal network. A
// sandbox names itself with its token, which counts only during a turn, and
// reaches what its agent's internet allows (agent.yaml), only on ports 80
// and 443, and never an address that is not public: not the home network,
// not the platform's services, not this machine.
type InternetProxy struct {
	Server *Server
	// Private tells whether an agent works on private repos; nil: the
	// server's Git server, or none are.
	Private func(context.Context, *agents.Agent) (bool, error)
	// Allowed tells whether an address may be dialled; nil: Public.
	Allowed func(netip.Addr) bool
	// AnyPort lets every port through, not only 80 and 443 (tests).
	AnyPort bool
	// Tunnel is how long a CONNECT may stay open at most.
	Tunnel time.Duration
	// KeysDir holds the units' API keys, <unit>/<name>.json, which the
	// deployer writes (apikeys.go); empty: none.
	KeysDir string
	// keyTLS verifies the keys' sites; nil: the system's roots (tests set it).
	keyTLS *tls.Config
}

func (p *InternetProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, ok := p.caller(r)
	if !ok {
		w.Header().Set("Proxy-Authenticate", `Basic realm="garrison sandbox"`)
		http.Error(w, "not a sandbox in a turn", http.StatusProxyAuthRequired)
		return
	}
	if name, ok := keyHost(r); ok {
		p.keyed(w, r, c, name)
		return
	}
	target, err := p.target(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if why := p.refuse(r.Context(), c, target); why != "" {
		log.Printf("agents: internet: %s: %s: %s refused: %s", c.Person, c.Agent, target, why)
		http.Error(w, "refused by Garrison: "+why, http.StatusForbidden)
		return
	}
	log.Printf("agents: internet: %s: %s: %s %s", c.Person, c.Agent, r.Method, target)
	who := c.Person + ": " + c.Agent
	if r.Method == http.MethodConnect {
		p.tunnel(w, r, target, who)
		return
	}
	p.forward(w, r, target, who)
}

func (p *InternetProxy) caller(r *http.Request) (sandbox.Caller, bool) {
	raw, ok := strings.CutPrefix(r.Header.Get("Proxy-Authorization"), "Basic ")
	if !ok {
		return sandbox.Caller{}, false
	}
	dec, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return sandbox.Caller{}, false
	}
	user, token, _ := strings.Cut(string(dec), ":")
	if p.Server.Sandboxes != nil {
		if c, ok := p.Server.Sandboxes.Caller(token); ok {
			return c, true
		}
	}
	// The gateway's browser for the public web, as the agent browsing.
	if key := p.Server.Gateway; key != nil && key.ServiceKey != "" && user != "" &&
		hmac.Equal([]byte(token), []byte(gateway.BrowserProxyPassword(key.ServiceKey, user))) {
		return sandbox.Caller{Agent: user, Person: "browser"}, true
	}
	return sandbox.Caller{}, false
}

// target is host:port of the request.
func (p *InternetProxy) target(r *http.Request) (string, error) {
	if r.Method == http.MethodConnect {
		host, port, err := net.SplitHostPort(r.Host)
		if err != nil || host == "" {
			return "", fmt.Errorf("CONNECT needs host:port")
		}
		return net.JoinHostPort(strings.ToLower(host), port), nil
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		return "", fmt.Errorf("not a proxy request: use this as HTTP_PROXY and HTTPS_PROXY")
	}
	host, port := r.URL.Hostname(), r.URL.Port()
	if port == "" {
		port = "80"
	}
	return net.JoinHostPort(strings.ToLower(host), port), nil
}

// refuse says why the caller's agent may not reach target, or "".
func (p *InternetProxy) refuse(ctx context.Context, c sandbox.Caller, target string) string {
	host, port, _ := net.SplitHostPort(target)
	if port != "443" && port != "80" && !p.AnyPort {
		return "only ports 80 and 443"
	}
	a, ok, err := p.Server.Agents.Get(ctx, c.Agent)
	if err != nil || !ok {
		return "the agent is not known"
	}
	internet := a.Internet
	if internet.Wide() {
		private := p.Private
		if private == nil && p.Server.Git != nil {
			private = p.Server.Git.AgentPrivate
		}
		if private != nil {
			// A failed check counts as private.
			if yes, err := private(ctx, &a); yes || err != nil {
				internet = internet.Narrowed()
			}
		}
	}
	if _, err := netip.ParseAddr(host); err == nil && !internet.All {
		return "addresses only with internet: all; use the host's name"
	}
	if !internet.Allows(host) {
		return fmt.Sprintf("ask a root admin to add %s to %s's internet in garrison/config; it reaches %s", host, a.Name, internet)
	}
	return ""
}

// Public is whether an address is on the internet: not loopback, private,
// link-local, shared (CGNAT), multicast or otherwise reserved. An IPv6
// address that stands for an IPv4 one (NAT64, 6to4) is as public as that
// one: on a network that translates them, 64:ff9b::10.0.0.1 is 10.0.0.1.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	if v4, ok := carried(a); ok {
		return Public(v4)
	}
	return true
}

// IPv6 ranges whose addresses carry the IPv4 address they reach.
var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96") // RFC 6052: in the last 32 bits
	sixToFour = netip.MustParsePrefix("2002::/16")    // RFC 3056: in the 32 bits after the prefix
)

// carried is the IPv4 address an IPv6 address stands for, if it does.
func carried(a netip.Addr) (netip.Addr, bool) {
	b := a.As16()
	switch {
	case !a.Is6():
	case nat64.Contains(a):
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case sixToFour.Contains(a):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	return netip.Addr{}, false
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space, e.g. Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"), // IPv4-compatible, long deprecated: ::10.0.0.1
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"), // Teredo, which tunnels to IPv4 addresses
	netip.MustParsePrefix("2001:db8::/32"),
}

var errNotPublic = errors.New("not a public address")

// PublicOr allows the public addresses and those of the ranges given in
// also, a list of CIDRs separated by commas or spaces, e.g. a test's fake
// web site in the cluster (INTERNET_ALLOW in install.env). Never set on a
// real installation: it opens those addresses to every agent that reaches
// the whole internet.
func PublicOr(also string) (func(netip.Addr) bool, []netip.Prefix, error) {
	var ranges []netip.Prefix
	for _, f := range strings.FieldsFunc(also, func(r rune) bool { return r == ',' || r == ' ' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, nil, fmt.Errorf("INTERNET_ALLOW: %q is not a CIDR like 10.43.0.0/16", f)
		}
		ranges = append(ranges, p.Masked())
	}
	return func(a netip.Addr) bool {
		a = a.Unmap()
		for _, p := range ranges {
			if p.Contains(a) {
				return true
			}
		}
		return Public(a)
	}, ranges, nil
}

// dial connects to target, checking the address it actually connects to,
// so a name that resolves to the home network is refused too.
func (p *InternetProxy) dial(ctx context.Context, network, target string) (net.Conn, error) {
	allowed := p.Allowed
	if allowed == nil {
		allowed = Public
	}
	d := net.Dialer{
		Timeout: 15 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !allowed(ap.Addr()) {
				return fmt.Errorf("%s: %w", address, errNotPublic)
			}
			return nil
		},
	}
	return d.DialContext(ctx, network, target)
}

func (p *InternetProxy) tunnel(w http.ResponseWriter, r *http.Request, target, who string) {
	up, err := p.dial(r.Context(), "tcp", target)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errNotPublic) {
			status = http.StatusForbidden
			log.Printf("agents: internet: %s: %s refused: not a public address", who, target)
		}
		http.Error(w, err.Error(), status)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "cannot tunnel", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	limit := p.Tunnel
	if limit <= 0 {
		limit = time.Hour
	}
	deadline := time.Now().Add(limit)
	up.SetDeadline(deadline)
	down.SetDeadline(deadline)
	down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	done := make(chan struct{}, 2)
	go func() {
		// What the client sent after its request, then the rest.
		if n := buf.Reader.Buffered(); n > 0 {
			data, _ := buf.Reader.Peek(n)
			up.Write(data)
		}
		io.Copy(up, down)
		if c, ok := up.(interface{ CloseWrite() error }); ok {
			c.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		io.Copy(down, up)
		if c, ok := down.(interface{ CloseWrite() error }); ok {
			c.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
	up.Close()
	down.Close()
}

// hop are the headers of one connection, not passed on.
var hop = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func (p *InternetProxy) forward(w http.ResponseWriter, r *http.Request, target, who string) {
	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range hop {
		out.Header.Del(h)
	}
	t := &http.Transport{DialContext: p.dial, Proxy: nil, ResponseHeaderTimeout: time.Minute}
	defer t.CloseIdleConnections()
	resp, err := t.RoundTrip(out)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errNotPublic) {
			status = http.StatusForbidden
			log.Printf("agents: internet: %s: %s refused: not a public address", who, target)
		}
		http.Error(w, err.Error(), status)
		return
	}
	defer resp.Body.Close()
	for _, h := range hop {
		resp.Header.Del(h)
	}
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
