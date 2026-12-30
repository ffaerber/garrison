package agentapi

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/runner"
)

type imageStore struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *imageStore) AgentImage(_ context.Context, agent string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[agent], nil
}

func (s *imageStore) SetAgentImage(_ context.Context, agent, image string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[agent] = image
	return nil
}

type imageEngine struct {
	mu   sync.Mutex
	jobs []runner.Job
	fail bool
	hold chan struct{} // if set, a build waits for it
}

func (e *imageEngine) Start(_ context.Context, j runner.Job) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.jobs = append(e.jobs, j)
	return nil
}

func (e *imageEngine) Step(_ context.Context, _ string, _ int, out io.Writer) error {
	if e.hold != nil {
		<-e.hold
	}
	if e.fail {
		io.WriteString(out, "ERROR: unable to select packages: nonsense (no such package)")
		return errors.New("exit status 1")
	}
	return nil
}

func (e *imageEngine) Remove(context.Context, string) error { return nil }

func (e *imageEngine) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.jobs)
}

type imageTokens struct{ made, deleted int }

func (t *imageTokens) MakeToken(_ context.Context, account, _ string) (*gitserver.TokenOut, error) {
	if account != "garrison-builder" {
		return nil, errors.New("not the platform's build account")
	}
	t.made++
	return &gitserver.TokenOut{Token: gitserver.Token{ID: 7}, Secret: "s"}, nil
}

func (t *imageTokens) DeleteToken(context.Context, string, int64) error { t.deleted++; return nil }

type told struct {
	mu sync.Mutex
	l  []events.Event
}

func (r *told) Record(_ context.Context, e events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.l = append(r.l, e)
}

func TestAnAgentsImage(t *testing.T) {
	ctx := context.Background()
	const base = "git.garrison.example.com/garrison/sandbox:0123"
	store, engine, tokens, feed := &imageStore{m: map[string]string{}}, &imageEngine{}, &imageTokens{}, &told{}
	m := &Images{Base: base, Engine: engine, Store: store, Tokens: tokens, Events: feed, Registry: "git.garrison.example.com"}
	plain := agents.Agent{Unit: "todo", Name: "sentry"}
	scout := agents.Agent{Unit: "todo", Name: "scout", Packages: []string{"chromium"}}

	if got := m.For(ctx, plain); got != base || engine.count() != 0 {
		t.Fatalf("an agent without packages: %s, %d builds", got, engine.count())
	}
	// Its first image is waited for.
	own := m.For(ctx, scout)
	if !strings.HasPrefix(own, base+"-") || engine.count() != 1 {
		t.Fatalf("%s after %d builds", own, engine.count())
	}
	env := engine.jobs[0].Steps[0].Env
	if env["PACKAGES"] != "chromium" || env["BASE"] != base || env["IMAGE"] != own {
		t.Errorf("env %v", env)
	}
	if tokens.made != 1 || tokens.deleted != 1 {
		t.Errorf("tokens: %+v", tokens)
	}
	if m.For(ctx, scout) != own || engine.count() != 1 {
		t.Error("built again")
	}
	// The order of the packages makes no other image.
	if m.Name([]string{"b", "a", "b"}) != m.Name([]string{"a", "b"}) {
		t.Error("the packages' order counts")
	}
	// Other packages: the old image until the new one is there.
	engine.hold = make(chan struct{})
	scout.Packages = []string{"chromium", "jq"}
	if got := m.For(ctx, scout); got != own {
		t.Errorf("while its new image is built it runs %s", got)
	}
	close(engine.hold)
	deadline := time.Now().Add(5 * time.Second)
	for m.For(ctx, scout) == own && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	own2 := m.For(ctx, scout)
	if own2 == own || engine.count() != 2 {
		t.Fatalf("still %s after %d builds", own2, engine.count())
	}
	// One that cannot be built: it keeps the old, people are told once, and
	// it is not tried again at each turn.
	engine.fail = true
	scout.Packages = []string{"nonsense"}
	<-m.start(scout, m.Name(scout.Packages)).done
	for range 3 {
		if got := m.For(ctx, scout); got != own2 {
			t.Errorf("after a failed build it runs %s", got)
		}
	}
	if engine.count() != 3 || len(feed.l) != 3 || feed.l[0].Status != events.StatusOK || feed.l[2].Status != events.StatusFailed || !strings.Contains(feed.l[2].Detail, "no such package") {
		t.Errorf("%d builds, told %+v", engine.count(), feed.l)
	}
	// An agent without one before gets the plain sandbox image.
	if got := m.For(ctx, agents.Agent{Name: "new", Packages: []string{"nonsense"}}); got != base {
		t.Errorf("without an image it runs %s", got)
	}
	// Tried again later it works, and people are told that too.
	engine.fail, m.Retry = false, time.Nanosecond
	<-m.start(scout, m.Name(scout.Packages)).done
	if last := feed.l[len(feed.l)-1]; last.Status != events.StatusOK || last.Agent != "scout" || last.Key != feed.l[2].Key {
		t.Errorf("after the build that worked, told %+v", last)
	}
	own2 = m.Name(scout.Packages)
	// An eval of a proposed agent builds nothing.
	n := engine.count()
	if got := m.Now(ctx, agents.Agent{Name: "scout", Packages: []string{"proposed"}}); got != own2 || engine.count() != n {
		t.Errorf("an eval runs %s, %d new builds", got, engine.count()-n)
	}
}
