package gitops

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/machineos"
	"garrison/control-plane/internal/stack"
)

type talosRig struct {
	c       *Config
	seen    *feed
	calls   []string
	applied string // all that was applied
	runs    string // the version the node says it runs
	commit  string // the last commit of machines/system.yaml
	job     string // what kubectl says of the job
	dir     string // garrison/config's checkout
}

func newTalosRig(t *testing.T, file string) *talosRig {
	r := &talosRig{seen: &feed{}, runs: "v1.15.0", commit: "c1", dir: t.TempDir()}
	r.c = &Config{Org: "garrison", Host: apply.HostTalos, WorkDir: t.TempDir(), Events: r.seen}
	r.c.Run = func(_ context.Context, _ []string, in []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		r.calls = append(r.calls, call)
		switch {
		case name == "git":
			return []byte(r.commit + "\n"), nil
		case strings.Contains(call, "get nodes"):
			return []byte(fmt.Sprintf(`{"items":[{"metadata":{"name":"catterick"},"status":{"addresses":[{"type":"Hostname","address":"catterick"},{"type":"InternalIP","address":"192.0.2.7"}],"nodeInfo":{"osImage":"Talos (%s)","kernelVersion":"7.3"}}}]}`, r.runs)), nil
		case strings.Contains(call, "get deployment deployer"):
			return []byte("git.example/garrison/control-plane:abc"), nil
		case strings.Contains(call, "get secret"):
			return []byte(`{"kind":"Secret"}`), nil
		case strings.Contains(call, "get job"):
			return []byte(r.job), nil
		case strings.Contains(call, "apply"):
			r.applied += string(in)
		}
		return nil, nil
	}
	r.want(t, file)
	return r
}

