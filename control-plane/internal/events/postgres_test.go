package events

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPostgres runs the store against a real database, if
// GARRISON_TEST_POSTGRES names one (a postgres:// URL of an empty database).
func TestPostgres(t *testing.T) {
	url := os.Getenv("GARRISON_TEST_POSTGRES")
	if url == "" {
		t.Skip("GARRISON_TEST_POSTGRES is not set")
	}
	pg, err := Open(ctx, url, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool.Exec(ctx, "TRUNCATE events RESTART IDENTITY"); err != nil {
		t.Fatal(err)
	}
	app := func(e Event) Event { e.Unit, e.Repo = "todo", "app"; return e }
	pg.Record(ctx, Event{Kind: KindRoutine, Unit: "todo", Audience: AudienceMembers, Actor: "bob", StartedBy: "routine todo/dev/n", Status: StatusRunning, Title: "runs", Key: "r"})
	pg.Record(ctx, app(Event{Kind: "propose_patch", StartedBy: "routine todo/dev/n", PR: 7, Title: "proposes"}))
	pg.Record(ctx, app(Event{Kind: KindPRMerged, PR: 7, Commit: "m", Title: "merged"}))
	pg.Record(ctx, app(Event{Kind: KindDeploy, Commit: "m", Title: "deployed", Status: StatusOK}))
	pg.Record(ctx, Event{Kind: KindPush, Unit: "todo", Repo: "secret", Title: "private", Key: "p"})
	pg.Record(ctx, Event{Kind: KindPush, Unit: "todo", Repo: "secret", Title: "private, again", Key: "p"})
	pg.Record(ctx, Event{Kind: KindRoutine, Status: StatusOK, Detail: "done", Key: "r"})

	pg.Record(ctx, Event{Kind: KindRoutine, Status: StatusOK, Detail: "done", Key: "r"}) // again: the same event

	// An event never changes: the push again is left out; the run's end is
	// an event of its own, with what its start said.
	all := Visibility{All: true}
	es, err := pg.List(ctx, Query{Visibility: all})
	if err != nil || len(es) != 6 {
		t.Fatalf("all: %v %+v", err, es)
	}
	if e := es[0]; e.Kind != KindRoutine || e.Status != StatusOK || e.Detail != "done" || e.Title != "runs" || e.Actor != "bob" ||
		e.Unit != "todo" || e.Audience != AudienceMembers || e.StartedBy != "routine todo/dev/n" || e.Key != "r~1" {
		t.Errorf("the run's end, newest: %+v", e)
	}
	if e := es[1]; e.Title != "private" {
		t.Errorf("the push, as first kept: %+v", e)
	}
	r, ok, _ := pg.Get(ctx, 1, all)
	if !ok || r.Status != StatusRunning || r.Detail != "" || r.Title != "runs" {
		t.Errorf("the run's start, unchanged: %+v", r)
	}
	outsider := Visibility{Person: "dave", Repos: map[string]bool{"todo/app": true, "todo/config": true}}
	es, _ = pg.List(ctx, Query{Visibility: outsider})
	if len(es) != 3 {
		t.Errorf("an outsider sees %+v", es)
	}
	es, _ = pg.List(ctx, Query{Visibility: Visibility{Person: "bob"}})
	if len(es) != 2 || es[0].Kind != KindRoutine || es[1].Kind != KindRoutine {
		t.Errorf("bob, outside, sees what he did: %+v", es)
	}
	// Its thread: its start, its call, the merge, and its end.
	thread, err := pg.Related(ctx, r, all)
	if err != nil || len(thread) != 4 || thread[3].Key != "r~1" {
		t.Errorf("the routine's thread: %v %+v", err, thread)
	}
	es, _ = pg.List(ctx, Query{Visibility: all, Kinds: []string{KindDeploy}, Text: "DEPLOY"})
	if len(es) != 1 {
		t.Errorf("filtered: %+v", es)
	}
	es, _ = pg.List(ctx, Query{Visibility: all, After: 3})
	if len(es) != 3 {
		t.Errorf("after 3: %+v", es)
	}
	ns, _ := pg.Units(ctx, outsider)
	if len(ns) != 1 || ns[0] != "todo" {
		t.Errorf("units: %v", ns)
	}

	pg.Pool.Exec(ctx, "TRUNCATE routine_state")
	at := time.Date(2026, 11, 14, 6, 30, 0, 0, time.UTC)
	if err := pg.SaveRoutineState(ctx, "todo/dev/morning", RoutineState{Last: at}); err != nil {
		t.Fatal(err)
	}
	pg.SaveRoutineState(ctx, "todo/dev/on-main", RoutineState{Head: "c1"})
	pg.SaveRoutineState(ctx, "todo/dev/on-main", RoutineState{Head: "c2"})
	pg.SaveRoutineState(ctx, "todo/dev/on-alert#alert:f1:1", RoutineState{Last: at})
	if err := pg.DeleteRoutineState(ctx, "todo/dev/on-alert#alert:f1:1"); err != nil {
		t.Fatal(err)
	}
	st, err := pg.RoutineStates(ctx)
	if err != nil || len(st) != 2 || !st["todo/dev/morning"].Last.Equal(at) || st["todo/dev/on-main"].Head != "c2" || !st["todo/dev/on-main"].Last.IsZero() {
		t.Errorf("routine state: %v %+v", err, st)
	}

	// Questions, and the person's waiting ones in the feed.
	pg.Pool.Exec(ctx, "TRUNCATE questions RESTART IDENTITY")
	q := &Question{At: at, Unit: "todo", Agent: "todo/dev", Person: "bob", Text: "Blue?", Channel: "ch", Message: "m1", Root: "m1",
		User: "u-bob", Key: "routine\x00todo/dev/n", Chat: "routine:todo/dev/n", Run: []byte(`{"owner":"bob"}`), EventKey: "question:1", Status: QuestionWaiting}
	if err := pg.AddQuestion(ctx, q); err != nil || q.ID != 1 {
		t.Fatalf("add: %v %d", err, q.ID)
	}
	waiting, err := pg.Questions(ctx, QuestionWaiting)
	if err != nil || len(waiting) != 1 || waiting[0].Key != q.Key || string(waiting[0].Run) != `{"owner": "bob"}` || !waiting[0].At.Equal(at) {
		t.Fatalf("waiting: %v %+v", err, waiting)
	}
	q.Status, q.Answer, q.Answered = QuestionAnswered, "Green", at.Add(time.Hour)
	if err := pg.SetQuestion(ctx, *q); err != nil {
		t.Fatal(err)
	}
	if w, _ := pg.Questions(ctx, QuestionWaiting); len(w) != 0 {
		t.Errorf("still waiting: %+v", w)
	}
	if a, _ := pg.Questions(ctx, QuestionAnswered); len(a) != 1 || a[0].Answer != "Green" || !a[0].Answered.Equal(at.Add(time.Hour)) {
		t.Errorf("answered: %+v", a)
	}
	pg.Record(ctx, Event{Kind: KindQuestion, Unit: "todo", Audience: AudienceMembers, Actor: "bob", Status: StatusWaiting, Title: "asks bob", Key: "q:b"})
	pg.Record(ctx, Event{Kind: KindQuestion, Unit: "todo", Audience: AudienceMembers, Actor: "carol", Status: StatusWaiting, Title: "asks carol", Key: "q:c"})
	mine, _ := pg.List(ctx, Query{Visibility: all, Kinds: []string{KindQuestion}, Actor: "bob", Status: StatusWaiting})
	if len(mine) != 1 || mine[0].Title != "asks bob" {
		t.Errorf("bob's: %+v", mine)
	}
}

// An event recorded by any service wakes those listening, on their own
// connection.
func TestPostgresListen(t *testing.T) {
	url := os.Getenv("GARRISON_TEST_POSTGRES")
	if url == "" {
		t.Skip("GARRISON_TEST_POSTGRES is not set")
	}
	listening, err := Open(ctx, url, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	recording, err := Open(ctx, url, 30*time.Second) // another service, opening the schema again
	if err != nil {
		t.Fatal(err)
	}
	woke := make(chan struct{}, 10)
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	go listening.Listen(lctx, func() { woke <- struct{}{} })
	wait := func(what string) {
		t.Helper()
		select {
		case <-woke:
		case <-time.After(5 * time.Second):
			t.Fatalf("not woken: %s", what)
		}
	}
	wait("at the start, for what came before")
	recording.Record(ctx, Event{Source: SourceGit, Kind: KindPush, Unit: "todo", Repo: "app", Title: "pushed"})
	wait("by a recorded event")
}

// TestPostgresSessions: a session's file grows piece by piece, is begun anew
// at offset 0, and goes with its session.
func TestPostgresSessions(t *testing.T) {
	url := os.Getenv("GARRISON_TEST_POSTGRES")
	if url == "" {
		t.Skip("GARRISON_TEST_POSTGRES is not set")
	}
	pg, err := Open(ctx, url, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pg.DeleteSession(ctx, "s"))
	must(pg.AddSession(ctx, "s", "a.jsonl", 0, []byte("one\n")))
	must(pg.AddSession(ctx, "s", "a.jsonl", 4, []byte("two\x00\n")))
	if err := pg.AddSession(ctx, "s", "a.jsonl", 4, []byte("two\n")); err != ErrSessionOffset {
		t.Errorf("a piece twice: %v", err)
	}
	if d, err := pg.SessionData(ctx, "s", "a.jsonl"); err != nil || string(d) != "one\ntwo\x00\n" {
		t.Errorf("%q, %v", d, err)
	}
	if f, err := pg.SessionFiles(ctx, "s"); err != nil || len(f) != 1 || f[0].Size != 9 {
		t.Errorf("%+v, %v", f, err)
	}
	must(pg.AddSession(ctx, "s", "a.jsonl", 0, []byte("new\n")))
	if d, _ := pg.SessionData(ctx, "s", "a.jsonl"); string(d) != "new\n" {
		t.Errorf("begun anew: %q", d)
	}
	must(pg.SetSessionPatches(ctx, "s", []SessionPatch{{Path: "app", Patch: "p"}}))
	if p, err := pg.SessionPatches(ctx, "s"); err != nil || len(p) != 1 || p[0].Patch != "p" {
		t.Errorf("%+v, %v", p, err)
	}
	if p, err := pg.SessionPatches(ctx, "none"); err != nil || len(p) != 0 {
		t.Errorf("no session: %+v, %v", p, err)
	}
	if n, err := pg.IdleSessions(ctx, time.Now().Add(time.Hour)); err != nil || len(n) != 1 || n[0] != "s" {
		t.Errorf("idle: %v, %v", n, err)
	}
	if n, _ := pg.IdleSessions(ctx, time.Now().Add(-time.Hour)); len(n) != 0 {
		t.Errorf("idle an hour ago: %v", n)
	}
	must(pg.DeleteSession(ctx, "s"))
	if f, _ := pg.SessionFiles(ctx, "s"); len(f) != 0 {
		t.Errorf("after its end: %+v", f)
	}
	must(pg.SetAgentImage(ctx, "scout", "i:1"))
	must(pg.SetAgentImage(ctx, "scout", "i:2"))
	if i, err := pg.AgentImage(ctx, "scout"); err != nil || i != "i:2" {
		t.Errorf("image %q, %v", i, err)
	}
	if i, err := pg.AgentImage(ctx, "nobody"); err != nil || i != "" {
		t.Errorf("no image: %q, %v", i, err)
	}
}

// Pictures go with their message and chat, and are the person's alone; a
// film is kept as one.
func TestPostgresPictures(t *testing.T) {
	url := os.Getenv("GARRISON_TEST_POSTGRES")
	if url == "" {
		t.Skip("GARRISON_TEST_POSTGRES is not set")
	}
	ctx := context.Background()
	p, err := Open(ctx, url, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := p.MakeChat(ctx, Chat{Person: "pia", Agent: "todo/coder"})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := p.AddChatMessage(ctx, ChatMessage{Chat: chat, Role: ChatPerson, Text: ""})
	p.AddChatMessage(ctx, ChatMessage{Chat: chat, Role: ChatAgent, Text: "What is it?"})
	var ids []string
	for _, j := range []string{"one", "two"} {
		id, err := p.AddChatPicture(ctx, ChatPicture{Chat: chat, Message: first, JPEG: []byte(j)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := p.PictureSays(ctx, ids[1], "A knife."); err != nil {
		t.Fatal(err)
	}
	msgs, err := p.ChatMessages(ctx, chat)
	if err != nil || len(msgs) != 2 || len(msgs[1].Pictures) != 0 || len(msgs[0].Pictures) != 2 || msgs[0].Pictures[0].ID != ids[0] || msgs[0].Pictures[1].Says != "A knife." {
		t.Fatalf("%v %+v", err, msgs)
	}
	if c, _, _ := p.ChatOf(ctx, chat, "pia"); c.Title != "A picture" {
		t.Errorf("title %q", c.Title)
	}
	if pic, found, err := p.ChatPicture(ctx, ids[0], "pia"); err != nil || !found || string(pic.JPEG) != "one" || pic.Chat != chat {
		t.Errorf("hers: %+v %v %v", pic, found, err)
	}
	if _, found, err := p.ChatPicture(ctx, ids[0], "quinn"); err != nil || found {
		t.Errorf("another person's: %v %v", found, err)
	}
	id, err := p.SaveShot(ctx, Shot{Unit: "todo", Person: "pia", PNG: []byte("webm"), Film: true})
	if err != nil {
		t.Fatal(err)
	}
	if s, found, err := p.Shot(ctx, id); err != nil || !found || !s.Film || s.File() != id+".webm" {
		t.Errorf("a film: %+v %v %v", s, found, err)
	}
}
