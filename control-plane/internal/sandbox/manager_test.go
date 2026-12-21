package sandbox_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/sandbox/sandboxtest"
)

func manager(t *testing.T) (*sandbox.Manager, *sandboxtest.Docker) {
	d := sandboxtest.New(t)
	return &sandbox.Manager{Engine: &sandbox.Docker{Addr: d.Addr()}, Image: "reg/garrison/sandbox:2", Network: "sandboxes", API: "http://agents", Memory: 1 << 30, CPUs: 1, Pids: 100}, d
}

func ask(t *testing.T, m *sandbox.Manager, want sandbox.Want, msg string) string {
	t.Helper()
	var answer string
	err := m.Turn(context.Background(), want, sandbox.Run{Token: "kc-token"}, func(s *sandbox.Session) error {
		return s.Pi().Prompt(context.Background(), msg, nil, func(ev sandbox.Event) {
			if ev.Type == "message_end" && ev.Message.StopReason == "stop" {
				answer = ev.Message.Text()
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func TestASandboxIsReused(t *testing.T) {
	m, d := manager(t)
	w := sandbox.Want{Key: "chat\x00a/b", Agent: "a/b", Person: "alice", Definition: "1"}
	if got := ask(t, m, w, "one"); got != "echo: one" {
		t.Fatal(got)
	}
	ask(t, m, w, "two")
	if d.Created != 1 || !d.Volumes[sandbox.Name(w.Key)] {
		t.Errorf("created %d, volumes %v", d.Created, d.Volumes)
	}
}

// An idle sandbox is stopped and its session forgotten; the chat's next
// message starts a new one on the same volume.
func TestIdleSessionsAreForgotten(t *testing.T) {
	m, d := manager(t)
	for _, chat := range []string{"one", "two", "three"} {
		ask(t, m, sandbox.Want{Key: chat + "\x00a/b", Agent: "a/b", Person: chat, Definition: "1"}, "hello")
	}
	if m.Sessions() != 3 || d.Running() != 3 {
		t.Fatalf("%d sessions, %d running", m.Sessions(), d.Running())
	}
	m.Sweep(context.Background()) // none is idle yet
	if m.Sessions() != 3 || d.Running() != 3 {
		t.Fatalf("swept too early: %d sessions, %d running", m.Sessions(), d.Running())
	}
	m.Idle = time.Nanosecond
	m.Sweep(context.Background())
	if m.Sessions() != 0 || d.Running() != 0 {
		t.Fatalf("after the sweep: %d sessions, %d running", m.Sessions(), d.Running())
	}
	m.Idle = 0
	w := sandbox.Want{Key: "one\x00a/b", Agent: "a/b", Person: "one", Definition: "1"}
	if got := ask(t, m, w, "again"); got != "echo: again" || m.Sessions() != 1 || len(d.Volumes) != 3 {
		t.Errorf("%q, %d sessions, volumes %v", got, m.Sessions(), d.Volumes)
	}
}

func TestTheImageIsPulledWhenMissing(t *testing.T) {
	m, d := manager(t)
	d.Missing = true
	ask(t, m, sandbox.Want{Key: "k", Person: "alice"}, "hi")
	if len(d.Pulled) != 1 || d.Pulled[0] != "reg/garrison/sandbox:2" {
		t.Errorf("pulled %v", d.Pulled)
	}
}

func TestANewImageRestartsTheSandbox(t *testing.T) {
	m, d := manager(t)
	w := sandbox.Want{Key: "k", Person: "alice"}
	ask(t, m, w, "hi")
	m.Image = "reg/garrison/sandbox:3"
	ask(t, m, w, "hi")
	if d.Created != 2 || d.Running() != 1 {
		t.Errorf("created %d, running %d", d.Created, d.Running())
	}
}

func TestAPersonsOldestIdleSandboxMakesRoom(t *testing.T) {
	m, d := manager(t)
	m.PerPerson = 2
	for _, k := range []string{"a", "b", "c"} {
		ask(t, m, sandbox.Want{Key: k, Person: "alice"}, "hi")
	}
	ask(t, m, sandbox.Want{Key: "d", Person: "bob"}, "hi")
	if d.Running() != 3 || len(m.Running()) != 3 {
		t.Errorf("running %d", d.Running())
	}
	for _, w := range m.Running() {
		if w.Key == "a" {
			t.Error("alice's oldest sandbox still runs")
		}
	}
}

func TestAllBusyIsRefused(t *testing.T) {
	m, _ := manager(t)
	m.PerPerson = 1
	err := m.Turn(context.Background(), sandbox.Want{Key: "a", Person: "alice"}, sandbox.Run{Token: "kc"}, func(*sandbox.Session) error {
		return m.Turn(context.Background(), sandbox.Want{Key: "b", Person: "alice"}, sandbox.Run{Token: "kc"}, func(*sandbox.Session) error { return nil })
	})
	if !errors.Is(err, sandbox.ErrBusy) {
		t.Errorf("err %v", err)
	}
}

// Two chats of one person starting their sandboxes at once: the second
// counts the first, still starting, and does not exceed the limit (review
// finding 12).
func TestAStartingSandboxTakesItsPlace(t *testing.T) {
	m, d := manager(t)
	m.PerPerson = 1
	d.Hold = make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- m.Turn(context.Background(), sandbox.Want{Key: "a", Person: "alice"}, sandbox.Run{Token: "kc"}, func(*sandbox.Session) error { return nil })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for d.Waiting() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	second := make(chan error, 1)
	go func() {
		second <- m.Turn(context.Background(), sandbox.Want{Key: "b", Person: "alice"}, sandbox.Run{Token: "kc"}, func(*sandbox.Session) error { return nil })
	}()
	select {
	case err := <-second:
		if !errors.Is(err, sandbox.ErrBusy) {
			t.Errorf("the second chat: %v, want busy", err)
		}
	case <-time.After(2 * time.Second):
		t.Errorf("the second chat started a sandbox beside the first's (%d waiting to be made)", d.Waiting())
	}
	close(d.Hold)
	if err := <-first; err != nil {
		t.Errorf("the first chat: %v", err)
	}
}

func TestCleanRemovesEarlierContainers(t *testing.T) {
	m, d := manager(t)
	ask(t, m, sandbox.Want{Key: "a", Person: "alice"}, "hi")
	m2 := &sandbox.Manager{Engine: m.Engine, Image: m.Image}
	if err := m2.Clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d.Running() != 0 {
		t.Errorf("running %d", d.Running())
	}
}

// Clean run again by this service, after its first try failed, leaves
// the sandboxes it started meanwhile (review finding 13).
func TestCleanLeavesItsOwnSandboxes(t *testing.T) {
	m, d := manager(t)
	old := &sandbox.Manager{Engine: m.Engine, Image: m.Image, Network: m.Network, API: m.API, Memory: m.Memory, CPUs: m.CPUs, Pids: m.Pids}
	ask(t, old, sandbox.Want{Key: "a", Person: "alice"}, "hi") // a run before
	ask(t, m, sandbox.Want{Key: "b", Person: "bob"}, "hi")     // this run's
	if err := m.Clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d.Running() != 1 {
		t.Fatalf("running %d, want bob's", d.Running())
	}
	if got := ask(t, m, sandbox.Want{Key: "b", Person: "bob"}, "again"); got == "" {
		t.Error("bob's sandbox does not answer")
	}
}

func TestUnderGVisorASandboxIsRootAndReachedByAddress(t *testing.T) {
	m, d := manager(t)
	m.Runtime, m.API, m.Proxy = "runsc", "http://agents:8071", "http://agents:8072"
	ask(t, m, sandbox.Want{Key: "k", Person: "alice"}, "hi")
	for _, c := range d.Containers {
		if c.Runtime != "runsc" || c.User != "0:0" {
			t.Errorf("runtime %q, user %q", c.Runtime, c.User)
		}
		// gVisor has no Docker DNS: the agent service by its address on the
		// network (the fake's is loopback).
		if got := c.Env[0]; got != "GARRISON_API=http://127.0.0.1:8071" {
			t.Errorf("%s", got)
		}
		var proxy, noProxy string
		for _, e := range c.Env {
			if v, ok := strings.CutPrefix(e, "HTTPS_PROXY="); ok {
				proxy = v
			}
			if v, ok := strings.CutPrefix(e, "NO_PROXY="); ok {
				noProxy = v
			}
		}
		if !strings.HasPrefix(proxy, "http://sandbox:") || !strings.HasSuffix(proxy, "@127.0.0.1:8072") || noProxy != "127.0.0.1" {
			t.Errorf("proxy %q, no proxy %q", proxy, noProxy)
		}
	}
}

func TestWithoutARuntimeASandboxHasNoCapabilities(t *testing.T) {
	m, d := manager(t)
	ask(t, m, sandbox.Want{Key: "k", Person: "alice"}, "hi")
	for _, c := range d.Containers {
		if c.Runtime != "" || c.User != "" || c.Env[0] != "GARRISON_API=http://agents" {
			t.Errorf("runtime %q, user %q, %s", c.Runtime, c.User, c.Env[0])
		}
	}
}

func TestOwnAddress(t *testing.T) {
	_, sandboxes, _ := net.ParseCIDR("10.0.7.0/24")
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.ParseIP("10.0.1.5"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("10.0.7.3"), Mask: net.CIDRMask(24, 32)},
	}
	if got := sandbox.OwnAddress(addrs, []*net.IPNet{sandboxes}); got != "10.0.7.3" {
		t.Errorf("%q", got)
	}
	if got := sandbox.OwnAddress(addrs[:2], []*net.IPNet{sandboxes}); got != "" {
		t.Errorf("%q", got)
	}
}

// A unit's media library is bound at /data/media, with the label the
// guard checks it against; a sandbox that gains or loses it restarts.
func TestTheMediaLibraryIsBound(t *testing.T) {
	m, d := manager(t)
	w := sandbox.Want{Key: "k", Agent: "media/operator", Person: "alice", Media: "media"}
	ask(t, m, w, "hi")
	for _, c := range d.Containers {
		if c.Labels[sandbox.UnitLabel] != "media" {
			t.Errorf("labels %v", c.Labels)
		}
		if len(c.Mounts) != 2 || c.Mounts[1] != (sandboxtest.Mount{Type: "bind", Source: "/garrison/ns/media/shares/media", Target: sandbox.MediaTarget}) {
			t.Errorf("mounts %v", c.Mounts)
		}
	}
	w.Media = ""
	ask(t, m, w, "hi")
	if d.Created != 2 || d.Running() != 1 {
		t.Errorf("created %d, running %d", d.Created, d.Running())
	}
}

// An agent that asks for more memory gets it; a change restarts its sandbox
// between turns.
func TestAnAgentsOwnMemory(t *testing.T) {
	m, d := manager(t)
	w := sandbox.Want{Key: "chat\x00a/media", Agent: "a/media", Person: "alice", Definition: "1"}
	ask(t, m, w, "one")
	w.Memory = 4 << 30
	ask(t, m, w, "two")
	var mems []int64
	for _, c := range d.Containers {
		mems = append(mems, c.Memory)
	}
	if d.Created != 2 || !slices.Contains(mems, int64(1<<30)) || !slices.Contains(mems, int64(4<<30)) {
		t.Errorf("created %d, memory %v", d.Created, mems)
	}
}

// The model's context window reaches Pi, with an eighth of it for an answer.
func TestTheContextWindowReachesPi(t *testing.T) {
	m, d := manager(t)
	w := sandbox.Want{Key: "chat\x00a/b", Agent: "a/b", Person: "alice", Definition: "1", Context: 65536}
	ask(t, m, w, "one")
	for _, c := range d.Containers {
		if !slices.Contains(c.Env, "GARRISON_CONTEXT=65536") || !slices.Contains(c.Env, "GARRISON_MAX_TOKENS=8192") {
			t.Errorf("env %v", c.Env)
		}
	}
}

// TestRepeats: the same call failing again and again is counted, any other
// call or a success starts afresh, and StopAfter in a row is stuck.
func TestRepeats(t *testing.T) {
	StopAfter := sandbox.StopAfter
	r := &sandbox.Repeats{}
	if n := r.Failed("create_repo {a}", true); n != 1 {
		t.Errorf("first: %d", n)
	}
	r.Failed("create_repo {a}", true)
	if n := r.Failed("create_repo {b}", true); n != 1 {
		t.Errorf("other arguments: %d", n)
	}
	if n := r.Failed("create_repo {b}", false); n != 0 {
		t.Errorf("a success: %d", n)
	}
	for i := 1; i <= StopAfter; i++ {
		if n := r.Failed("create_repo {a}", true); n != i || r.Stuck() != (i >= StopAfter) {
			t.Errorf("%d: %d stuck %v", i, n, r.Stuck())
		}
	}
	var none *sandbox.Repeats
	if none.Failed("x", true) != 0 || none.Stuck() {
		t.Error("a nil Repeats counts")
	}
}

// TestATurnStillRunningIsEnded: a turn given up whose tool call outlasted
// its abort is still running in Pi. The next message aborts it again and
// waits for it to end, rather than Pi refusing it ("Agent is already
// processing"); one that never ends is a plain error saying so.
func TestATurnStillRunningIsEnded(t *testing.T) {
	sandbox.AbortWait = 20 * time.Millisecond
	sandbox.IdleWait = 2 * time.Second
	sandbox.SetIdlePoll(20 * time.Millisecond)
	m, _ := manager(t)
	w := sandbox.Want{Key: "chat\x00a/b", Agent: "a/b", Person: "alice", Definition: "1"}
	err := m.Turn(context.Background(), w, sandbox.Run{Token: "kc-token"}, func(s *sandbox.Session) error {
		prompt := func(msg string, d time.Duration) error {
			ctx, cancel := context.WithTimeout(context.Background(), d)
			defer cancel()
			return s.Pi().Prompt(ctx, msg, nil, func(sandbox.Event) {})
		}
		prompt("slow", 50*time.Millisecond) // given up, as a turn out of time is
		if err := prompt("after a slow one", 10*time.Second); err != nil {
			t.Errorf("after a turn that ends late: %v", err)
		}
		sandbox.IdleWait = 100 * time.Millisecond
		prompt("stubborn", 50*time.Millisecond)
		if err := prompt("after one that never ends", 10*time.Second); !errors.Is(err, sandbox.ErrStillRunning) {
			t.Errorf("after a turn that never ends: %v, want ErrStillRunning", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
