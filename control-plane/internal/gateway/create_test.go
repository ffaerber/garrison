package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/stack"
)

func TestMakingUnitsAndRepos(t *testing.T) {
	env, g := newGit(t)
	env.Person("alice", true)
	env.Person("bob", false)
	env.Unit("homepage", []string{"alice"}, nil)
	var readied []string
	tools := &Tools{Git: g,
		Ready: func(_ context.Context, ns string) (string, error) {
			readied = append(readied, ns)
			return "https://app.garrison.home.test/u/" + ns, nil
		},
		UnitChannel: func(_ context.Context, ns string) (string, error) {
			return "https://app.garrison.home.test/u/" + ns, nil
		}}
	call := func(who, tool string, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		return tools.Call(context.Background(), Person{Name: who}, nil, tool, raw)
	}
	// The agent answers once the unit is set up, not before.
	if out, err := call("alice", "create_unit", map[string]any{"name": "photos", "description": "Our photos"}); err != nil || !strings.Contains(out, "alice as its first admin") ||
		!strings.Contains(out, "It is ready") || !strings.Contains(out, "where its people talk to its agents: https://app.garrison.home.test/u/photos") || len(readied) != 1 {
		t.Errorf("alice: %q %v %v", out, err, readied)
	}
	if u, err := env.Git.Unit(context.Background(), "photos"); err != nil || !slices.Equal(u.Admins, []string{"alice"}) || u.Description != "Our photos" {
		t.Errorf("photos: %+v %v", u, err)
	}
	if _, err := call("bob", "create_unit", map[string]any{"name": "bobs"}); err == nil || !strings.Contains(err.Error(), "only root admins may") {
		t.Errorf("bob: %v", err)
	}
	if _, err := call("alice", "create_unit", map[string]any{"name": "homepage"}); err == nil || !strings.Contains(err.Error(), "already") ||
		!strings.Contains(err.Error(), "its page is https://app.garrison.home.test/u/homepage") {
		t.Errorf("an existing one: %v", err)
	}
	for _, bad := range []string{"Photos", "a.b", "../x", "garrison", "bob"} {
		if _, err := call("alice", "create_unit", map[string]any{"name": bad}); err == nil {
			t.Errorf("unit %q made", bad)
		}
	}
	if out, err := call("alice", "create_repo", map[string]any{"unit": "photos", "repo": "immich", "template": "none"}); err != nil || !strings.Contains(out, env.URL+"/photos/immich") {
		t.Errorf("repo: %q %v", out, err)
	}
	if got := env.Read("photos", "immich", "README.md", "main"); got != "# immich\n" {
		t.Errorf("its README: %q", got)
	}
	if _, err := call("alice", "create_repo", map[string]any{"unit": "photos", "repo": "photos", "template": "none"}); err == nil || !strings.Contains(err.Error(), "the unit's own name; name the part it is: web") {
		t.Errorf("a repo named like its unit: %v", err)
	}
	if _, err := call("bob", "create_repo", map[string]any{"unit": "photos", "repo": "mine", "template": "none"}); err == nil || !strings.Contains(err.Error(), "may not make repos in photos") {
		t.Errorf("bob's repo: %v", err)
	}
	for _, bad := range []string{"config", "Immich", "a_b"} {
		if _, err := call("alice", "create_repo", map[string]any{"unit": "photos", "repo": bad, "template": "none"}); err == nil {
			t.Errorf("repo %q made", bad)
		}
	}
	if rs, _ := env.Git.Repos(context.Background(), "photos"); len(rs) != 1 {
		t.Errorf("photos has %d repos", len(rs))
	}
	// Not without a person.
	raw, _ := json.Marshal(map[string]any{"name": "x"})
	if _, err := tools.Call(context.Background(), Person{Name: "agent-x", Unattended: true, Owner: "alice"}, nil, "create_unit", raw); err == nil {
		t.Error("a routine made a unit")
	}
}

