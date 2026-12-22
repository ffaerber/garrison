package agentapi

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// checks answers merge_change as the gateway does: refused while the
// change's checks run (n more times), then as end says.
type checks struct {
	n    atomic.Int32
	asks atomic.Int32
	sha  atomic.Value
	end  func() (string, bool)
}

func (k *checks) try(context.Context) (string, bool) {
	k.asks.Add(1)
	if k.n.Add(-1) >= 0 {
		return "error: not allowed: " + gateway.ChecksRun + ": its build is pending on " + k.sha.Load().(string), true
	}
	return k.end()
}

func waitsFor(n int32, end string, failed bool) *checks {
	k := &checks{end: func() (string, bool) { return end, failed }}
	k.n.Store(n)
	k.sha.Store("aaaaaaaaaaaa")
	return k
}

func shortMerges(t *testing.T, inCall, all time.Duration) {
	a, b, c, d := mergeInCall, mergeFor, mergeEvery, wakeEvery
	mergeInCall, mergeFor, mergeEvery, wakeEvery = inCall, all, 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { mergeInCall, mergeFor, mergeEvery, wakeEvery = a, b, c, d })
}

var mergeArgs = json.RawMessage(`{"unit":"todo","repo":"app","number":4}`)

// The call itself waits for a build of a minute, and the agent goes on.
func TestAMergeWaitsForItsChecks(t *testing.T) {
	shortMerges(t, time.Second, 2*time.Second)
	s := &Server{}
	k := waitsFor(3, "Merged todo/app#4", false)
	if out, bad := s.mergeWhenGreen(context.Background(), sandbox.Caller{}, mergeArgs, k.try); bad || out != "Merged todo/app#4" || k.asks.Load() != 4 {
		t.Errorf("%q %v after %d", out, bad, k.asks.Load())
	}
	// A failed build, or any other refusal, is said at once.
	k = waitsFor(0, "error: not allowed: its build is failure on aaaaaaaaaaaa", true)
	if out, bad := s.mergeWhenGreen(context.Background(), sandbox.Caller{}, mergeArgs, k.try); !bad || k.asks.Load() != 1 || !strings.Contains(out, "failure") {
		t.Errorf("a failed build: %q %v after %d", out, bad, k.asks.Load())
	}
	// A commit pushed meanwhile is not what the agent asked to merge.
	k = waitsFor(1000, "", false)
	go func() { time.Sleep(50 * time.Millisecond); k.sha.Store("bbbbbbbbbbbb") }()
	if out, bad := s.mergeWhenGreen(context.Background(), sandbox.Caller{}, mergeArgs, k.try); !bad || !strings.Contains(out, "changed while its checks ran") {
		t.Errorf("a new commit: %q %v", out, bad)
	}
	// A turn that is stopped merges nothing later.
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	k = waitsFor(20, "Merged", false)
	s.mergeWhenGreen(ctx, sandbox.Caller{}, mergeArgs, k.try)
	time.Sleep(20 * time.Millisecond)
	n := k.asks.Load()
	time.Sleep(100 * time.Millisecond)
	if k.asks.Load() != n {
		t.Error("went on after its turn was stopped")
	}
}

// Checks that take longer than the call: the turn may end, and the chat's
// agent is woken with how the merge ended.
func TestAMergeEndsAfterTheTurn(t *testing.T) {
	shortMerges(t, 20*time.Millisecond, 5*time.Second)
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	chats, waits := &events.MemoryChats{}, &events.MemoryMergeWaits{}
	s.Chats, s.MergeWaits, s.Poster = chats, waits, &AppPoster{Chats: chats, Domain: "example.com"}
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	c := sandbox.Caller{Agent: "homepage/tester", Person: "alice", Token: "tok-alice", Chat: AppChannel(id), Run: sandbox.Run{StartedBy: "person"}}
	k := waitsFor(40, "error: not allowed: its build is failure on aaaaaaaaaaaa", true)
	out, bad := s.mergeWhenGreen(ctx, c, mergeArgs, k.try)
	if bad || !strings.Contains(out, "end your turn") {
		t.Fatalf("%q %v", out, bad)
	}
	if l, _ := waits.MergeWaits(ctx); len(l) != 1 || l[0].Change != "todo/app#4" {
		t.Errorf("kept: %+v", l)
	}
	if out, bad := s.mergeWhenGreen(ctx, c, mergeArgs, k.try); bad || !strings.Contains(out, "already") {
		t.Errorf("asked again: %q %v", out, bad)
	}
	var ms []events.ChatMessage
	for end := time.Now().Add(5 * time.Second); len(ms) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		ms, _ = chats.ChatMessages(ctx, id)
	}
	if len(ms) != 1 || ms[0].Role != events.ChatAgent || !strings.Contains(ms[0].Text, "todo/app#4, which homepage/tester was to merge once its checks passed, was not merged") || !strings.Contains(ms[0].Text, "failure") {
		t.Errorf("woken: %+v", ms)
	}
	if l, _ := waits.MergeWaits(ctx); len(l) != 0 {
		t.Errorf("still kept: %+v", l)
	}
	// Cut off by a restart: the person is told, once.
	waits.AddMergeWait(ctx, events.MergeWait{Key: "k", At: time.Now().Add(-time.Minute), Agent: "homepage/tester", Person: "alice", Chat: AppChannel(id), Change: "todo/app#5"})
	s.ReportMergeWaits(ctx)
	s.ReportMergeWaits(ctx)
	ms, _ = chats.ChatMessages(ctx, id)
	if len(ms) != 2 || !strings.Contains(ms[1].Text, "Garrison restarted while I waited to merge todo/app#5") {
		t.Errorf("after a restart: %+v", ms)
	}
}