func (r *talosRig) want(t *testing.T, file string) {
	t.Helper()
	for _, dir := range []string{r.dir, filepath.Join(r.c.WorkDir, "repos", "config")} {
		p := filepath.Join(dir, stack.MachineSystemFile)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *talosRig) sync(n int) {
	for range n {
		r.c.updateMachine(context.Background(), r.dir, time.Now())
	}
}

func (r *talosRig) update(t *testing.T) machineos.Update {
	t.Helper()
	u, err := machineos.Read(r.c.machineFile(updateFile))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestMachineUpdate(t *testing.T) {
	r := newTalosRig(t, "talos: v1.15.1\n")
	r.sync(1)
	u := r.update(t)
	if u.Phase != machineos.Asked || u.From != "v1.15.0" || u.To != "v1.15.1" || u.Commit != "c1" {
		t.Fatalf("asked: %+v", u)
	}
	for _, want := range []string{`"os:admin"`, "talosctl:v1.15.1", "-address=192.0.2.7", "-image=git.example/garrison/control-plane:abc", `"privileged":true`} {
		if !strings.Contains(r.applied, want) {
			t.Errorf("the job lacks %s", want)
		}
	}
	if n := len(r.seen.events); n != 1 || r.seen.events[0].Status != events.StatusRunning {
		t.Fatalf("the feed: %+v", r.seen.events)
	}
	// While its job is there, it is left alone.
	r.job, r.applied = "update/", ""
	r.sync(3)
	if r.applied != "" || len(r.seen.events) != 1 {
		t.Errorf("done again: %s, %+v", r.applied, r.seen.events)
	}
	// It is told once how it ended, and its rights go.
	u.Phase, u.Why, u.Ended = machineos.Failed, "v1.15.1 did not start", time.Now()
	if err := machineos.Write(r.c.machineFile(updateFile), u); err != nil {
		t.Fatal(err)
	}
	r.sync(3)
	last := r.seen.events[len(r.seen.events)-1]
	if len(r.seen.events) != 2 || last.Status != events.StatusFailed || !strings.Contains(last.Detail, "did not start") {
		t.Errorf("the feed: %+v", r.seen.events)
	}
	if !strings.Contains(strings.Join(r.calls, "\n"), "delete namespace garrison-machine") || r.applied != "" {
		t.Errorf("after it: %s", r.applied)
	}
	// Asked for again, it is tried again.
	r.commit, r.job = "c2", ""
	r.sync(1)
	if u := r.update(t); u.Commit != "c2" || u.Phase != machineos.Asked {
		t.Errorf("asked again: %+v", u)
	}
}

func TestMachineUpdateNotNow(t *testing.T) {
	for name, c := range map[string]struct{ file, says string }{
		"later":           {"talos: v1.15.1\nat: " + time.Now().Add(time.Hour).Format(time.RFC3339) + "\n", ""},
		"runs already":    {"talos: v1.15.0\n", ""},
		"two versions on": {"talos: v1.17.0\n", "one minor version at a time"},
		"an older one":    {"talos: v1.14.2\n", "older"},
		"not to be read":  {"talos: latest\n", "not a released version"},
	} {
		r := newTalosRig(t, c.file)
		r.sync(3)
		if u := r.update(t); u.Phase != "" || r.applied != "" {
			t.Errorf("%s: begun: %+v", name, u)
		}
		if c.says == "" && len(r.seen.events) != 0 || c.says != "" && (len(r.seen.events) != 1 || !strings.Contains(r.seen.events[0].Detail, c.says)) {
			t.Errorf("%s: the feed: %+v", name, r.seen.events)
		}
	}
	// On Ubuntu nothing is asked, whatever the file says.
	r := newTalosRig(t, "talos: v1.15.1\n")
	r.c.Host = ""
	r.sync(1)
	if len(r.calls) != 0 {
		t.Errorf("on Ubuntu: %v", r.calls)
	}
}

// A job that is gone while the update goes on is made again.
func TestMachineUpdateJobGone(t *testing.T) {
	r := newTalosRig(t, "talos: v1.15.1\n")
	r.sync(1)
	u := r.update(t)
	u.Phase, u.Old = machineos.Trying, "Talos-v1.15.0.efi"
	machineos.Write(r.c.machineFile(updateFile), u)
	r.applied = ""
	r.sync(1)
	if got := r.update(t); !strings.Contains(r.applied, "machine-update") || got.Phase != machineos.Trying || got.Old == "" {
		t.Errorf("%+v, applied %q", got, r.applied)
	}
	r.job = "update/Job has reached the specified backoff limit"
	r.sync(2)
	if got := r.update(t); got.Phase != machineos.Failed || !strings.Contains(got.Why, "backoff limit") {
		t.Errorf("its job gave up: %+v", got)
	}
}

type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

func TestMachineOffers(t *testing.T) {
	r := newTalosRig(t, "talos: v1.15.2\nat: "+time.Now().Add(time.Hour).Format(time.RFC3339)+"\n")
	asked := 0
	r.c.Outside = &http.Client{Transport: answer(func(q *http.Request) (*http.Response, error) {
		asked++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[
		 {"tag_name":"v1.16.0-beta.0","prerelease":true,"published_at":"2026-12-20T10:00:00Z"},
		 {"tag_name":"v1.15.2","html_url":"https://example.org/notes","published_at":"2026-12-19T10:00:00Z"},
		 {"tag_name":"v1.15.1","published_at":"2026-12-10T10:00:00Z"}]`))}, nil
	})}
	now := time.Now()
	r.c.offersDue(t.Context(), now)
	r.c.offersDue(t.Context(), now.Add(time.Hour))
	if asked != 1 || len(r.seen.events) != 1 || !strings.Contains(r.seen.events[0].Title, "Talos v1.15.2 is out") {
		t.Fatalf("looked %d times, the feed: %+v", asked, r.seen.events)
	}
	rep, err := r.c.machineReport(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Name != "catterick" || rep.Talos != "v1.15.0" || len(rep.Offers) != 1 || rep.Offers[0].Published != "2026-12-19" || rep.Asked != "v1.15.2" || rep.Update != nil {
		t.Errorf("%+v", rep)
	}
}