func TestTheApprovalCheckReadsStacks(t *testing.T) {
	env, g := newGit(t)
	env.Repo("homepage", "config", map[string]string{"members.yaml": "admins: []\n"})
	env.Repo("homepage", "todo", nil)
	env.Write("homepage", "config", "head", "Stacks", map[string]string{
		"stacks/todo.yaml":      "source: todo\nentrypoint: web\nservices:\n  web: { image: a, port: 80 }\n  api: { image: \"b:{{commit:todo}}\", port: 81, public: api }\nenvironments:\n  main: {}\n",
		"stacks/front.yaml":     "source: todo\nentrypoint: web\nservices:\n  web: { image: \"w:{{commit:todo-web}}\", port: 80 }\nenvironments:\n  main: {}\n",
		"stacks/ghost.yaml":     "source: ghost\nentrypoint: web\nservices:\n  web: { image: a, port: 80 }\nenvironments:\n  main: {}\n",
		"stacks/broken.yaml":    "entrypoint: web\n",
		"stacks/named.yaml":     "stack: other\nentrypoint: web\nservices:\n  web: { image: a, port: 80 }\nenvironments:\n  main: {}\n",
		"stacks/notes.txt":      "notes\n",
		"restores/good.yaml":    "stack: todo\nsnapshot: deploy-20261113-150405-abc1234\n",
		"restores/nostack.yaml": "stack: broken\nsnapshot: s1\n",
		"restores/noenv.yaml":   "stack: todo\nenvironment: dev\nsnapshot: s1\n",
		"restores/bad.yaml":     "stack: todo\n",
	})
	problems, err := g.stackProblems(context.Background(), "homepage", "head")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(problems, "\n")
	for _, want := range []string{"stacks/ghost.yaml: there is no repo homepage/ghost", "stacks/front.yaml: an image names the commit of homepage/todo-web", "stacks/broken.yaml:", "stacks/named.yaml: stack: other", "stacks/notes.txt: stacks/ holds only",
		"restores/nostack.yaml: there is no valid stack broken", "restores/noenv.yaml: todo has no environment dev", "restores/bad.yaml: snapshot must be"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "todo.yaml") || strings.Contains(got, "good.yaml") {
		t.Errorf("a good stack has problems:\n%s", got)
	}
	env.Repo("garrison", "config", map[string]string{"stacks/todo.yaml": "entrypoint: web\n"})
	if problems, _ := g.stackProblems(context.Background(), "garrison", "main"); len(problems) == 0 || !strings.Contains(problems[0], "garrison holds the platform") {
		t.Errorf("garrison: %v", problems)
	}
}

// A repo from a template starts with a working app, written as the person,
// its README naming the stack to propose.
func TestARepoFromATemplate(t *testing.T) {
	env, g := newGit(t)
	env.Unit("lab", []string{"alice"}, nil)
	tools := &Tools{Git: g}
	raw, _ := json.Marshal(map[string]any{"unit": "lab", "repo": "example", "template": "web"})
	out, err := tools.Call(context.Background(), Person{Name: "alice"}, nil, "create_repo", raw)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := env.Git.Tree(context.Background(), "lab", "example", "main")
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) string { return env.Read("lab", "example", p, "main") }
	if len(tree) < 5 || !strings.Contains(read("page.html"), "<h1>App</h1>") || !strings.Contains(read("go.mod"), "module example") || read("main.go.tmpl") != "" ||
		!strings.Contains(read(".garrison/build.yaml"), "buildctl") || !strings.Contains(read("Dockerfile"), "EXPOSE 8080") ||
		!strings.Contains(read("README.md"), `image: "{{registry}}/lab/example:{{commit}}"`) {
		t.Errorf("made: %+v", tree)
	}
	if cs, _ := env.Git.Commits(context.Background(), "lab", "example", "main", "", 1); len(cs) != 1 || !strings.Contains(cs[0].Message, "template web") || cs[0].Author != "alice" {
		t.Errorf("written: %+v", cs)
	}
	if !strings.Contains(out, "from the template web") || !strings.Contains(out, "source: example") {
		t.Errorf("out: %s", out)
	}
	raw, _ = json.Marshal(map[string]any{"unit": "lab", "repo": "other", "template": "../unit-config"})
	if _, err := tools.Call(context.Background(), Person{Name: "alice"}, nil, "create_repo", raw); err == nil {
		t.Error("a template outside app/")
	}
}

