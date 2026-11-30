package agentapi

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

func TestAnAgentUsesAKeyItNeverSees(t *testing.T) {
	var got http.Header
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, "repos of "+r.URL.Path)
	}))
	defer api.Close()
	uses := "- key: github\n  agent: coder\n  methods: [GET]\n  paths: [/repos/todo/**]\n"
	gitea := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/repos/todo/config/raw/apikeys.yaml":
			io.WriteString(w, uses)
		case "/api/v1/repos/todo/config/raw/members.yaml":
			io.WriteString(w, "admins: [alice]\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer gitea.Close()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "todo"), 0o700)
	os.WriteFile(filepath.Join(dir, "todo", "github.json"), []byte(`{"site":"`+api.URL+`","header":"Authorization","value":"Bearer s3cret"}`), 0o600)
	pool := api.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	p := &InternetProxy{Server: &Server{Gitea: &gateway.Gitea{URL: gitea.URL, User: "admin", Password: "pw"}}, KeysDir: dir, AnyPort: true,
		Allowed: func(netip.Addr) bool { return true }, keyTLS: &tls.Config{RootCAs: pool}}
	call := func(agent, person, method, path string) (int, string) {
		r := httptest.NewRequest(method, "http://github.key.garrison"+path, nil)
		r.Header.Set("Authorization", "Bearer the-sandbox-made-this-up")
		w := httptest.NewRecorder()
		p.keyed(w, r, sandbox.Caller{Agent: agent, Person: person}, "github")
		return w.Code, w.Body.String()
	}
	code, body := call("todo/coder", "alice", http.MethodGet, "/repos/todo/app")
	if code != 200 || body != "repos of /repos/todo/app" || got.Get("Authorization") != "Bearer s3cret" {
		t.Fatalf("allowed: %d %q, header %q", code, body, got.Get("Authorization"))
	}
	for _, c := range []struct{ agent, person, method, path, why string }{
		{"todo/coder", "alice", http.MethodPost, "/repos/todo/app", "for GET on /repos/todo/**, not POST"},
		{"todo/coder", "alice", http.MethodGet, "/repos/other/app", "not GET /repos/other/app"},
		{"todo/coder", "alice", http.MethodGet, "/repos/todo/../other", "not GET"},
		{"todo/scout", "alice", http.MethodGet, "/repos/todo/app", "scout may not use the key github of todo"},
		{"todo/coder", "mallory", http.MethodGet, "/repos/todo/app", "may not use the key github of todo for mallory"},
	} {
		if code, body := call(c.agent, c.person, c.method, c.path); code != http.StatusForbidden || !strings.Contains(body, c.why) {
			t.Errorf("%s %s %s %s: %d %q", c.agent, c.person, c.method, c.path, code, body)
		}
	}
}

func TestKeyUses(t *testing.T) {
	uses, err := ParseKeyUses("- key: github\n  agent: coder\n")
	if err != nil || uses[0].For != "members" || strings.Join(uses[0].Methods, ",") != "GET,HEAD" {
		t.Fatalf("%+v %v", uses, err)
	}
	for _, bad := range []string{"- agent: coder\n", "- key: g\n  agent: coder\n  paths: [repos]\n", "- key: g\n  agent: coder\n  for: all\n"} {
		if _, err := ParseKeyUses(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
