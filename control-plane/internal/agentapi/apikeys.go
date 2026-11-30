package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/secrets"
)

// API keys without the agent holding them (docs/agents.md, API keys): an
// agent calls a service as http://<name>.key.garrison/<path>, through the
// proxy, and the proxy sends the request on to the site of the unit's key
// apikey-<name>, over HTTPS, with the key in its header. The unit's
// apikeys.yaml says which agent may, for whose requests, and which methods
// and paths. The key never enters the sandbox, so a page that tricks the
// agent cannot make it send the key anywhere.

// KeyDomain is the made-up domain of the keyed services.
const KeyDomain = "key.garrison"

// APIKeysFile in a unit's config names who may use its API keys.
const APIKeysFile = "apikeys.yaml"

// KeyUse is one entry of apikeys.yaml.
type KeyUse struct {
	Key        string   `yaml:"key"`        // the secret apikey-<key>
	Agent      string   `yaml:"agent"`      // one of garrison's agents
	For        string   `yaml:"for"`        // admins, members (default) or everyone
	Unattended bool     `yaml:"unattended"` // routines may use it too
	Methods    []string `yaml:"methods"`    // e.g. [GET]; empty: GET and HEAD
	Paths      []string `yaml:"paths"`      // e.g. [/repos/me/app/**]; empty: every path
}

// ParseKeyUses reads apikeys.yaml.
func ParseKeyUses(data string) ([]KeyUse, error) {
	var uses []KeyUse
	if err := yaml.Unmarshal([]byte(data), &uses); err != nil {
		return nil, fmt.Errorf("%s: %w", APIKeysFile, err)
	}
	for i, u := range uses {
		if !secrets.APIKeyName.MatchString(u.Key) || u.Agent == "" {
			return nil, fmt.Errorf("%s: [%d]: needs key (a name of a secret apikey-<name>) and agent", APIKeysFile, i)
		}
		switch u.For {
		case "":
			uses[i].For = agents.ForMembers
		case agents.ForAdmins, agents.ForMembers, agents.ForEveryone:
		default:
			return nil, fmt.Errorf("%s: [%d]: for is admins, members or everyone, not %q", APIKeysFile, i, u.For)
		}
		if len(u.Methods) == 0 {
			uses[i].Methods = []string{http.MethodGet, http.MethodHead}
		}
		for j, m := range uses[i].Methods {
			uses[i].Methods[j] = strings.ToUpper(m)
		}
		for _, p := range u.Paths {
			if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
				return nil, fmt.Errorf("%s: [%d]: paths start with /, e.g. /repos/me/app/**", APIKeysFile, i)
			}
		}
	}
	return uses, nil
}

// allows tells whether u lets method reach p: a path matches one of
// u.Paths, where a final /** stands for anything below.
func (u KeyUse) allows(method, p string) bool {
	if !slices.Contains(u.Methods, method) {
		return false
	}
	if len(u.Paths) == 0 {
		return true
	}
	p = path.Clean("/" + p)
	for _, want := range u.Paths {
		if base, ok := strings.CutSuffix(want, "/**"); ok {
			if p == base || strings.HasPrefix(p, base+"/") {
				return true
			}
		} else if ok, _ := path.Match(want, p); ok {
			return true
		}
	}
	return false
}

// keyHost is the key a plain proxy request names, as <name>.key.garrison.
func keyHost(r *http.Request) (string, bool) {
	if r.Method == http.MethodConnect || r.URL.Host == "" {
		return "", false
	}
	name, ok := strings.CutSuffix(strings.ToLower(r.URL.Hostname()), "."+KeyDomain)
	return name, ok && secrets.APIKeyName.MatchString(name)
}