func TestAConfigFileTheDeployerWouldRefuseIsNotProposed(t *testing.T) {
	valid := "entrypoint: web\nservices:\n  web:\n    image: traefik/whoami:v1.11\n    port: 80\nenvironments:\n  main: {}\n"
	for _, c := range []struct{ ns, repo, path, content, want string }{
		{"photos", "config", "stacks/gallery.yaml", valid, ""},
		{"photos", "config", "config/stacks/gallery.yaml", valid, "propose stacks/gallery.yaml, not config/stacks/gallery.yaml"},
		{"photos", "config", "stacks/gallery.yaml", "services:\n  web:\n    image: traefik/whoami:v1.11\n", "the deployer would refuse stacks/gallery.yaml"},
		{"photos", "config", "stacks/gallery.yaml", "source: gallery\nentrypoint: web\nservices:\n  web:\n    image: \"{{registry}}/photos/gallery:{{commit}}\"\n    port: 80\nenvironments:\n  main: {}\n", "stacks/gallery.yaml names no health check for web"},
		{"photos", "config", "stacks/gallery.yaml", "source: gallery\nentrypoint: web\nservices:\n  web:\n    image: \"{{registry}}/photos/gallery:{{commit}}\"\n    port: 80\n    health: /healthz\nenvironments:\n  main: {}\n", ""},
		{"photos", "config", "stacks/gallery", valid, "holds only <name>.yaml files"},
		{"photos", "config", "README.md", "anything", ""},
		{"photos", "gallery", "config/stacks/x.yaml", "anything", ""}, // an app's repo: its own business
	} {
		err := checkConfigFile(c.ns, c.repo, c.path, c.content)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s/%s %s: %v, want %q", c.ns, c.repo, c.path, err, c.want)
		}
	}
}

