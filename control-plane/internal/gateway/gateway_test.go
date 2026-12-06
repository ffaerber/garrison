package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
)

// fakeGitea answers like Gitea: alice may write to garrison, bob may only read.
type fakeGitea struct {
	mu      sync.Mutex
	prs     int
	sudo    []string
	heads   []string         // branches of open pull requests
	patches []map[string]any // diffpatch requests
	// routines is homepage's routines.yaml, if set; commits are the
	// multi-file commits proposed.
	routines string
	commits  []map[string]any
	closed   []string // pull requests closed and branches deleted
}

func (f *fakeGitea) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "pw" {
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	as := r.Header.Get("Sudo")
	f.sudo = append(f.sudo, as)
	if r.Method != http.MethodGet && as != "alice" {
		http.Error(w, `{"message":"forbidden"}`, http.StatusForbidden)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case p == "/repos/homepage/config" && r.Method == http.MethodGet:
		fmt.Fprintf(w, `{"permissions":{"push":%v}}`, as == "alice")
	case p == "/repos/homepage/config/raw/routines.yaml" && f.routines != "":
		io.WriteString(w, f.routines)
	case p == "/repos/homepage/config/contents/routines.yaml" && f.routines != "", p == "/repos/homepage/config/contents/grants.yaml":
		io.WriteString(w, `{"sha":"s-`+path.Base(p)+`"}`)
	case p == "/repos/homepage/config/contents" && r.Method == http.MethodPost:
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.commits = append(f.commits, body)
		io.WriteString(w, "{}")
	case p == "/repos/homepage/config/diffpatch":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.patches = append(f.patches, body)
		io.WriteString(w, "{}")
	case strings.HasPrefix(p, "/repos/homepage/config/pulls/") && r.Method == http.MethodPatch,
		strings.HasPrefix(p, "/repos/homepage/config/branches/") && r.Method == http.MethodDelete:
		f.closed = append(f.closed, r.Method+" "+path.Base(p))
		io.WriteString(w, "{}")
	case p == "/repos/homepage/config/pulls" && r.Method == http.MethodPost:
		f.prs++
		io.WriteString(w, `{"number":9,"html_url":"https://git.example.com/homepage/config/pulls/9"}`)
	case p == "/orgs":
		io.WriteString(w, `[{"username":"garrison","description":"the platform"},{"username":"homepage"}]`)
	case p == "/orgs/garrison" || p == "/orgs/homepage":
		io.WriteString(w, "{}")
	case p == "/orgs/garrison/repos":
		json.NewEncoder(w).Encode([]Repo{{Name: "grafana"}})
	case p == "/repos/garrison/grafana" && r.Method == http.MethodGet:
		fmt.Fprintf(w, `{"permissions":{"push":%v}}`, as == "alice")
	case p == "/repos/garrison/grafana/raw/compose.yaml":
		io.WriteString(w, "services: {}\n")
	case p == "/repos/garrison/grafana/contents/compose.yaml" && r.Method == http.MethodGet:
		io.WriteString(w, `{"sha":"abc"}`)
	case p == "/repos/garrison/grafana/contents/compose.yaml":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["branch"] != "main" || body["new_branch"] == "" {
			http.Error(w, `{"message":"must write to a new branch"}`, http.StatusBadRequest)
			return
		}
		io.WriteString(w, "{}")
	case p == "/repos/garrison/grafana/diffpatch":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.patches = append(f.patches, body)
		io.WriteString(w, "{}")
	case p == "/repos/garrison/grafana/pulls" && r.Method == http.MethodPost:
		var body struct{ Head string }
		json.NewDecoder(r.Body).Decode(&body)
		f.prs++
		f.heads = append(f.heads, body.Head)
		io.WriteString(w, `{"number":7,"html_url":"https://git.example.com/garrison/grafana/pulls/7"}`)
	case p == "/repos/garrison/grafana/pulls":
		var out []map[string]any
		for _, h := range f.heads {
			out = append(out, map[string]any{"number": 7, "html_url": "https://git.example.com/garrison/grafana/pulls/7", "head": map[string]any{"ref": h}})
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasSuffix(p, "/pulls"):
		io.WriteString(w, "[]")
	case p == "/users/alice":
		io.WriteString(w, `{"email":"alice@example.com"}`)
	case p == "/repos/homepage/site" && as == "":
		io.WriteString(w, `{"private":false}`)
	case p == "/repos/homepage/secret" && as == "":
		io.WriteString(w, `{"private":true}`)
	case p == "/repos/homepage/config/raw/members.yaml":
		io.WriteString(w, "admins: [alice]\nmembers: [bob]\n")
	// garrison/config has three agents, one of them broken, and a skill;
	// homepage gives marketing a grant.
	case p == "/repos/garrison/config/contents/agents":
		io.WriteString(w, `[{"name":"marketing","type":"dir"},{"name":"broken","type":"dir"},{"name":"operator","type":"dir"},{"name":"README.md","type":"file"}]`)
	case p == "/repos/garrison/config/raw/agents/marketing/agent.yaml":
		io.WriteString(w, "description: Media\ntools: [read_file]\n")
	case p == "/repos/garrison/config/raw/agents/marketing/prompt.md":
		io.WriteString(w, "You make media.\n")
	case p == "/repos/garrison/config/raw/agents/operator/agent.yaml":
		io.WriteString(w, "tools: all\n")
	case p == "/repos/garrison/config/raw/agents/operator/prompt.md":
		io.WriteString(w, "You operate.\n")
	case p == "/repos/garrison/config/raw/agents/broken/agent.yaml":
		io.WriteString(w, "tools: [rm_rf]\n")
	case p == "/repos/garrison/config/raw/agents/broken/prompt.md":
		io.WriteString(w, "x\n")
	// A chain of command: marketing leads, the operator proposes.
	case p == "/repos/garrison/config/contents/chains":
		io.WriteString(w, `[{"name":"shots.yaml","type":"file"},{"name":"pages.yaml","type":"file"},{"name":"README.md","type":"file"}]`)
	case p == "/repos/garrison/config/raw/chains/shots.yaml":
		io.WriteString(w, "description: Shots of the site\nwhen: someone asks for shots\nlead: marketing\nsteps:\n  - {agent: marketing, does: Look at the site.}\n  - {agent: operator, does: Propose the shots.}\n")
	// One that merges by itself: the operator merges.
	case p == "/repos/garrison/config/raw/chains/pages.yaml":
		io.WriteString(w, "description: Keeps a page current\nwhen: someone asks to keep a page current\nlead: marketing\nmerge: auto\nsteps:\n  - {agent: marketing, does: Look.}\n  - {agent: operator, does: Propose and merge.}\n")
	case p == "/repos/homepage/config/raw/grants.yaml":
		io.WriteString(w, "- {agent: marketing, repo: site, level: propose}\n")
	case p == "/repos/garrison/config/contents/agents/marketing/skills/thumbnail":
		io.WriteString(w, `[{"name":"SKILL.md","type":"file"},{"name":"frame.svg","type":"file"}]`)
	case p == "/repos/garrison/config/raw/agents/marketing/skills/thumbnail/SKILL.md":
		io.WriteString(w, "---\nname: thumbnail\ndescription: Make a thumbnail.\n---\nUse frame.svg.\n")
	case p == "/repos/garrison/config/raw/agents/marketing/skills/thumbnail/frame.svg":
		io.WriteString(w, "<svg/>")
	default:
		http.NotFound(w, r)
	}
}

type fakeVerifier map[string]Person

func (f fakeVerifier) Verify(_ context.Context, tok string) (Person, error) {
	if p, ok := f[tok]; ok {
		return p, nil
	}
	return Person{}, errors.New("bad token")
}

func setup(t *testing.T) (*MCP, *fakeGitea) {
	t.Helper()
	fg := &fakeGitea{}
	gsrv := httptest.NewServer(fg)
	t.Cleanup(gsrv.Close)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("query") == "bad(" {
			io.WriteString(w, `{"status":"error","error":"parse error"}`)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"service":"grafana"},"value":[1,"12.5"]}]}}`)
	}))
	t.Cleanup(prom.Close)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "applied.json"), []byte(`{"stacks":{"grafana":"0123456789abcdef"},"apps":{"homepage/todo@main":{"unit":"homepage","repo":"todo","environment":"main","stack":"todo.homepage","commit":"fedcba9876543210"}}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "snapshots.json"), []byte(`{"todo.homepage":{"unit":"homepage","snapshots":[{"name":"deploy-20261113-150405-abc1234","created":"2026-11-13T15:04:05Z"}]}}`), 0o644)
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		if name == "kubectl" && args[0] == "get" && args[1] == "deployments,statefulsets,daemonsets" && slices.Contains(args, "--all-namespaces") {
			return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"web","labels":{"garrison.io/stack":"todo.homepage","garrison.unit":"homepage"}},
				"spec":{"replicas":1,"template":{"spec":{"containers":[{"image":"git.example.com/homepage/todo:fedcba987654"}]}}},"status":{"readyReplicas":1}}]}`), nil
		}
		if name == "kubectl" && args[0] == "get" && args[1] == "deployments,statefulsets,daemonsets" {
			return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"grafana","labels":{"garrison.io/stack":"grafana"}},
				"spec":{"replicas":1,"template":{"spec":{"containers":[{"image":"grafana/grafana:12"}]}}},"status":{"readyReplicas":1}}]}`), nil
		}
		if name == "kubectl" && args[0] == "get" && args[1] == "ingresses" && slices.Contains(args, "--all-namespaces") {
			return []byte(`{"items":[{"metadata":{"labels":{"garrison.io/stack":"todo.homepage"}},"spec":{"rules":[{"host":"todo.homepage.example.com"}]}},
				{"metadata":{"labels":{"garrison.io/stack":"todo.homepage"}},"spec":{"rules":[{"host":"dev-todo.homepage.example.com"}]}}]}`), nil
		}
		if name == "kubectl" && args[0] == "get" && args[1] == "pods" {
			return []byte(`{"items":[{"metadata":{"name":"grafana-abc"},"status":{"phase":"Running","containerStatuses":[
				{"name":"grafana","ready":false,"restartCount":3,"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off"}},
				 "lastState":{"terminated":{"reason":"Error","exitCode":1}}}]}}]}`), nil
		}
		return []byte("log line\n"), nil
	}
	tools := &Tools{Gitea: &Gitea{URL: gsrv.URL, User: "admin", Password: "pw"}, Run: run, WorkDir: dir, Prometheus: prom.URL}
	return &MCP{Tools: tools, Verifier: fakeVerifier{"tok-alice": {Name: "alice", Admin: true}, "tok-bob": {Name: "bob"}, "tok-carol": {Name: "carol"}}}, fg
}