// keyed sends r on to the site of the key name of the caller's unit, with
// the key, if the unit's apikeys.yaml lets the caller's agent, for its
// person, use it for this method and path.
func (p *InternetProxy) keyed(w http.ResponseWriter, r *http.Request, c sandbox.Caller, name string) {
	k, why := p.keyFor(r.Context(), c, name, r.Method, r.URL.Path)
	if why != "" {
		log.Printf("agents: key: %s: %s: %s %s%s refused: %s", c.Person, c.Agent, r.Method, name, r.URL.Path, why)
		http.Error(w, "refused by Garrison: "+why, http.StatusForbidden)
		return
	}
	log.Printf("agents: key: %s: %s: %s %s%s, with the key %s", c.Person, c.Agent, r.Method, k.Host(), r.URL.Path, name)
	out, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimRight(k.Site, "/")+r.URL.RequestURI(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for h, v := range r.Header {
		switch strings.ToLower(h) {
		case "proxy-authorization", "authorization", "cookie", "host", strings.ToLower(k.Header):
			continue // the sandbox's own never go out
		}
		out.Header[h] = v
	}
	out.Header.Set(k.Header, k.Value)
	t := &http.Transport{DialContext: p.dial, ResponseHeaderTimeout: time.Minute, ForceAttemptHTTP2: true, TLSClientConfig: p.keyTLS}
	defer t.CloseIdleConnections()
	resp, err := t.RoundTrip(out)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errNotPublic) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	defer resp.Body.Close()
	for h, v := range resp.Header {
		w.Header()[h] = v
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// keyFor is the key name of c's unit, if c may use it for method and
// path; else why not.
func (p *InternetProxy) keyFor(ctx context.Context, c sandbox.Caller, name, method, reqPath string) (secrets.APIKey, string) {
	if p.KeysDir == "" {
		return secrets.APIKey{}, "this installation keeps no API keys"
	}
	unit, agentName, ok := strings.Cut(c.Agent, "/")
	if !ok || p.Server.Gitea == nil {
		return secrets.APIKey{}, "keys are for agents"
	}
	raw, err := p.Server.Gitea.File(ctx, unit, "config", APIKeysFile)
	if err != nil {
		return secrets.APIKey{}, "its unit's apikeys.yaml cannot be read"
	}
	uses, err := ParseKeyUses(raw)
	if err != nil {
		return secrets.APIKey{}, err.Error()
	}
	person := c.Person
	unattended := c.Run.Unattended
	role, err := p.Server.Gitea.Role(ctx, unit, person)
	if err != nil {
		return secrets.APIKey{}, "whose request it is cannot be told"
	}
	var use *KeyUse
	for i, u := range uses {
		if u.Key != name || agents.NameOf(u.Agent) != agentName || (unattended && !u.Unattended) {
			continue
		}
		switch u.For {
		case agents.ForEveryone:
		case agents.ForAdmins:
			if role != "admin" {
				continue
			}
		default:
			if role != "admin" && role != "member" {
				continue
			}
		}
		use = &uses[i]
		if use.allows(method, reqPath) {
			break
		}
	}
	switch {
	case use == nil:
		return secrets.APIKey{}, fmt.Sprintf("%s may not use the key %s of %s for %s: %s in %s/config does not allow it; an admin of %s can add it", agentName, name, unit, person, APIKeysFile, unit, unit)
	case !use.allows(method, reqPath):
		return secrets.APIKey{}, fmt.Sprintf("the key %s of %s is for %s on %s, not %s %s", name, unit, strings.Join(use.Methods, ", "), pathsOf(*use), method, reqPath)
	}
	data, err := os.ReadFile(filepath.Join(p.KeysDir, unit, name+".json"))
	if err != nil {
		return secrets.APIKey{}, fmt.Sprintf("%s has no API key %s: an admin sets it on the dashboard's Secrets page", unit, name)
	}
	var k secrets.APIKey
	if json.Unmarshal(data, &k) != nil || k.Host() == "" {
		return secrets.APIKey{}, fmt.Sprintf("the key %s of %s cannot be read", name, unit)
	}
	return k, ""
}

func pathsOf(u KeyUse) string {
	if len(u.Paths) == 0 {
		return "every path"
	}
	return strings.Join(u.Paths, ", ")
}
