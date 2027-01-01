package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
	"gopkg.in/yaml.v3"
)

// setupGit is a Git server as the gateway's tests know it: alice is a root
// admin; garrison has the public repo grafana and its config with three
// agents, one of them broken, a skill and two chains; homepage has alice as
// admin, bob as member, the public repo site, the private secret, and its
// config, which gives marketing a grant. carol is in no unit.
func setupGit(t *testing.T) (*gittest.Env, *Git) {
	t.Helper()
	env, g := newGit(t)
	env.Person("alice", true)
	env.Person("carol", false)
	env.Unit("garrison", []string{"alice"}, nil)
	env.Unit("homepage", []string{"alice"}, []string{"bob"})
	env.Repo("garrison", "grafana", map[string]string{"compose.yaml": "services: {}\n"})
	env.Repo("garrison", "config", map[string]string{
		"agents/README.md":                            "The agents.\n",
		"agents/marketing/agent.yaml":                 "description: Media\ntools: [read_file]\n",
		"agents/marketing/prompt.md":                  "You make media.\n",
		"agents/marketing/skills/thumbnail/SKILL.md":  "---\nname: thumbnail\ndescription: Make a thumbnail.\n---\nUse frame.svg.\n",
		"agents/marketing/skills/thumbnail/frame.svg": "<svg/>",
		"agents/operator/agent.yaml":                  "tools: all\n",
		"agents/operator/prompt.md":                   "You operate.\n",
		"agents/broken/agent.yaml":                    "tools: [rm_rf]\n",
		"agents/broken/prompt.md":                     "x\n",
		"chains/README.md":                            "The chains.\n",
		// A chain of command: marketing leads, the operator proposes.
		"chains/shots.yaml": "description: Shots of the site\nwhen: someone asks for shots\nlead: marketing\nsteps:\n  - {agent: marketing, does: Look at the site.}\n  - {agent: operator, does: Propose the shots.}\n",
		// One that merges by itself: the operator merges.
		"chains/pages.yaml": "description: Keeps a page current\nwhen: someone asks to keep a page current\nlead: marketing\nmerge: auto\nsteps:\n  - {agent: marketing, does: Look.}\n  - {agent: operator, does: Propose and merge.}\n",
	})
	private := true
	env.Repo("homepage", "site", map[string]string{"index.html": "<h1>Site</h1>\n"})
	env.Repo("homepage", "secret", map[string]string{"README.md": "secret\n"})
	if _, err := env.Git.PutRepo(context.Background(), "homepage", "secret", gitserver.RepoIn{Private: &private}); err != nil {
		t.Fatal(err)
	}
	env.Repo("homepage", "config", map[string]string{
		"members.yaml": "admins: [alice]\nmembers: [bob]\n",
		"grants.yaml":  "- {agent: marketing, repo: site, level: propose}\n",
	})
	return env, g
}

// changesOf are all changes of unit/repo, whatever their state.
func changesOf(env *gittest.Env, unit, repo string) []gitserver.ChangeOut {
	return env.Changes(unit, repo, "all")
}

// newFile is a patch that adds a file with lines.
func newFile(path string, lines ...string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n+%s\n", path, path, path, len(lines), strings.Join(lines, "\n+"))
}

type fakeVerifier map[string]Person

func (f fakeVerifier) Verify(_ context.Context, tok string) (Person, error) {
	if p, ok := f[tok]; ok {
		return p, nil
	}
	return Person{}, errors.New("bad token")
}