// A repo made empty, its template forgotten, is filled by create_repo with
// the template, while it holds only its README; one with more is refused.
func TestATemplateFillsARepoMadeEmpty(t *testing.T) {
	env, g := newGit(t)
	env.Unit("lab", []string{"alice"}, nil)
	tools := &Tools{Git: g}
	call := func(args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		return tools.Call(context.Background(), Person{Name: "alice"}, nil, "create_repo", raw)
	}
	if _, err := call(map[string]any{"unit": "lab", "repo": "example", "template": "none"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(map[string]any{"unit": "lab", "repo": "example", "template": "none"}); err == nil || !strings.Contains(err.Error(), "exists already, empty but for its README: to fill it from a template, call create_repo again with template set") {
		t.Errorf("again without a template: %v", err)
	}
	if _, err := call(map[string]any{"unit": "lab", "repo": "example"}); err == nil || !strings.Contains(err.Error(), "template is required: one of") || !strings.Contains(err.Error(), "or none for an empty repo") {
		t.Errorf("no template given: %v", err)
	}
	out, err := call(map[string]any{"unit": "lab", "repo": "example", "template": "web"})
	if err != nil || env.Read("lab", "example", "Dockerfile", "main") == "" || !strings.Contains(out, "from the template web") || !strings.Contains(out, env.URL+"/lab/example") {
		t.Errorf("bare: %q %v", out, err)
	}
	if _, err := call(map[string]any{"unit": "lab", "repo": "example", "template": "web"}); err == nil || !strings.Contains(err.Error(), "exists already") {
		t.Errorf("with code: %v", err)
	}
}

// The approval check refuses a changed stack the deployer would not place
// (its data on two machines), and leaves unchanged ones to the deployer.
func TestAStackOnTwoMachinesIsRefusedOnReview(t *testing.T) {
	plain := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes: { data: { dataset: database, size: 1Gi, path: /d } }\nenvironments:\n  main: {}\n"
	withShare := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes:\n      data: { dataset: database, size: 1Gi, path: /d }\n      library: { share: media, path: /srv }\nenvironments:\n  main: {}\n"
	env, g := newGit(t)
	env.Repo("photos", "config", map[string]string{"stacks/photos-filebrowser.yaml": plain, "stacks/photos-old.yaml": withShare, "stacks/photos-other.yaml": plain})
	env.Write("photos", "config", "head", "Share", map[string]string{"stacks/photos-filebrowser.yaml": withShare})
	var asked []string
	g.Place = func(_ context.Context, s *stack.Stack, env, own string) error {
		asked = append(asked, s.Name)
		if s.Name == "photos-other" {
			return errors.New("the cluster does not answer")
		}
		return fmt.Errorf("%w (the share media on main; its own data on node2)", &apply.ErrMachines{Env: s.Hostname(env)})
	}
	problems, err := g.stackProblems(context.Background(), "photos", "head")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(problems, "\n")
	if len(problems) != 1 || !strings.Contains(got, "stacks/photos-filebrowser.yaml: photos-filebrowser.photos would mount data of more than one machine (the share media on main; its own data on node2)") {
		t.Errorf("problems: %s", got)
	}
	// photos-old is as on main: the deployer's to tell; photos-other changed
	// nothing either, and an error that is not a refusal never fails a check.
	if strings.Join(asked, " ") != "photos-filebrowser" {
		t.Errorf("asked about %v", asked)
	}
}

func TestAnAgentHearsOfAStackOnTwoMachinesBeforeProposing(t *testing.T) {
	plain := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes: { data: { dataset: database, size: 1Gi, path: /d } }\nenvironments:\n  main: {}\n"
	withShare := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes:\n      data: { dataset: database, size: 1Gi, path: /d }\n      library: { share: media, path: /srv }\nenvironments:\n  main: {}\n"
	env, g := newGit(t)
	env.Repo("photos", "config", map[string]string{"stacks/photos-db.yaml": plain})
	g.Place = func(_ context.Context, s *stack.Stack, env, own string) error {
		if len(s.Services["web"].Volumes) < 2 {
			return nil
		}
		e := &apply.ErrMachines{Env: s.Hostname(env), Stack: s.Name, Environment: env, Own: "main", Shares: map[string]string{"media": "node2"}}
		return fmt.Errorf("%w (…). %s", e, e.WaysOut())
	}
	tools := &Tools{Git: g}
	ctx := context.Background()
	err := tools.checkPlace(ctx, "photos", ConfigRepo, map[string]string{"stacks/photos-db.yaml": withShare})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "nothing was proposed") ||
		!strings.Contains(err.Error(), "moves/photos-db.yaml with stack: photos-db, environment: main, to: node2") ||
		!strings.Contains(err.Error(), "ways out") {
		t.Errorf("refused: %v", err)
	}
	// Unchanged from main, another file, an app repo: nothing to say.
	for _, c := range []struct{ repo, path, content string }{
		{ConfigRepo, "stacks/photos-db.yaml", plain},
		{ConfigRepo, "members.yaml", withShare},
		{"app", "stacks/photos-db.yaml", withShare},
	} {
		if err := tools.checkPlace(ctx, "photos", c.repo, map[string]string{c.path: c.content}); err != nil {
			t.Errorf("%s %s: %v", c.repo, c.path, err)
		}
	}
}

func TestTheApprovalCheckCommentsItsRefusalOncePerCommit(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "config", map[string]string{"members.yaml": "admins: [alice]\n"})
	ch := env.Change("alice", "todo", "config", "change/alice-1", "Todo", "", map[string]string{"stacks/todo.yaml": "x\n"})
	ctx := context.Background()
	comments := func() (out []string) {
		for _, c := range env.Get("todo", "config", ch.Number).Comments {
			out = append(out, c.Body)
		}
		return out
	}
	long := "stacks/todo.yaml: todo would mount data of more than one machine (…). Ways out: move it to node2 first, without the share: moves/todo.yaml with stack: todo, environment: main, to: node2"
	for range 2 {
		if err := g.commentFailure(ctx, "todo", int(ch.Number), "abc123", []string{long}); err != nil {
			t.Fatal(err)
		}
	}
	if bodies := comments(); len(bodies) != 1 || !strings.Contains(bodies[0], "- "+long) || !strings.Contains(bodies[0], "<!-- garrison/approval abc123 -->") {
		t.Fatalf("comments: %q", bodies)
	}
	g.commentFailure(ctx, "todo", int(ch.Number), "def456", []string{long}) // a new commit, failing still
	if bodies := comments(); len(bodies) != 2 {
		t.Errorf("a new commit: %d comments", len(bodies))
	}
}

