package agentapi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/sandbox"
)

// A change is followed until it runs: its failed build, a failed deploy and
// an app that crashes each wake the agent once, what is not its own does
// not, and what the agent was told already does not either.
func TestAChangeIsFollowedUntilItRuns(t *testing.T) {
	a, b, w := followEvery, followOnce, wakeEvery
	followEvery, followOnce, wakeEvery = 20*time.Millisecond, 500*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { followEvery, followOnce, wakeEvery = a, b, w })
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	env, g := unitGit(t, "todo", []string{"alice"}, nil, "app")
	s.Git = g
	chats, feed := &events.MemoryChats{}, &events.Memory{}
	s.Chats, s.Feed, s.Poster = chats, feed, &AppPoster{Chats: chats, Domain: "example.com"}
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	c := sandbox.Caller{Agent: "homepage/tester", Person: "alice", Note: "tok-alice", Chat: AppChannel(id), Run: sandbox.Run{StartedBy: "person"}}
	woken := func(n int, what string) {
		t.Helper()
		var ms []events.ChatMessage
		for end := time.Now().Add(5 * time.Second); len(ms) < n && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			ms, _ = chats.ChatMessages(ctx, id)
		}
		time.Sleep(200 * time.Millisecond)
		ms, _ = chats.ChatMessages(ctx, id)
		if len(ms) != n || !strings.Contains(ms[n-1].Text, what) {
			t.Fatalf("%d messages, want %d, the last with %q: %+v", len(ms), n, what, ms)
		}
	}
	ch := env.Change("alice", "todo", "app", "change/alice-1", "Green", "", map[string]string{"a.txt": "1\n"})
	key := fmt.Sprintf("todo/app#%d", ch.Number)
	s.followed(c, fmt.Sprintf("Change %s now holds the patch, on branch change/alice-1.", key))
	fail := func(kind, commit, title, detail string) {
		feed.Record(ctx, events.Event{Kind: kind, Status: events.StatusFailed, Unit: "todo", Repo: "app", Commit: commit, Title: title, Detail: detail})
	}
	time.Sleep(60 * time.Millisecond)
	fail(events.KindPipeline, "0123456789abcdef0123456789abcdef01234567", "build on other: failure", "")
	fail(events.KindPipeline, ch.HeadSHA, "build on change/alice-1: failure", "")
	fail(events.KindPipeline, ch.HeadSHA, "build on change/alice-1: failure", "")
	woken(1, key+" (Green), which homepage/tester proposed for alice. Its build failed: build on change/alice-1: failure")

	merged, err := env.Git.Merge(ctx, "todo", "app", ch.Number, gitserver.MergeIn{})
	if err != nil {
		t.Fatal(err)
	}
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: merged.Merged.Commit, Title: "deployed todo/web@main at abc as web.todo"})
	time.Sleep(80 * time.Millisecond)
	alert := func(app string) {
		feed.Record(ctx, events.Event{Kind: events.KindAlert, Status: events.StatusFailed, Unit: "todo", Title: "ServiceFailing: " + app + " keeps failing",
			Detail: "- app: " + app + "\n- environment: main\n- service: web\n\nIt starts and fails again."})
	}
	alert("other")
	alert("web")
	woken(2, "the app does not run as it should since: ServiceFailing: web keeps failing")
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, on := s.following.Load(key); !on {
			break
		}
	}
	if _, on := s.following.Load(key); on {
		t.Error("still followed though it runs")
	}

	// The agent that read of it in its own turn is not woken with it.
	ch = env.Change("alice", "todo", "app", "change/alice-2", "Blue", "", map[string]string{"b.txt": "1\n"})
	s.knows(fmt.Sprintf("error: not allowed: its build is failure on %.12s: read why", ch.HeadSHA), true)
	s.followed(c, fmt.Sprintf("Change todo/app#%d now holds the patch, on branch change/alice-2.", ch.Number))
	time.Sleep(60 * time.Millisecond)
	fail(events.KindPipeline, ch.HeadSHA, "build on change/alice-2: failure", "")
	time.Sleep(300 * time.Millisecond)
	woken(2, "ServiceFailing")
}

// A stack file's change is followed too: the app it deploys names its
// code's commit, so it is known by its name; an older failure is not its.
func TestAStackFilesChangeIsFollowed(t *testing.T) {
	a, w := followEvery, wakeEvery
	followEvery, wakeEvery = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { followEvery, wakeEvery = a, w })
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	env, g := unitGit(t, "todo", []string{"alice"}, nil, "config")
	s.Git = g
	chats, feed := &events.MemoryChats{}, &events.Memory{}
	s.Chats, s.Feed, s.Poster = chats, feed, &AppPoster{Chats: chats, Domain: "example.com"}
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	c := sandbox.Caller{Agent: "homepage/tester", Person: "alice", Note: "tok-alice", Chat: AppChannel(id), Run: sandbox.Run{StartedBy: "person"}}
	fail := func(app string, at time.Time) {
		feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Repo: "code", Commit: "0123456789abcdef", At: at,
			Title: "deployed todo/" + app + "@main at 0123456, but it does not run", Detail: "db does not stay up"})
	}
	fail("web", time.Now().Add(-time.Hour))
	ch := env.Change("alice", "todo", "config", "change/alice-1", "Web", "", map[string]string{"stacks/web.yaml": "entrypoint: web\nservices:\n  web: { image: \"nginx:1.29\", port: 80 }\nenvironments:\n  main: {}\n"})
	s.followed(c, fmt.Sprintf("Change todo/config#%d now holds the patch, on branch change/alice-1.", ch.Number))
	if _, err := env.Git.Merge(ctx, "todo", "config", ch.Number, gitserver.MergeIn{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	fail("other", time.Now())
	fail("web", time.Now())
	fail("web", time.Now())
	var ms []events.ChatMessage
	for end := time.Now().Add(5 * time.Second); len(ms) < 1 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		ms, _ = chats.ChatMessages(ctx, id)
	}
	time.Sleep(200 * time.Millisecond)
	if ms, _ = chats.ChatMessages(ctx, id); len(ms) != 1 || !strings.Contains(ms[0].Text, "It is merged, but deploying it failed: deployed todo/web@main") {
		t.Fatalf("woken: %+v", ms)
	}
}