func setup(t *testing.T) (*MCP, *gittest.Env) {
	t.Helper()
	env, g := setupGit(t)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("query") == "bad(" {
			io.WriteString(w, `{"status":"error","error":"parse error"}`)
			return
		}
		// The storage tool's metrics: a pool on a Samsung, a volume of
		// homepage, which bob is in, and one of a unit he is not in.
		switch q := r.URL.Query().Get("query"); {
		case q == "garrison_zfs_pool_disk_info":
			io.WriteString(w, `{"status":"success","data":{"result":[{"metric":{"machine":"main","pool":"nvme-9100pro","disk":"nvme0n1","model":"Samsung SSD 9100 PRO 2TB","kind":"nvme","link":"PCIe 5 x4"},"value":[1,"1"]}]}}`)
			return
		case strings.HasPrefix(q, "garrison_zfs_dataset_used_bytes"):
			io.WriteString(w, `{"status":"success","data":{"result":[`+
				`{"metric":{"machine":"main","dataset":"nvme-9100pro/ns/homepage/stacks/todo/todo.homepage.db","unit":"homepage","kind":"app"},"value":[1,"1024"]},`+
				`{"metric":{"machine":"main","dataset":"nvme-9100pro/ns/secretlab/stacks/x/x.secretlab.data","unit":"secretlab","kind":"app"},"value":[1,"1024"]}]}}`)
			return
		case strings.HasPrefix(q, "garrison_zfs_"):
			io.WriteString(w, `{"status":"success","data":{"result":[]}}`)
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
				"spec":{"replicas":1,"template":{"spec":{"containers":[{"image":"git.garrison.example.com/homepage/todo:fedcba987654"}]}}},"status":{"readyReplicas":1}}]}`), nil
		}
		if name == "kubectl" && args[0] == "get" && args[1] == "virtualmachines.kubevirt.io" && slices.Contains(args, "--all-namespaces") {
			return []byte(`{"items":[{"metadata":{"name":"desk","labels":{"garrison.io/stack":"todo.homepage","garrison.unit":"homepage"}},
				"status":{"ready":true,"printableStatus":"Running"}}]}`), nil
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
	tools := &Tools{Git: g, Run: run, WorkDir: dir, Prometheus: prom.URL}
	return &MCP{Tools: tools, Verifier: fakeVerifier{"tok-alice": {Name: "alice", Admin: true}, "tok-bob": {Name: "bob"}, "tok-carol": {Name: "carol"}}}, env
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
	if isErr || !strings.Contains(text, "todo.homepage (commit fedcba987654)") || !strings.Contains(text, "  todo.homepage_web 1/1 git.garrison.example.com/homepage/todo:fedcba987654") || strings.Contains(text, "grafana") ||
		!strings.Contains(text, "  todo.homepage_desk 1/1 VM, running") ||
		!strings.Contains(text, "  at https://todo.homepage.example.com/\n  at https://dev-todo.homepage.example.com/") {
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
	// storage: every pool with its drive, and only the volumes of bob's units.
	if text, isErr = callText(t, m, "tok-bob", "storage", map[string]any{}); isErr || !strings.Contains(text, "Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)") ||
		!strings.Contains(text, "homepage, todo.homepage, db: main/nvme-9100pro") || strings.Contains(text, "secretlab") {
		t.Errorf("storage = %q", text)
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
	m, env := setup(t)
	text, isErr := callText(t, m, "tok-bob", "propose_change", args)
	if !isErr || !strings.Contains(text, "not allowed: bob") || len(changesOf(env, "garrison", "grafana")) != 0 {
		t.Errorf("bob: %q", text)
	}
	text, isErr = callText(t, m, "tok-alice", "propose_change", args)
	chs := changesOf(env, "garrison", "grafana")
	if isErr || len(chs) != 1 || !strings.HasSuffix(text, "Review it: "+chs[0].URL) || !strings.Contains(text, "Nothing is changed yet") {
		t.Fatalf("alice: %q, %d changes", text, len(chs))
	}
	if chs[0].Author != "alice" || env.Read("garrison", "grafana", "compose.yaml", chs[0].Head) != "services: {x: {}}\n" {
		t.Errorf("the change: %+v", chs[0])
	}
}

func TestARoutineThatWouldBeRefusedIsNotProposed(t *testing.T) {
	m, env := setup(t)
	for _, c := range []struct{ content, want string }{
		{"- agent: marketing\n  name: shots\n  schedule: \"0 9 * * *\"\n  owner: alice\n  task: Take a screenshot: then stop.\n", "mapping values are not allowed"},
		{"- {agent: painter, name: shots, schedule: \"0 9 * * *\", owner: alice, task: x}\n", `there is no agent "painter"`},
	} {
		args := map[string]any{"unit": "homepage", "repo": "config", "path": "routines.yaml", "content": c.content, "title": "Shots"}
		text, isErr := callText(t, m, "tok-alice", "propose_change", args)
		if !isErr || !strings.Contains(text, "routines.yaml would be refused, so nothing was proposed") || !strings.Contains(text, c.want) || !strings.Contains(text, "double quotes") || len(changesOf(env, "homepage", "config")) != 0 {
			t.Errorf("%q: %q", c.content, text)
		}
	}
}

func TestPatchesActAsThePersonAndAddUp(t *testing.T) {
	m, env := setup(t)
	args := map[string]any{"unit": "garrison", "repo": "grafana", "patch": newFile("x", "x"), "title": "Add x"}
	if text, isErr := callText(t, m, "tok-bob", "propose_patch", args); !isErr || !strings.Contains(text, "not allowed") {
		t.Fatalf("bob: %q", text)
	}
	text, isErr := callText(t, m, "tok-alice", "propose_patch", args)
	chs := changesOf(env, "garrison", "grafana")
	if isErr || len(chs) != 1 || !strings.HasSuffix(text, chs[0].URL) {
		t.Fatalf("alice: %q", text)
	}
	branch := chs[0].Head
	if chs[0].Author != "alice" || !strings.HasPrefix(branch, "change/alice-") || !strings.Contains(text, "Branch: "+branch+"\n") || env.Read("garrison", "grafana", "x", branch) != "x\n" {
		t.Fatalf("first patch %+v; %q", chs[0], text)
	}
	// More on the same branch: no new change.
	args["branch"], args["patch"] = branch, newFile("y", "y")
	if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); isErr || len(changesOf(env, "garrison", "grafana")) != 1 || env.Read("garrison", "grafana", "y", branch) != "y\n" {
		t.Fatalf("follow-up: %q", text)
	}
	// Never onto main or any branch that is not a change's.
	args["patch"] = newFile("z", "z")
	for _, b := range []string{"main", "dev", "change/../main"} {
		args["branch"] = b
		if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); !isErr {
			t.Errorf("branch %s: %q", b, text)
		}
	}
	if env.Read("garrison", "grafana", "z", "main") != "" {
		t.Error("a patch went onto main")
	}
	args["branch"] = ""
	args["patch"] = " "
	if _, isErr := callText(t, m, "tok-alice", "propose_patch", args); !isErr {
		t.Error("an empty patch was proposed")
	}
}

func TestAgentEndpointsServeOnlyTheirTools(t *testing.T) {
	m, env := setup(t)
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
	if got := names("/mcp"); len(got) != len(ToolNames())-4-len(AgentServiceTools) { // no merge_change, propose_skill, propose_chain or propose_blueprint, nor the agent service's
		t.Errorf("/mcp tools = %v", got)
	}
	// A tool the agent lacks is refused before anything happens.
	_, out := rpcAt(t, m, "/mcp/homepage/reader", "tok-alice", "tools/call", map[string]any{"name": "propose_change", "arguments": map[string]any{
		"unit": "garrison", "repo": "grafana", "path": "compose.yaml", "content": "x", "title": "t"}})
	if out["error"] == nil || len(changesOf(env, "garrison", "grafana")) != 0 {
		t.Errorf("reader proposed a change: %v", out)
	}
	// The agent service names the agent in a header, on the one /mcp connection.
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

func TestCatalogReadsUnknownAgentsFromGit(t *testing.T) {
	_, g := setupGit(t)
	c := &Catalog{Git: g}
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

// A grant merged after the catalog first read an agent counts once it
// reads the units again: before, the agent stayed as first read.
func TestCatalogReadsTheUnitsAgain(t *testing.T) {
	_, g := setupGit(t)
	c := &Catalog{Git: g}
	c.Set([]agents.Agent{{Unit: "homepage", Name: "marketing", Description: "as first read"}})
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a, ok := c.Lookup(context.Background(), "homepage/marketing"); !ok || a.Description != "Media" {
		t.Errorf("homepage/marketing after a refresh: %+v %v", a, ok)
	}
	if _, ok := c.Get("garrison/operator"); !ok {
		t.Error("garrison's agents are not read")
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
		"https://git:3000/":                 false,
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
	none := func() (SignIn, error) { return SignIn{}, nil }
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
	if _, err := tools.Call(context.Background(), Person{Name: "bob", Token: "bobs"}, scout, "browse", json.RawMessage(`{"url":"https://todo.example.com/"}`)); err == nil || !strings.Contains(err.Error(), "does not use Garrison's pages") {
		t.Errorf("the scout on Garrison's pages: %v", err)
	}
	if BrowserProxyPassword("k", "todo/scout") == BrowserProxyPassword("k", "todo/coder") || BrowserProxyPassword("k", "a") == BrowserProxyPassword("j", "a") {
		t.Error("the proxy passwords do not tell agents or keys apart")
	}
}

func TestScreenshotChecksBeforeShooting(t *testing.T) {
	m, env := setup(t)
	// No browser set up: refused, nothing proposed.
	if text, isErr := callText(t, m, "tok-alice", "screenshot", map[string]any{"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.garrison.example.com/", "title": "t"}); !isErr || !strings.Contains(text, "no browser") {
		t.Errorf("without a browser: %q %v", text, isErr)
	}
	m.Tools.Browser = &Browser{URL: "http://127.0.0.1:1", Domain: "example.com"}
	// bob may not write to grafana: refused before the browser runs (which
	// here would fail differently).
	if text, isErr := callText(t, m, "tok-bob", "screenshot", map[string]any{"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.garrison.example.com/", "title": "t"}); !isErr || !strings.Contains(text, "not allowed") {
		t.Errorf("bob: %q %v", text, isErr)
	}
	for name, args := range map[string]map[string]any{
		"not a png":     {"unit": "garrison", "repo": "grafana", "path": "a.jpg", "url": "https://grafana.garrison.example.com/", "title": "t"},
		"too wide":      {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://grafana.garrison.example.com/", "title": "t", "width": 9000},
		"another site":  {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "https://example.org/", "title": "t"},
		"internal host": {"unit": "garrison", "repo": "grafana", "path": "a.png", "url": "http://git:3000/", "title": "t"},
	} {
		if text, isErr := callText(t, m, "tok-alice", "screenshot", args); !isErr {
			t.Errorf("%s: accepted: %q", name, text)
		}
	}
	if n := len(changesOf(env, "garrison", "grafana")); n != 0 {
		t.Errorf("%d changes opened", n)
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
	m, env := setup(t)
	lines := make([]string, 100000)
	for i := range lines {
		lines[i] = "a line of the file"
	}
	patch := newFile("x", lines...) // about 2 MB
	code, out := rpc(t, m, "tok-alice", "tools/call", map[string]any{"name": "propose_patch",
		"arguments": map[string]any{"unit": "garrison", "repo": "grafana", "patch": patch, "title": "Add x"}})
	if code != http.StatusOK || out["error"] != nil || len(changesOf(env, "garrison", "grafana")) != 1 {
		t.Fatalf("%d %v", code, out)
	}
	// Beyond the limit the tool says so itself.
	patch = strings.Repeat("+", MaxPatch+1)
	text, isErr := callText(t, m, "tok-alice", "propose_patch", map[string]any{"unit": "garrison", "repo": "grafana", "patch": patch, "title": "Add x"})
	if !isErr || !strings.Contains(text, "larger than 8 MB") {
		t.Errorf("a patch beyond the limit: %.200q", text)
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
		"https://garrison.example.com/":     true, // the dashboard
		"https://example.com/":              false,
		"https://todo.example.com/x":        true,
		"https://todo-api.example.com/":     true,
		"https://blog.example.com/":         false, // public: the app would see the token
		"https://unknown.example.com/":      false,
		"https://git.garrison.example.com/": false,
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

// An agent's browser gets into an app for the unit's people by a pass, only
// for someone who is one of them.
func TestThePassIsForWhomTheAgentWorks(t *testing.T) {
	m, _ := setup(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "applied.json"), []byte(`{"apps":{
		"homepage/todo@main":{"unit":"homepage","stack":"todo","private":true,"unit_only":true,"hosts":["todo.homepage"]},
		"homepage/blog@main":{"unit":"homepage","stack":"blog","private":true,"hosts":["blog.homepage"]}}}`), 0o644)
	tools := m.Tools
	tools.WorkDir = dir
	b := &Browser{Domain: "example.com", Private: tools.PrivateHost, Unit: tools.UnitOnlyAt, PlayerKey: []byte("k")}
	sentry := &agents.Agent{Unit: "garrison", Name: "sentry"}
	theirs := &agents.Agent{Unit: "homepage", Name: "coder"}
	others := &agents.Agent{Unit: "shop", Name: "coder"}
	for what, c := range map[string]struct {
		p     Person
		agent *agents.Agent
		url   string
		want  bool
	}{
		"alice of the unit":                   {Person{Name: "alice"}, sentry, "https://todo.homepage.example.com/", true},
		"a stranger through a wide agent":     {Person{Name: "mallory"}, sentry, "https://todo.homepage.example.com/", false},
		"a stranger through the unit's agent": {Person{Name: "mallory"}, theirs, "https://todo.homepage.example.com/", false},
		"a root admin":                        {Person{Name: "root", Admin: true}, sentry, "https://todo.homepage.example.com/", true},
		"the unit's agent by itself":          {Person{Name: "agent-homepage-coder", Unattended: true}, theirs, "https://todo.homepage.example.com/", true},
		"another unit's agent by itself":      {Person{Name: "agent-shop-coder", Unattended: true}, others, "https://todo.homepage.example.com/", false},
		"an app for everyone needs none":      {Person{Name: "alice"}, sentry, "https://blog.homepage.example.com/", false},
		"a page elsewhere":                    {Person{Name: "alice"}, sentry, "https://todo.homepage.example.com.evil.org/", false},
	} {
		got := b.pass(c.url, SignIn{Token: "t", May: tools.mayOpen(t.Context(), c.p, c.agent)})
		if (got != "") != c.want {
			t.Errorf("%s: pass %q", what, got)
		}
	}
	if !tools.PrivateHost("blog.homepage") || tools.UnitOnlyAt("blog.homepage") != "" || tools.UnitOnlyAt("todo.homepage") != "homepage" {
		t.Error("which apps are for the unit alone")
	}
}

func TestARoutineIsAddedAsItWillBeChecked(t *testing.T) {
	m, env := setup(t)
	env.Write("homepage", "config", "main", "Routines", map[string]string{"routines.yaml": "# Ours.\n- agent: operator\n  name: hourly\n  every: 1h\n  owner: alice\n  task: \"Look around.\"\n"})
	prs := func() int { return len(changesOf(env, "homepage", "config")) }
	// last are the files the newest change of homepage/config changes.
	last := func() map[string]string {
		chs := changesOf(env, "homepage", "config")
		var n int64
		for _, c := range chs {
			n = max(n, c.Number)
		}
		return changeFiles(t, env, "homepage", "config", n)
	}
	args := map[string]any{"unit": "homepage", "agent": "marketing", "name": "morning-shot", "schedule": "0 9 * * *",
		"task": "Take a screenshot of https://site.example.com/: then propose it.", "repo": "site"}
	text, isErr := callText(t, m, "tok-alice", "add_routine", args)
	if isErr || prs() != 1 || !strings.Contains(text, "the routine morning-shot of marketing, on the schedule 0 9 * * *, for alice") ||
		!strings.Contains(text, "grants that its runs may use with nobody watching (grants.yaml): marketing in homepage/site.") {
		t.Fatalf("%q, prs %d", text, prs())
	}
	files := last()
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
		if text, isErr := callText(t, m, "tok-alice", "add_routine", a); !isErr || prs() != 1 {
			t.Errorf("%v: %q", bad, text)
		}
	}
	if text, isErr := callText(t, m, "tok-bob", "add_routine", map[string]any{"unit": "garrison", "agent": "marketing", "name": "x", "task": "x", "every": "1h"}); !isErr || !strings.Contains(text, "not allowed") {
		t.Errorf("a routine in garrison, by bob: %q", text)
	}

	// A chain: its lead runs it, and the grants go to the agents of the
	// chain that propose, not to the lead, which only looks.
	text, isErr = callText(t, m, "tok-alice", "add_routine", map[string]any{"unit": "homepage", "chain": "shots", "name": "weekly-shots", "schedule": "0 7 * * 1", "repos": []string{"site", "docs"}})
	if isErr || prs() != 2 || !strings.Contains(text, "the routine weekly-shots of marketing") ||
		!strings.Contains(text, "operator in homepage/site, operator in homepage/docs.") {
		t.Fatalf("a chain: %q, prs %d", text, prs())
	}
	files = last()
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
	text, isErr = callText(t, m, "tok-alice", "add_routine", map[string]any{"unit": "homepage", "chain": "pages", "name": "on-topics",
		"on_push": map[string]any{"repo": "site", "branch": "main", "paths": []string{"topics.md"}}, "repos": []string{"site"}})
	if isErr || prs() != 3 || !strings.Contains(text, "when main of site moves, changing topics.md") ||
		!strings.Contains(text, "operator merging into main of homepage/site (merge: auto in its chain)") {
		t.Fatalf("a chain that merges: %q", text)
	}
	files = last()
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
		if text, isErr := callText(t, m, "tok-alice", "add_routine", a); !isErr || prs() != 3 {
			t.Errorf("%v: %q", bad, text)
		}
	}
}

func TestAPatchedStackTheDeployerWouldRefuseIsTakenBack(t *testing.T) {
	m, env := setup(t)
	args := map[string]any{"unit": "homepage", "repo": "config", "patch": newFile("stacks/site.yaml", "source: homepage/site"), "title": "Site"}
	text, isErr := callText(t, m, "tok-alice", "propose_patch", args)
	if !isErr || !strings.Contains(text, "stacks/site.yaml would be refused") || !strings.Contains(text, "source") || !strings.Contains(text, "taken back") {
		t.Fatalf("%q", text)
	}
	takenBack(t, env, 1)

	// Nor one of the unit's own code that nobody could tell the health of.
	args["patch"] = newFile("stacks/site.yaml", "source: site", "entrypoint: web", "services:",
		`  web: { image: "{{registry}}/homepage/site:{{commit}}", port: 80 }`, "environments:", "  main: {}")
	text, isErr = callText(t, m, "tok-alice", "propose_patch", args)
	if !isErr || !strings.Contains(text, "names no health check for web") || !strings.Contains(text, "as the app's README shows it") {
		t.Fatalf("%q", text)
	}
	takenBack(t, env, 2)
}

// takenBack: homepage/config has n changes, all closed, their branches gone.
func takenBack(t *testing.T, env *gittest.Env, n int) {
	t.Helper()
	chs := changesOf(env, "homepage", "config")
	if len(chs) != n {
		t.Fatalf("%d changes", len(chs))
	}
	bs, _ := env.Git.Branches(context.Background(), "homepage", "config")
	for _, c := range chs {
		if c.State != gitserver.Closed || slices.ContainsFunc(bs, func(b gitserver.BranchOut) bool { return b.Name == c.Head }) {
			t.Errorf("#%d: %s, its branch %s", c.Number, c.State, c.Head)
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
	m, env := setup(t)
	args := map[string]any{"unit": "homepage", "repo": "config", "patch": newFile("routines.yaml",
		"- agent: marketing", "  name: shots", `  schedule: "0 9 * * *"`, "  owner: alice", "  task: Shoot: then stop."), "title": "Shots"}
	text, isErr := callText(t, m, "tok-alice", "propose_patch", args)
	if !isErr || !strings.Contains(text, "routines.yaml would be refused") || !strings.Contains(text, "taken back") {
		t.Fatalf("%q", text)
	}
	takenBack(t, env, 1)
	// Other files of the config are not checked here.
	args["patch"] = newFile("README.md", "Shoot: then stop.")
	if text, isErr := callText(t, m, "tok-alice", "propose_patch", args); isErr || len(env.Changes("homepage", "config", "open")) != 1 {
		t.Errorf("README: %q", text)
	}
}

// TestBrokenFilesOfAnyRepoAreNotProposed: garrison/files, as the Git
// server checks every push, before a change of any repo is opened (a
// file) or kept (a patch).
func TestBrokenFilesOfAnyRepoAreNotProposed(t *testing.T) {
	m, env := setup(t)
	args := map[string]any{"unit": "garrison", "repo": "grafana", "path": "dashboards/shop.json", "content": "{\"title\": \"Shop\",\n}", "title": "Shop"}
	text, isErr := callText(t, m, "tok-alice", "propose_change", args)
	if !isErr || !strings.Contains(text, "garrison/files would refuse dashboards/shop.json, so nothing was proposed: not valid JSON: line 2") || len(changesOf(env, "garrison", "grafana")) != 0 {
		t.Fatalf("a broken dashboard: %q", text)
	}
	patch := map[string]any{"unit": "garrison", "repo": "grafana", "patch": newFile("values.yaml", "replicas: [1"), "title": "Values"}
	text, isErr = callText(t, m, "tok-alice", "propose_patch", patch)
	if !isErr || !strings.Contains(text, "its files would be refused: the check garrison/files failed: values.yaml: not valid YAML") || !strings.Contains(text, "taken back") {
		t.Fatalf("a broken YAML file: %q", text)
	}
	if open := env.Changes("garrison", "grafana", "open"); len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
	patch["patch"] = newFile("values.yaml", "replicas: 1")
	if text, isErr := callText(t, m, "tok-alice", "propose_patch", patch); isErr || len(env.Changes("garrison", "grafana", "open")) != 1 {
		t.Fatalf("a good one: %q", text)
	}
}
