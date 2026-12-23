package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
)

func TestNewerImage(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{"grafana/grafana:13.4.0", "grafana/grafana:13.4.2", ""},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.10.0", ""},
		{"prom/prometheus:v3.17.0", "prom/prometheus:v3.18.1", ""},
		{"searxng/searxng:2026.12.16-8394d4f5b", "searxng/searxng:2027.1.3-a7163d091", ""},
		{"localhost:5000/x:1.2", "localhost:5000/x:1.3", ""},
		{"grafana/grafana:13.4.0", "grafana/grafana:14.0.0", "major"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.3.9", "goes back"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.4.0", "no newer"},
		{"grafana/grafana:13.4.0", "evil/grafana:13.4.1", "another image"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.5.0-beta1", "variant"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.5.0-ubuntu", "variant"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.5", "exactly"},
		{"grafana/grafana:13.4.0", "grafana/grafana:latest", "number"},
		{"grafana/grafana:13.4.0", "grafana/grafana:13.4.1@sha256:00", "another image"},
		{"grafana/grafana:13.4.0", "grafana/grafana", "number"},
	} {
		err := newerImage(c.from, c.to)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s to %s: %v, want %q", c.from, c.to, err, c.want)
		}
	}
}

func TestImageUpdates(t *testing.T) {
	const before = "spec:\n  - name: grafana\n    image: grafana/grafana:13.4.0 # pinned\n    env: [A]\n"
	for after, want := range map[string]string{
		strings.Replace(before, "13.4.0", "13.4.1", 1): "",
		before:                                   "moves no image",
		strings.Replace(before, "[A]", "[B]", 1): "line 4",
		strings.Replace(before, "# pinned", "", 1):                            "line 3",
		before + "extra: x\n":                                                 "adds or removes",
		strings.NewReplacer("13.4.0", "13.4.1", "[A]", "[B]").Replace(before): "line 4",
	} {
		if err := imageUpdates(before, after); (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, want %q", after, err, want)
		}
	}
}

// Grafana's updates merge by themselves: the coder merges a newer version
// with nobody watching and no pipeline, and nothing else.
func TestASystemStackMergesOnlyVersions(t *testing.T) {
	env, g := setupGit(t)
	tools := &Tools{Git: g}
	ctx := context.Background()
	const manifest = "kind: Deployment\nspec:\n  image: grafana/grafana:13.4.0\n  replicas: 1\n"
	env.Repo("garrison", "loki", map[string]string{"kubernetes.yaml": manifest})
	if _, err := env.Git.PutAccount(ctx, "agent-garrison-coder", gitserver.AccountIn{Kind: gitserver.KindAgent}); err != nil {
		t.Fatal(err)
	}
	access := map[string]gitserver.Level{"agent-garrison-coder": gitserver.Write}
	if _, err := env.Git.PutRepo(ctx, "garrison", "loki", gitserver.RepoIn{Access: &access}); err != nil {
		t.Fatal(err)
	}
	coder := &agents.Agent{Unit: "garrison", Name: "coder", Tools: []string{"merge_change"}, Grants: []agents.Grant{
		{Repo: "loki", Branch: "main", Level: agents.LevelAutonomous, For: agents.ForAdmins, Unattended: true, Images: true}}}
	routine := Person{Name: "alice", StartedBy: "routine garrison/coder/upkeep-loki-updates", Owner: "alice", Unattended: true, Merge: agents.MergeAuto}
	merge := func(head string, files map[string]string) error {
		t.Helper()
		ch := env.Change("agent-garrison-coder", "garrison", "loki", "agent/coder/"+head, "Update", "", files)
		_, err := tools.mergeChange(ctx, routine, coder, "garrison", "loki", int(ch.Number))
		if merged := env.Get("garrison", "loki", ch.Number).State == gitserver.Merged; merged != (err == nil) {
			t.Errorf("%s: merged %v, %v", head, merged, err)
		}
		return err
	}
	for head, files := range map[string]map[string]string{
		"major":  {"kubernetes.yaml": strings.Replace(manifest, "13.4.0", "14.0.0", 1)},
		"more":   {"kubernetes.yaml": strings.NewReplacer("13.4.0", "13.4.1", "replicas: 1", "replicas: 9").Replace(manifest)},
		"upkeep": {"kubernetes.yaml": strings.Replace(manifest, "13.4.0", "13.4.1", 1), ".garrison/upkeep.yaml": "updates: {merge: auto}\n"},
	} {
		var r refused
		if err := merge(head, files); !errors.As(err, &r) || !strings.Contains(err.Error(), "root admin") {
			t.Errorf("%s: %v", head, err)
		}
	}
	// As the coder does it: proposed and merged in one run, no pipeline.
	coder.Tools = append(coder.Tools, "propose_patch")
	coder.Grants = append(coder.Grants, agents.Grant{Repo: "loki", Level: agents.LevelPropose, For: agents.ForMembers, Unattended: true})
	patch := "diff --git a/kubernetes.yaml b/kubernetes.yaml\n--- a/kubernetes.yaml\n+++ b/kubernetes.yaml\n@@ -1,4 +1,4 @@\n kind: Deployment\n spec:\n-  image: grafana/grafana:13.4.0\n+  image: grafana/grafana:13.5.0\n   replicas: 1\n"
	raw, _ := json.Marshal(map[string]any{"unit": "garrison", "repo": "loki", "patch": patch, "title": "Update grafana/grafana to 13.5.0"})
	if _, err := tools.Call(ctx, routine, coder, "propose_patch", raw); err != nil {
		t.Fatal(err)
	}
	n := newestOf(env, "garrison", "loki").Number
	if _, err := tools.mergeChange(ctx, routine, coder, "garrison", "loki", int(n)); err != nil {
		t.Errorf("a newer version: %v", err)
	}
	if got := env.Read("garrison", "loki", "kubernetes.yaml", "main"); !strings.Contains(got, "13.5.0") {
		t.Errorf("main: %s", got)
	}
}

// Garrison's upkeep is for its first root admin, as it has no members.yaml.
func TestGarrisonsOwner(t *testing.T) {
	env, g := setupGit(t)
	env.Person("zoe", true)
	if who, err := (configFiles{g: g, ns: PlatformUnit, ref: "main"}).Owner(context.Background()); err != nil || who != "alice" {
		t.Errorf("%q, %v", who, err)
	}
	if who, _ := (configFiles{g: g, ns: "homepage", ref: "main"}).Owner(context.Background()); who != "" {
		t.Errorf("homepage: %q", who)
	}
}