// rpc posts one JSON-RPC request with a bearer token and returns status and decoded body.
func rpc(t *testing.T, m *MCP, token, method string, params any) (int, map[string]any) {
	t.Helper()
	return rpcAt(t, m, "/mcp", token, method, params)
}

func rpcAt(t *testing.T, m *MCP, path, token, method string, params any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func callText(t *testing.T, m *MCP, token, tool string, args map[string]any) (string, bool) {
	t.Helper()
	code, out := rpc(t, m, token, "tools/call", map[string]any{"name": tool, "arguments": args})
	if code != http.StatusOK || out["result"] == nil {
		t.Fatalf("%s: %d %v", tool, code, out)
	}
	res := out["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

func TestMCPNeedsAToken(t *testing.T) {
	m, _ := setup(t)
	if code, _ := rpc(t, m, "", "tools/list", nil); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, _ := rpc(t, m, "forged", "tools/list", nil); code != http.StatusUnauthorized {
		t.Errorf("forged token: %d", code)
	}
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
}

func TestMCPHandshake(t *testing.T) {
	m, _ := setup(t)
	_, out := rpc(t, m, "tok-bob", "initialize", map[string]any{"protocolVersion": "2025-03-26"})
	res := out["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" || res["capabilities"].(map[string]any)["tools"] == nil {
		t.Errorf("initialize = %v", res)
	}
	_, out = rpc(t, m, "tok-bob", "tools/list", nil)
	var names []string
	for _, tl := range out["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	got := strings.Join(names, " ")
	for _, want := range []string{"service_logs", "service_usage", "query_metrics", "propose_change", "list_units"} {
		if !strings.Contains(got, want) {
			t.Errorf("tools/list lacks %s: %s", want, got)
		}
	}
	for _, never := range []string{"merge", "approve", "deploy"} {
		if strings.Contains(got, never) {
			t.Errorf("tools/list offers %s: %s", never, got)
		}
	}
	// A notification gets no body.
	body := `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer tok-bob")
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	if w.Code != http.StatusAccepted {
		t.Errorf("notification: %d", w.Code)
	}
	if code, out := rpc(t, m, "tok-bob", "nope", nil); code != 200 || out["error"] == nil {
		t.Errorf("unknown method: %d %v", code, out)
	}
}

func TestEveryoneMayLook(t *testing.T) {
	m, _ := setup(t)
	text, isErr := callText(t, m, "tok-bob", "list_units", nil)
	if isErr || !strings.Contains(text, "garrison") || !strings.Contains(text, "homepage") {
		t.Errorf("list_units = %q", text)
	}
	text, isErr = callText(t, m, "tok-bob", "list_stacks", map[string]any{"unit": "garrison"})
	if isErr || !strings.Contains(text, "grafana (commit 0123456789ab)") || !strings.Contains(text, "  grafana 1/1 grafana/grafana:12") || strings.Contains(text, "hello") {
		t.Errorf("list_stacks = %q", text)
	}
	// The platform's stacks are Kubernetes workloads: their pods, and why one waits.
	text, isErr = callText(t, m, "tok-bob", "stack_status", map[string]any{"unit": "garrison", "stack": "grafana"})
	if isErr || !strings.Contains(text, "grafana-abc\tRunning") || !strings.Contains(text, "restarts=3 waiting (CrashLoopBackOff: back-off); last ended Error, exit code 1") {
		t.Errorf("stack_status = %q", text)
	}
	text, isErr = callText(t, m, "tok-bob", "list_stacks", map[string]any{"unit": "homepage"})
	if isErr || !strings.Contains(text, "todo.homepage (commit fedcba987654)") || !strings.Contains(text, "  todo.homepage_web 1/1 git.example.com/homepage/todo:fedcba987654") || strings.Contains(text, "grafana") ||
		!strings.Contains(text, "  at https://dev-todo.homepage.example.com/\n  at https://todo.homepage.example.com/") {
		t.Errorf("list_stacks homepage = %q", text)
	}
	text, isErr = callText(t, m, "tok-bob", "list_snapshots", map[string]any{"unit": "homepage", "stack": "todo"})
	if isErr || !strings.Contains(text, "deploy-20261113-150405-abc1234\t2026-11-13T15:04:05Z") {
		t.Errorf("list_snapshots = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "list_snapshots", map[string]any{"unit": "garrison", "stack": "todo"}); !isErr {
		t.Errorf("list_snapshots of another unit's stack = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "service_logs", map[string]any{"unit": "homepage", "service": "todo_web"}); isErr {
		t.Errorf("service_logs of an app = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "service_logs", map[string]any{"unit": "garrison", "service": "grafana"}); isErr || text != "log line\n" {
		t.Errorf("service_logs = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "service_usage", map[string]any{"unit": "garrison", "stack": "grafana"}); isErr || !strings.Contains(text, "12.5") {
		t.Errorf("service_usage = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "query_metrics", map[string]any{"query": "up"}); isErr || !strings.Contains(text, "grafana") {
		t.Errorf("query_metrics = %q", text)
	}
	if text, isErr = callText(t, m, "tok-bob", "read_file", map[string]any{"unit": "garrison", "repo": "grafana", "path": "compose.yaml"}); isErr || text != "services: {}\n" {
		t.Errorf("read_file = %q", text)
	}
}

func TestToolsStayInTheirUnit(t *testing.T) {
	m, _ := setup(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"service_logs", map[string]any{"unit": "garrison", "service": "hello_web"}},            // not a garrison stack
		{"service_logs", map[string]any{"unit": "garrison", "service": "grafana; id"}},          // not a name
		{"stack_status", map[string]any{"unit": "homepage", "stack": "grafana"}},                // wrong unit
		{"read_file", map[string]any{"unit": "garrison", "repo": "grafana", "path": "../../x"}}, // outside the repo
		{"read_file", map[string]any{"unit": "../admin", "repo": "grafana", "path": "a"}},       // not a unit
		{"query_metrics", map[string]any{"query": "bad("}},                                      // Prometheus refuses
	} {
		if text, isErr := callText(t, m, "tok-alice", c.tool, c.args); !isErr {
			t.Errorf("%s %v accepted: %q", c.tool, c.args, text)
		}
	}
}

func TestProposalsActAsThePerson(t *testing.T) {
	args := map[string]any{"unit": "garrison", "repo": "grafana", "path": "compose.yaml", "content": "services: {x: {}}\n", "title": "Add x"}
	m, fg := setup(t)
	text, isErr := callText(t, m, "tok-bob", "propose_change", args)
	if !isErr || !strings.Contains(text, "not allowed: bob") || fg.prs != 0 {
		t.Errorf("bob: %q, prs %d", text, fg.prs)
	}
	text, isErr = callText(t, m, "tok-alice", "propose_change", args)
	if isErr || fg.prs != 1 || !strings.HasSuffix(text, "\nhttps://git.example.com/garrison/grafana/pulls/7") || !strings.Contains(text, "Nothing is changed yet") {
		t.Errorf("alice: %q, prs %d", text, fg.prs)
	}
	for _, s := range fg.sudo {
		if s != "alice" && s != "bob" {
			t.Errorf("Gitea called as %q, not as the person", s)
		}
	}
}

func TestARoutineThatWouldBeRefusedIsNotProposed(t *testing.T) {
	m, fg := setup(t)
	for _, c := range []struct{ content, want string }{
		{"- agent: marketing\n  name: shots\n  schedule: \"0 9 * * *\"\n  owner: alice\n  task: Take a screenshot: then stop.\n", "mapping values are not allowed"},
		{"- {agent: painter, name: shots, schedule: \"0 9 * * *\", owner: alice, task: x}\n", `there is no agent "painter"`},
	} {
		args := map[string]any{"unit": "homepage", "repo": "config", "path": "routines.yaml", "content": c.content, "title": "Shots"}
		text, isErr := callText(t, m, "tok-alice", "propose_change", args)
		if !isErr || !strings.Contains(text, "routines.yaml would be refused, so nothing was proposed") || !strings.Contains(text, c.want) || !strings.Contains(text, "double quotes") || fg.prs != 0 {
			t.Errorf("%q: %q, prs %d", c.content, text, fg.prs)
		}
	}
}

func TestPatchesActAsThePersonAndAddUp(t *testing.T) {
	m, fg := setup(t)
	args := map[string]any{"unit": "garrison", "repo": "grafana", "patch": "diff --git a/x b/x\n", "title": "Add x"}
	if text, isErr := callText(t, m, "tok-bob", "propose_patch", args); !isErr || !strings.Contains(text, "not allowed") || len(fg.patches) != 0 {
		t.Fatalf("bob: %q", text)
	}
	text, isErr := callText(t, m, "tok-alice", "propose_patch", args)
	if isErr || fg.prs != 1 || !strings.HasSuffix(text, "/pulls/7") {
		t.Fatalf("alice: %q", text)
	}
	first := fg.patches[0]
	branch, _ := first["new_branch"].(string)
	if first["branch"] != "main" || !strings.HasPrefix(branch, "change/alice-") || !strings.Contains(text, "Branch: "+branch+"\n") {
		t.Fatalf("first patch %v; %q", first, text)
	}
	// More on the same branch: no new pull request.
	args["branch"] = branch
	if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); isErr || fg.prs != 1 || fg.patches[1]["branch"] != branch || fg.patches[1]["new_branch"] != nil {
		t.Fatalf("follow-up: %q, prs %d, %v", text, fg.prs, fg.patches[1])
	}
	// Never onto main or any branch that is not a change's.
	for _, b := range []string{"main", "dev", "change/../main"} {
		args["branch"] = b
		if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); !isErr || len(fg.patches) != 2 {
			t.Errorf("branch %s: %q", b, text)
		}
	}
	args["branch"] = ""
	args["patch"] = " "
	if _, isErr := callText(t, m, "tok-alice", "propose_patch", args); !isErr {
		t.Error("an empty patch was proposed")
	}
}

func TestOpenWebUISync(t *testing.T) {
	fg := &fakeGitea{}
	gsrv := httptest.NewServer(fg)
	defer gsrv.Close()
	var mu sync.Mutex
	preset := "gpt-oss:120b"
	models := map[string]owuiModel{
		"agent-gone": {ID: "agent-gone", Name: "agent-gone"}, "ns-garrison": {ID: "ns-garrison", Name: "garrison"}, "other": {ID: "other"},
		"homepage/old": {ID: "homepage/old", Name: "homepage/old", Meta: map[string]any{AgentMarker: "homepage/old"}},
		"homepage/marketing": {ID: "homepage/marketing", Name: "homepage/marketing", BaseModelID: &preset, IsActive: true,
			Meta: map[string]any{AgentMarker: "homepage/marketing", "description": "Media"}},
	}
	channels := map[string]owuiChannel{
		"c-gone":  {ID: "c-gone", Name: "gone", Meta: map[string]any{ChannelMarker: "gone"}},
		"c-other": {ID: "c-other", Name: "random"},
		"c-team":  {ID: "c-team", Name: "homepage-team", Meta: map[string]any{legacyTeamMarker: "homepage"}},
	}
	nextChannel := 0
	profileName := "Installer"
	messages := map[string][]owuiMessage{} // channel id -> messages
	var calls []string
	var groups []owuiGroup
	groupUsers := map[string][]string{}
	ow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/v1/auths/signin" {
			io.WriteString(w, `{"token":"t"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer t" {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/models/all":
			var list []owuiModel
			for _, m := range models {
				list = append(list, m)
			}
			json.NewEncoder(w).Encode(list)
		case "/api/v1/models/create":
			var m owuiModel
			json.NewDecoder(r.Body).Decode(&m)
			models[m.ID] = m
			io.WriteString(w, "{}")
		case "/api/v1/models/model/update":
			// As Open WebUI: the update keeps the access grants; only
			// model/access/update changes them.
			var m owuiModel
			json.NewDecoder(r.Body).Decode(&m)
			m.AccessGrants = models[m.ID].AccessGrants
			models[m.ID] = m
			io.WriteString(w, "{}")
		case "/api/v1/models/model/access/update":
			var b struct {
				ID           string `json:"id"`
				AccessGrants []any  `json:"access_grants"`
			}
			json.NewDecoder(r.Body).Decode(&b)
			m := models[b.ID]
			m.AccessGrants = b.AccessGrants
			models[b.ID] = m
			io.WriteString(w, "{}")
		case "/api/v1/models/model/delete":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			delete(models, b["id"])
			io.WriteString(w, "true")
		case "/api/v1/groups/":
			json.NewEncoder(w).Encode(groups)
		case "/api/v1/groups/create":
			var g owuiGroup
			json.NewDecoder(r.Body).Decode(&g)
			g.ID = "g" + g.Name
			groups = append(groups, g)
			json.NewEncoder(w).Encode(g)
		case "/api/v1/users/all":
			io.WriteString(w, `{"users":[{"id":"u-alice","email":"Alice@example.com"},{"id":"u-carol","email":"carol@example.com"}]}`)
		case "/api/v1/auths/":
			json.NewEncoder(w).Encode(map[string]string{"id": "cp", "name": profileName})
		case "/api/v1/auths/update/profile":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			profileName = b["name"]
			io.WriteString(w, "{}")
		case "/api/v1/channels/list":
			var list []owuiChannel
			for _, c := range channels {
				list = append(list, c)
			}
			json.NewEncoder(w).Encode(list)
		case "/api/v1/channels/create":
			var c owuiChannel
			json.NewDecoder(r.Body).Decode(&c)
			nextChannel++
			c.ID = "c" + string(rune('0'+nextChannel))
			channels[c.ID] = c
			json.NewEncoder(w).Encode(c)
		default:
			if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/groups/id/"); ok {
				id, op, _ := strings.Cut(id, "/")
				var b struct {
					UserIDs []string `json:"user_ids"`
				}
				json.NewDecoder(r.Body).Decode(&b)
				switch op {
				case "users":
					out := []map[string]string{}
					for _, u := range groupUsers[id] {
						out = append(out, map[string]string{"id": u})
					}
					json.NewEncoder(w).Encode(out)
				case "users/add":
					groupUsers[id] = append(groupUsers[id], b.UserIDs...)
					io.WriteString(w, "{}")
				case "users/remove":
					groupUsers[id] = slices.DeleteFunc(groupUsers[id], func(u string) bool { return slices.Contains(b.UserIDs, u) })
					io.WriteString(w, "{}")
				default:
					http.NotFound(w, r)
				}
				return
			}
			rest := strings.TrimPrefix(r.URL.Path, "/api/v1/channels/")
			parts := strings.Split(rest, "/")
			if len(parts) >= 2 && parts[1] == "messages" {
				ch := parts[0]
				switch {
				case len(parts) == 3 && parts[2] == "pinned":
					var out []owuiMessage
					for _, m := range messages[ch] {
						if m.IsPinned {
							out = append(out, m)
						}
					}
					json.NewEncoder(w).Encode(out)
				case len(parts) == 2:
					json.NewEncoder(w).Encode(messages[ch])
				case len(parts) == 3 && parts[2] == "post":
					var b map[string]string
					json.NewDecoder(r.Body).Decode(&b)
					m := owuiMessage{ID: "m" + string(rune('0'+len(messages[ch]))), UserID: "cp", Content: b["content"]}
					messages[ch] = append(messages[ch], m)
					json.NewEncoder(w).Encode(m)
				case len(parts) == 4 && parts[3] == "pin":
					for i := range messages[ch] {
						if messages[ch][i].ID == parts[2] {
							messages[ch][i].IsPinned = true
						}
					}
					io.WriteString(w, "{}")
				default:
					http.NotFound(w, r)
				}
				return
			}
			if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/channels/"), "/delete"); ok && r.Method == http.MethodDelete {
				delete(channels, id)
				io.WriteString(w, "true")
				return
			}
			if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/channels/"), "/update"); ok {
				var c owuiChannel
				json.NewDecoder(r.Body).Decode(&c)
				c.ID = id
				channels[id] = c
				io.WriteString(w, "{}")
				return
			}
			if strings.HasSuffix(r.URL.Path, "/access/update") {
				io.WriteString(w, "{}")
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer ow.Close()
	catalog := &Catalog{}
	o := &OpenWebUI{URL: ow.URL, Email: "e", Password: "p", Domain: "example.com",
		Gitea: &Gitea{URL: gsrv.URL, User: "admin", Password: "pw"}, Agents: catalog}
	if err := o.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Agents on public repos are for everyone; homepage's channel is for its
	// group, garrison's for everyone; the team channel of before is gone.
	gid := "g" + GroupPrefix + "homepage"
	if models["garrison/marketing"].Meta[AccessMarker] != "everyone" || models["garrison/operator"].Meta[AccessMarker] != "everyone" {
		t.Errorf("access: %v %v", models["garrison/marketing"].Meta, models["garrison/operator"].Meta)
	}
	for _, c := range channels {
		grants, _ := json.Marshal(c.AccessGrants)
		switch c.Meta[ChannelMarker] {
		case "homepage":
			if !strings.Contains(string(grants), `"principal_id":"`+gid+`"`) || strings.Contains(string(grants), `"*"`) {
				t.Errorf("homepage's channel is for %s", grants)
			}
		case "garrison":
			if c.AccessGrants != nil && !strings.Contains(string(grants), `"*"`) {
				t.Errorf("garrison's channel is for %s", grants)
			}
		}
		if c.Meta[legacyTeamMarker] != nil {
			t.Errorf("a team channel is left: %v", c)
		}
	}
	if strings.Join(groupUsers[gid], ",") != "u-alice" {
		t.Errorf("homepage's group: %v (alice is in it; bob has not signed in to Open WebUI; carol is not in homepage)", groupUsers[gid])
	}
	// The models are garrison's agents, by their names, but the broken one.
	// They work in every unit: the catalog has them in homepage too,
	// with homepage's grants.
	sys, ok := models["garrison/operator"]
	if !ok || sys.Name != "operator" || models["garrison/marketing"].Name != "marketing" {
		t.Fatalf("models = %v", models)
	}
	for _, id := range []string{"homepage/operator", "homepage/marketing", "garrison/broken"} {
		if _, ok := models[id]; ok {
			t.Errorf("%s was added", id)
		}
	}
	if a, ok := catalog.Get("homepage/marketing"); !ok || len(a.Grants) != 1 {
		t.Errorf("the catalog lacks homepage/marketing with its grant: %+v", a)
	}
	if a, ok := catalog.Get("garrison/marketing"); !ok || len(a.Grants) != 0 {
		t.Errorf("garrison/marketing: %+v", a)
	}
	if _, ok := models["homepage/old"]; ok {
		t.Error("the model of a removed agent folder was kept")
	}
	if _, ok := models["agent-gone"]; ok {
		t.Error("the agent of a deleted unit was kept")
	}
	if _, ok := models["ns-garrison"]; ok {
		t.Error("an agent of an earlier version was kept")
	}
	if _, ok := models["other"]; !ok {
		t.Error("a model the sync does not own was removed")
	}
	// An agent is the agent service's model: an entry without a base model,
	// which everyone may use. The preset of an earlier version is made again.
	if sys.BaseModelID != nil || len(sys.AccessGrants) != 1 || sys.Meta[AgentMarker] != "garrison/operator" {
		t.Errorf("garrison/operator = %+v", sys)
	}
	if m := models["garrison/marketing"]; m.BaseModelID != nil || m.Meta["description"] != "Media" {
		t.Errorf("garrison/marketing = %+v", m)
	}
	if _, ok := models["gpt-oss:120b"]; ok {
		t.Error("an entry for the LLM was made")
	}
	// One channel per unit, everyone may post, the gone one removed, others kept.
	byNS := map[string]owuiChannel{}
	for _, c := range channels {
		if ns, ok := c.Meta[ChannelMarker].(string); ok {
			byNS[ns] = c
		}
	}
	if len(byNS) != 2 || byNS["garrison"].Name != "garrison" || byNS["homepage"].Name != "homepage" {
		t.Errorf("channels = %v", channels)
	}
	if _, ok := channels["c-gone"]; ok {
		t.Error("the channel of a deleted unit was kept")
	}
	if _, ok := channels["c-other"]; !ok {
		t.Error("a channel the sync does not own was removed")
	}
	// A renamed channel is put back.
	renamed := byNS["garrison"]
	renamed.Name = "renamed-by-an-admin"
	channels[renamed.ID] = renamed
	o.Sync(context.Background())
	if channels[renamed.ID].Name != "garrison" {
		t.Errorf("renamed channel not put back: %v", channels[renamed.ID])
	}
	// The gateway's account says it is not the agent.
	if profileName != AccountName {
		t.Errorf("account name = %q", profileName)
	}
	// Each unit channel has the how-to pinned, once.
	sysID := byNS["garrison"].ID
	pinnedHowTos := func() int {
		n := 0
		for _, m := range messages[sysID] {
			if m.IsPinned && strings.HasPrefix(m.Content, HowToMarker) && strings.Contains(m.Content, "`@operator ") && strings.Contains(m.Content, "- **marketing**: Media") {
				n++
			}
		}
		return n
	}
	if pinnedHowTos() != 1 {
		t.Errorf("garrison channel messages = %+v", messages[sysID])
	}
	// Someone unpins it: it is pinned again, not posted twice.
	messages[sysID][0].IsPinned = false
	o.Sync(context.Background())
	if pinnedHowTos() != 1 || len(messages[sysID]) != 1 {
		t.Errorf("after unpinning: %+v", messages[sysID])
	}
	// A second sync changes nothing.
	calls = nil
	o.Sync(context.Background())
	for _, c := range calls {
		if strings.HasSuffix(c, "/signin") {
			t.Error("second sync signed in again")
		}
		if strings.Contains(c, "create") || strings.Contains(c, "update") || strings.Contains(c, "delete") || strings.HasSuffix(c, "/post") || strings.HasSuffix(c, "/pin") {
			t.Errorf("second sync called %s", c)
		}
	}
}

func TestAgentEndpointsServeOnlyTheirTools(t *testing.T) {
	m, fg := setup(t)
	m.Agents = &Catalog{}
	m.Agents.Set([]agents.Agent{
		{Unit: "homepage", Name: "reader", Tools: []string{"read_file"}},
		{Unit: "homepage", Name: "marketing", Tools: []string{"list_repos"},
			Skills: []agents.Skill{{Name: "thumbnail", Description: "Make a thumbnail.", Dir: "agents/marketing/skills/thumbnail"}}},
	})
	names := func(path string) []string {
		code, out := rpcAt(t, m, path, "tok-alice", "tools/list", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: %d", path, code)
		}
		var n []string
		for _, x := range out["result"].(map[string]any)["tools"].([]any) {
			n = append(n, x.(map[string]any)["name"].(string))
		}
		return n
	}
	if got := names("/mcp/homepage/reader"); len(got) != 1 || got[0] != "read_file" {
		t.Errorf("reader's tools = %v", got)
	}
	if got := names("/mcp/homepage/marketing"); strings.Join(got, ",") != "list_repos,load_skill,read_skill_file" {
		t.Errorf("marketing's tools = %v", got)
	}
	if got := names("/mcp"); len(got) != len(ToolNames())-3-len(AgentServiceTools) { // no merge_change, propose_skill or propose_chain, nor the agent service's
		t.Errorf("/mcp tools = %v", got)
	}
	// A tool the agent lacks is refused before anything happens.
	_, out := rpcAt(t, m, "/mcp/homepage/reader", "tok-alice", "tools/call", map[string]any{"name": "propose_change", "arguments": map[string]any{
		"unit": "garrison", "repo": "grafana", "path": "compose.yaml", "content": "x", "title": "t"}})
	if out["error"] == nil || fg.prs != 0 {
		t.Errorf("reader proposed a change: %v, %d pull requests", out, fg.prs)
	}
	// Open WebUI names the agent in a header, on the one /mcp connection.
	viaHeader := func(agent string) (int, []string) {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer tok-alice")
		r.Header.Set(AgentHeader, agent)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		var n []string
		if res, ok := out["result"].(map[string]any); ok {
			for _, x := range res["tools"].([]any) {
				n = append(n, x.(map[string]any)["name"].(string))
			}
		}
		return w.Code, n
	}
	if code, got := viaHeader("homepage/reader"); code != http.StatusOK || len(got) != 1 || got[0] != "read_file" {
		t.Errorf("reader via header: %d %v", code, got)
	}
	// An agent nobody defined, or a model without an agent, gets nothing.
	for _, id := range []string{"homepage/nobody", ""} {
		if code, _ := viaHeader(id); code != http.StatusNotFound {
			t.Errorf("agent %q: %d", id, code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/mcp/homepage/nobody", strings.NewReader("{}"))
	r.Header.Set("Authorization", "Bearer tok-alice")
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown agent in the path: %d", w.Code)
	}
	// carol is not in homepage: she may use its agents on public repos, not
	// those on private ones or kept to its people.
	m.Agents.Set([]agents.Agent{
		{Unit: "homepage", Name: "desk", Tools: []string{"read_file"}, Grants: []agents.Grant{{Repo: "site", Level: agents.LevelPropose}}},
		{Unit: "homepage", Name: "keeper", Tools: []string{"read_file"}, Grants: []agents.Grant{{Repo: "secret", Level: agents.LevelPropose}}},
		{Unit: "homepage", Name: "inner", Tools: []string{"read_file"}, Visible: agents.VisibleMembers},
	})
	for agent, want := range map[string]int{"desk": http.StatusOK, "keeper": http.StatusForbidden, "inner": http.StatusForbidden} {
		if code, _ := rpcAt(t, m, "/mcp/homepage/"+agent, "tok-carol", "tools/list", nil); code != want {
			t.Errorf("carol and homepage/%s: %d, want %d", agent, code, want)
		}
		if code, _ := rpcAt(t, m, "/mcp/homepage/"+agent, "tok-bob", "tools/list", nil); code != http.StatusOK {
			t.Errorf("bob, a member, and homepage/%s: %d", agent, code)
		}
	}
	m.Agents.Set([]agents.Agent{
		{Unit: "homepage", Name: "marketing", Tools: []string{"list_repos"},
			Skills: []agents.Skill{{Name: "thumbnail", Description: "Make a thumbnail.", Dir: "agents/marketing/skills/thumbnail"}}},
	})
	// Skills: load one, read its file, nothing outside it.
	call := func(tool string, args map[string]any) (string, bool) {
		_, out := rpcAt(t, m, "/mcp/homepage/marketing", "tok-bob", "tools/call", map[string]any{"name": tool, "arguments": args})
		res := out["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
	}
	if text, isErr := call("load_skill", map[string]any{"name": "thumbnail"}); isErr || !strings.Contains(text, "Use frame.svg.") || !strings.Contains(text, "- frame.svg") || strings.Contains(text, "- SKILL.md") {
		t.Errorf("load_skill = %q %v", text, isErr)
	}
	if text, isErr := call("read_skill_file", map[string]any{"skill": "thumbnail", "path": "frame.svg"}); isErr || text != "<svg/>" {
		t.Errorf("read_skill_file = %q %v", text, isErr)
	}
	if _, isErr := call("read_skill_file", map[string]any{"skill": "thumbnail", "path": "../../reader/prompt.md"}); !isErr {
		t.Error("read_skill_file left its skill")
	}
	if _, isErr := call("load_skill", map[string]any{"name": "nope"}); !isErr {
		t.Error("load_skill loaded a skill the agent does not have")
	}
}

func TestCatalogReadsUnknownAgentsFromGitea(t *testing.T) {
	fg := &fakeGitea{}
	gsrv := httptest.NewServer(fg)
	defer gsrv.Close()
	c := &Catalog{Gitea: &Gitea{URL: gsrv.URL, User: "admin", Password: "pw"}}
	if a, ok := c.Lookup(context.Background(), "homepage/marketing"); !ok || a.Description != "Media" {
		t.Errorf("homepage/marketing before any sync: %+v %v", a, ok)
	}
	if _, ok := c.Lookup(context.Background(), "garrison/operator"); !ok {
		t.Error("garrison/operator before any sync")
	}
	if a, ok := c.Lookup(context.Background(), "garrison/marketing"); !ok || len(a.Grants) != 0 {
		t.Errorf("garrison/marketing before any sync: %+v %v", a, ok)
	}
	for _, id := range []string{"homepage/broken", "garrison/broken", "homepage/nobody", "../x", "nobody"} {
		if _, ok := c.Lookup(context.Background(), id); ok {
			t.Errorf("%s found", id)
		}
	}
}

func TestTheBrowserStaysAtHome(t *testing.T) {
	b := &Browser{Domain: "example.com"}
	for u, want := range map[string]bool{
		"https://todo.example.com/":         true,
		"https://example.com/x":             true,
		"https://a.b.example.com:443/p?q=1": true,
		"http://todo.example.com/":          false, // not https
		"https://example.com.evil.org/":     false,
		"https://evilexample.com/":          false,
		"https://gitea:3000/":               false,
		"https://10.0.0.1/":                 false,
		"https://user:pw@todo.example.com/": false,
		"file:///etc/passwd":                false,
		"javascript:alert(1)":               false,
		"https://TODO.EXAMPLE.COM/":         true,
	} {
		if got := b.Allowed(u); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", u, got, want)
		}
	}
}

// The public web is every http and https page outside the installation's
// names, without a user in its address; browse opens it only with a browser
// for it and as an agent.
func TestThePublicWeb(t *testing.T) {
	b := &Browser{Domain: "example.com"}
	for u, want := range map[string]bool{
		"https://example.org/":          true,
		"http://example.org/a?b=1":      true,
		"https://example.com.evil.org/": true,
		"https://todo.example.com/":     false,
		"https://example.com/":          false,
		"https://user:pw@example.org/":  false,
		"file:///etc/passwd":            false,
		"javascript:alert(1)":           false,
		"ftp://example.org/":            false,
		"https:///nohost":               false,
	} {
		if got := b.Public(u); got != want {
			t.Errorf("Public(%q) = %v, want %v", u, got, want)
		}
	}
	none := func() (string, error) { return "", nil }
	if _, err := b.Browse(context.Background(), "k", "todo/scout", none, Action{URL: "https://example.org/"}); err == nil || !strings.Contains(err.Error(), "only pages at https://<name>.example.com") {
		t.Errorf("without a browser for the web: %v", err)
	}
	b.Web = "http://127.0.0.1:1"
	if _, err := b.Browse(context.Background(), "k", "", none, Action{URL: "https://example.org/"}); err == nil || !strings.Contains(err.Error(), "only pages at") {
		t.Errorf("as no agent: %v", err)
	}
	if _, err := b.Browse(context.Background(), "k", "todo/scout", none, Action{URL: "file:///etc/passwd"}); err == nil || !strings.Contains(err.Error(), "not a web page") {
		t.Errorf("a file: %v", err)
	}
	// An agent that reaches the whole web never opens Garrison's pages as
	// the person.
	tools := &Tools{Browser: b}
	scout := &agents.Agent{Unit: "todo", Name: "scout", Tools: []string{"browse"}, Internet: agents.Internet{All: true}}
	if _, err := tools.Call(context.Background(), Person{Name: "bob", Token: "bobs"}, scout, "browse", json.RawMessage(`{"url":"https://todo.example.com/"}`)); err == nil || !strings.Contains(err.Error(), "does not use Garrison's pages as the person") {
		t.Errorf("the scout on Garrison's pages: %v", err)
	}
	if BrowserProxyPassword("k", "todo/scout") == BrowserProxyPassword("k", "todo/coder") || BrowserProxyPassword("k", "a") == BrowserProxyPassword("j", "a") {
		t.Error("the proxy passwords do not tell agents or keys apart")
	}
}

func TestScreenshotChecksBeforeShooting(t *testing.T) {
	m, fg := setup(t)
	// No browser set up: refused, nothing proposed.
	if text, isErr := callText(t, m, "tok-alice", "screenshot", map[string]any{"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.example.com/", "title": "t"}); !isErr || !strings.Contains(text, "no browser") {
		t.Errorf("without a browser: %q %v", text, isErr)
	}
	m.Tools.Browser = &Browser{URL: "http://127.0.0.1:1", Domain: "example.com"}
	// bob may not write to grafana: refused before the browser runs (which
	// here would fail differently).
	if text, isErr := callText(t, m, "tok-bob", "screenshot", map[string]any{"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.example.com/", "title": "t"}); !isErr || !strings.Contains(text, "not allowed") {
		t.Errorf("bob: %q %v", text, isErr)
	}
	for name, args := range map[string]map[string]any{
		"not a png":     {"unit": "garrison", "repo": "grafana", "path": "a.jpg", "url": "https://grafana.example.com/", "title": "t"},
		"too wide":      {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.example.com/", "title": "t", "width": 9000},
		"another site":  {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://example.org/", "title": "t"},
		"internal host": {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "http://gitea:3000/", "title": "t"},
	} {
		if text, isErr := callText(t, m, "tok-alice", "screenshot", args); !isErr {
			t.Errorf("%s: accepted: %q", name, text)
		}
	}
	if fg.prs != 0 {
		t.Errorf("%d pull requests opened", fg.prs)
	}
}

func TestTheTokenIsNeverShown(t *testing.T) {
	b, _ := json.Marshal(Person{Name: "bob", Token: "secret-token"})
	if strings.Contains(string(b), "secret-token") {
		t.Errorf("person as JSON: %s", b)
	}
}

// A patch well below MaxPatch gets through the MCP endpoint: its request
// limit leaves room for the largest patch.
func TestALargePatchGetsThrough(t *testing.T) {
	m, fg := setup(t)
	patch := "diff --git a/x b/x\n" + strings.Repeat("+a line of the file\n", 100000) // about 2 MB
	code, out := rpc(t, m, "tok-alice", "tools/call", map[string]any{"name": "propose_patch",
		"arguments": map[string]any{"unit": "garrison", "repo": "grafana", "patch": patch, "title": "Add x"}})
	if code != http.StatusOK || out["error"] != nil || len(fg.patches) != 1 {
		t.Fatalf("%d %v, %d patches reached Gitea", code, out["error"], len(fg.patches))
	}
	// Beyond the limit the tool says so itself.
	patch = strings.Repeat("+", MaxPatch+1)
	text, isErr := callText(t, m, "tok-alice", "propose_patch", map[string]any{"unit": "garrison", "repo": "grafana", "patch": patch, "title": "Add x"})
	if !isErr || !strings.Contains(text, "larger than 8 MB") {
		t.Errorf("a patch beyond the limit: %.200q", text)
	}
}

// Every unit is listed, not only Gitea's first page of them.
func TestUnitsBeyondTheFirstPage(t *testing.T) {
	gitea := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/orgs" {
			http.NotFound(w, r)
			return
		}
		var page []map[string]string
		switch r.URL.Query().Get("page") {
		case "1", "":
			for i := range 50 {
				page = append(page, map[string]string{"username": fmt.Sprintf("ns-%02d", i)})
			}
		case "2":
			page = append(page, map[string]string{"username": "photos"})
		}
		json.NewEncoder(w).Encode(page)
	}))
	defer gitea.Close()
	g := &Gitea{URL: gitea.URL, User: "admin", Password: "pw"}
	nss, err := g.Units(context.Background(), "")
	if err != nil || len(nss) != 51 || nss[50].Name != "photos" {
		t.Fatalf("%d units, %v", len(nss), err)
	}
}

// The person's token goes only where the sign-in in front takes it away
// again: the dashboard and private environments. Any other app would get
// it as it is.
func TestTheTokenGoesOnlyToPrivatePages(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "applied.json"), []byte(`{"apps":{
		"homepage/todo@main":{"unit":"homepage","stack":"todo","private":true,"hosts":["todo","todo-api"]},
		"homepage/blog@main":{"unit":"homepage","stack":"blog","hosts":["blog"]}}}`), 0o644)
	tools := &Tools{WorkDir: dir}
	b := &Browser{Domain: "example.com", Private: tools.PrivateHost}
	for u, want := range map[string]bool{
		"https://example.com/":              true, // the dashboard
		"https://todo.example.com/x":        true,
		"https://todo-api.example.com/":     true,
		"https://blog.example.com/":         false, // public: the app would see the token
		"https://unknown.example.com/":      false,
		"https://git.example.com/":          false,
		"https://x.todo.example.com/":       false,
		"https://todo.example.com.evil.org": false,
		"http://todo.example.com/":          false,
	} {
		if got := b.SendsToken(u); got != want {
			t.Errorf("SendsToken(%q) = %v, want %v", u, got, want)
		}
	}
	if (&Browser{Domain: "example.com"}).SendsToken("https://todo.example.com/") {
		t.Error("the token went out without knowing what is private")
	}
}

func TestTheHowToNamesTheCommander(t *testing.T) {
	o := &OpenWebUI{}
	list := []agents.Agent{{Unit: "todo", Name: "operator", Description: "Runs todo"}}
	for _, l := range [][]agents.Agent{list, nil} {
		if got := o.howTo(Unit{Name: "todo"}, l, "commander"); !strings.Contains(got, "Not sure which agent fits? Ask `@commander` in your own words") {
			t.Errorf("how-to with a commander:\n%s", got)
		}
	}
	if got := o.howTo(Unit{Name: "todo"}, list, ""); strings.Contains(got, "commander") {
		t.Errorf("how-to without one:\n%s", got)
	}
}

func TestARoutineIsAddedAsItWillBeChecked(t *testing.T) {
	m, fg := setup(t)
	fg.routines = "# Ours.\n- agent: operator\n  name: hourly\n  every: 1h\n  owner: alice\n  task: \"Look around.\"\n"
	args := map[string]any{"unit": "homepage", "agent": "marketing", "name": "morning-shot", "schedule": "0 9 * * *",
		"task": "Take a screenshot of https://site.example.com/: then propose it.", "repo": "site"}
	text, isErr := callText(t, m, "tok-alice", "add_routine", args)
	if isErr || fg.prs != 1 || len(fg.commits) != 1 || !strings.Contains(text, "the routine morning-shot of marketing, on the schedule 0 9 * * *, for alice") ||
		!strings.Contains(text, "grants that its runs may use with nobody watching (grants.yaml): marketing in homepage/site.") {
		t.Fatalf("%q, prs %d", text, fg.prs)
	}
	files := map[string]string{}
	for _, f := range fg.commits[0]["files"].([]any) {
		op := f.(map[string]any)
		raw, _ := base64.StdEncoding.DecodeString(op["content"].(string))
		files[op["path"].(string)] = string(raw)
		if op["operation"] != "update" || op["sha"] != "s-"+op["path"].(string) {
			t.Errorf("%v: not an update of what is there", op)
		}
	}
	var routines []agents.Routine
	if err := yaml.Unmarshal([]byte(files["routines.yaml"]), &routines); err != nil || len(routines) != 2 || !strings.HasPrefix(files["routines.yaml"], "# Ours.\n") {
		t.Fatalf("routines.yaml: %v\n%s", err, files["routines.yaml"])
	}
	if r := routines[1]; r.Agent != "marketing" || r.Schedule != "0 9 * * *" || r.Owner != "alice" || r.Task != args["task"] {
		t.Errorf("the routine: %+v", r)
	}
	var grants []agents.Grant
	if err := yaml.Unmarshal([]byte(files["grants.yaml"]), &grants); err != nil || len(grants) != 2 || !grants[1].Unattended || grants[1].Repo != "site" || grants[1].Level != "propose" {
		t.Errorf("grants.yaml: %v\n%s", err, files["grants.yaml"])
	}

	// Wrong ones are not proposed: an agent garrison has not, a schedule
	// that is none, both or neither of schedule and every, no person.
	for _, bad := range []map[string]any{
		{"agent": "painter", "schedule": "0 9 * * *"},
		{"schedule": "at nine"},
		{"schedule": "0 9 * * *", "every": "1h"},
		{"schedule": ""},
	} {
		a := map[string]any{"unit": "homepage", "agent": "marketing", "name": "x", "task": "Look."}
		for k, v := range bad {
			a[k] = v
		}
		if text, isErr := callText(t, m, "tok-alice", "add_routine", a); !isErr || fg.prs != 1 {
			t.Errorf("%v: %q", bad, text)
		}
	}
	if text, isErr := callText(t, m, "tok-alice", "add_routine", map[string]any{"unit": "garrison", "agent": "marketing", "name": "x", "task": "x", "every": "1h"}); !isErr || !strings.Contains(text, "not allowed") {
		t.Errorf("a routine in garrison, by alice: %q", text)
	}

	// A chain: its lead runs it, and the grants go to the agents of the
	// chain that propose, not to the lead, which only looks.
	fg.commits = nil
	text, isErr = callText(t, m, "tok-alice", "add_routine", map[string]any{"unit": "homepage", "chain": "shots", "name": "weekly-shots", "schedule": "0 7 * * 1", "repos": []string{"site", "docs"}})
	if isErr || fg.prs != 2 || len(fg.commits) != 1 || !strings.Contains(text, "the routine weekly-shots of marketing") ||
		!strings.Contains(text, "operator in homepage/site, operator in homepage/docs.") {
		t.Fatalf("a chain: %q, prs %d", text, fg.prs)
	}
	files = map[string]string{}
	for _, f := range fg.commits[0]["files"].([]any) {
		op := f.(map[string]any)
		raw, _ := base64.StdEncoding.DecodeString(op["content"].(string))
		files[op["path"].(string)] = string(raw)
	}
	routines = nil
	if err := yaml.Unmarshal([]byte(files["routines.yaml"]), &routines); err != nil || len(routines) != 2 || routines[1].Chain != "shots" || routines[1].Agent != "" || routines[1].Task != "" {
		t.Errorf("routines.yaml with a chain: %v\n%s", err, files["routines.yaml"])
	}
	grants = nil
	if err := yaml.Unmarshal([]byte(files["grants.yaml"]), &grants); err != nil || len(grants) != 3 || grants[1].Agent != "operator" || grants[2].Repo != "docs" || !grants[2].Unattended {
		t.Errorf("grants.yaml with a chain: %v\n%s", err, files["grants.yaml"])
	}
	// A chain that merges by itself (merge: auto): who merges also gets
	// the grant to merge into main; a routine on a push, only of topics.md.
	fg.commits = nil
	text, isErr = callText(t, m, "tok-alice", "add_routine", map[string]any{"unit": "homepage", "chain": "pages", "name": "on-topics",
		"on_push": map[string]any{"repo": "site", "branch": "main", "paths": []string{"topics.md"}}, "repos": []string{"site"}})
	if isErr || len(fg.commits) != 1 || !strings.Contains(text, "when main of site moves, changing topics.md") ||
		!strings.Contains(text, "operator merging into main of homepage/site (merge: auto in its chain)") {
		t.Fatalf("a chain that merges: %q", text)
	}
	files = map[string]string{}
	for _, f := range fg.commits[0]["files"].([]any) {
		op := f.(map[string]any)
		raw, _ := base64.StdEncoding.DecodeString(op["content"].(string))
		files[op["path"].(string)] = string(raw)
	}
	routines = nil
	if err := yaml.Unmarshal([]byte(files["routines.yaml"]), &routines); err != nil || routines[len(routines)-1].OnPush == nil || routines[len(routines)-1].OnPush.Paths[0] != "topics.md" {
		t.Errorf("routines.yaml on a push: %v\n%s", err, files["routines.yaml"])
	}
	grants = nil
	if err := yaml.Unmarshal([]byte(files["grants.yaml"]), &grants); err != nil || !slices.ContainsFunc(grants, func(g agents.Grant) bool {
		return g.Agent == "operator" && g.Repo == "site" && g.Branch == "main" && g.Level == agents.LevelAutonomous && g.Unattended
	}) {
		t.Errorf("grants.yaml of a chain that merges: %v\n%s", err, files["grants.yaml"])
	}
	for _, bad := range []map[string]any{
		{"chain": "nope"},
		{"chain": "shots", "agent": "operator"},
	} {
		a := map[string]any{"unit": "homepage", "name": "y", "every": "1h"}
		for k, v := range bad {
			a[k] = v
		}
		if text, isErr := callText(t, m, "tok-alice", "add_routine", a); !isErr || fg.prs != 3 {
			t.Errorf("%v: %q", bad, text)
		}
	}
}

func TestAppendEntry(t *testing.T) {
	e := grantEntry{Agent: "qa", Repo: "app", Level: "propose", For: "members", Unattended: true}
	for _, c := range []struct{ in, want string }{
		{"", "- agent: qa\n"},
		{"[]\n", "- agent: qa\n"},
		{"[{agent: coder, repo: app, level: propose}]\n", "- agent: coder\n"},
		{"# Mine\n- agent: coder\n  repo: app\n  level: propose", "# Mine\n- agent: coder\n  repo: app\n  level: propose\n- agent: qa\n"},
	} {
		got, err := appendEntry(c.in, e)
		var list []map[string]any
		if err != nil || !strings.HasPrefix(got, c.want) || yaml.Unmarshal([]byte(got), &list) != nil || list[len(list)-1]["agent"] != "qa" {
			t.Errorf("%q: %q %v", c.in, got, err)
		}
	}
}

func TestAPatchedRoutineThatWouldBeRefusedIsTakenBack(t *testing.T) {
	m, fg := setup(t)
	fg.routines = "- agent: marketing\n  name: shots\n  schedule: \"0 9 * * *\"\n  owner: alice\n  task: Shoot: then stop.\n"
	args := map[string]any{"unit": "homepage", "repo": "config", "patch": "diff --git a/routines.yaml b/routines.yaml\n", "title": "Shots"}
	text, isErr := callText(t, m, "tok-alice", "propose_patch", args)
	if !isErr || !strings.Contains(text, "routines.yaml would be refused") || !strings.Contains(text, "taken back") || len(fg.closed) != 2 || fg.closed[0] != "PATCH 9" {
		t.Fatalf("%q, closed %v", text, fg.closed)
	}
	// Other files of the config are not checked here.
	args["patch"] = "diff --git a/README.md b/README.md\n"
	if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); isErr || len(fg.closed) != 2 {
		t.Errorf("README: %q", text)
	}
}