func TestAMigrationMakesWayForAStackOnReview(t *testing.T) {
	plain := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes: { data: { dataset: database, size: 1Gi, path: /d } }\nenvironments:\n  main: {}\n"
	withShare := "entrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes:\n      data: { dataset: database, size: 1Gi, path: /d }\n      library: { share: media, path: /srv }\nenvironments:\n  main: {}\n"
	env, g := newGit(t)
	env.Repo("todo", "config", map[string]string{"stacks/web.yaml": plain})
	env.Write("todo", "config", "head", "Share", map[string]string{"stacks/web.yaml": withShare})
	// todo's own data is on main, the share on node2.
	g.Place = func(_ context.Context, s *stack.Stack, env, own string) error {
		if own == "" {
			own = "main"
		}
		if _, shared := s.Services["web"].Volumes["library"]; shared && own != "node2" {
			return &apply.ErrMachines{Env: s.Hostname(env)}
		}
		return nil
	}
	ctx := context.Background()
	problems, err := g.stackProblems(ctx, "todo", "head")
	if err != nil || len(problems) != 1 || !strings.Contains(problems[0], "web.todo would mount data of more than one machine") {
		t.Fatalf("alone: %v %v", problems, err)
	}
	migrate := func(m string) {
		env.Write("todo", "config", "head", "Migration", map[string]string{"migrations/web.yaml": m})
	}
	migrate("steps:\n  - move: { stack: web, to: node2 }\n  - apply: { stack: web }\n")
	if problems, err = g.stackProblems(ctx, "todo", "head"); err != nil || len(problems) != 0 {
		t.Errorf("with its migration: %v %v", problems, err)
	}
	migrate("steps:\n  - apply: { stack: web }\n  - move: { stack: web, to: node2 }\n")
	if problems, _ = g.stackProblems(ctx, "todo", "head"); len(problems) != 1 {
		t.Errorf("a move after the apply makes no way: %v", problems)
	}
	migrate("steps:\n  - move: { stack: notes, to: node2 }\n")
	if problems, _ = g.stackProblems(ctx, "todo", "head"); !strings.Contains(strings.Join(problems, "\n"), "migrations/web.yaml: step 1: there is no stack notes") {
		t.Errorf("a stack not there: %v", problems)
	}
}

// An environment that does not run, as its repo has no branch for it, is
// not placed: only what runs must be on one machine.
func TestOnlyEnvironmentsThatRunArePlaced(t *testing.T) {
	withDev := "source: app\nentrypoint: web\nservices:\n  web:\n    image: a\n    port: 80\n    volumes:\n      data: { dataset: database, size: 1Gi, path: /d }\n      library: { share: media, path: /srv }\nenvironments:\n  main: {}\n  dev: {}\n  preview: {}\n"
	env, g := newGit(t)
	env.Repo("todo", "config", map[string]string{"members.yaml": "admins: []\n"})
	env.Write("todo", "config", "head", "Todo", map[string]string{"stacks/web.yaml": withDev})
	env.Repo("todo", "app", map[string]string{"README.md": "app\n"})
	var asked []string
	g.Place = func(_ context.Context, s *stack.Stack, env, own string) error {
		asked = append(asked, env)
		return nil
	}
	g.stackProblems(context.Background(), "todo", "head")
	if strings.Join(asked, " ") != "main" {
		t.Errorf("placed %v, want main only: dev has no branch, preview is a pattern", asked)
	}
	env.Write("todo", "app", "dev", "Dev", map[string]string{"dev.md": "dev\n"})
	asked = nil
	g.stackProblems(context.Background(), "todo", "head")
	if strings.Join(asked, " ") != "dev main" {
		t.Errorf("placed %v, want dev and main", asked)
	}
}
