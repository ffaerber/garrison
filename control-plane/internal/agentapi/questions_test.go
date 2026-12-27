package agentapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
)

func TestARoutineAsksItsPersonAndGoesOn(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "colours", Every: time.Hour, Raw: "1h", Owner: "bob", Task: `call ask_person {"question":"Blue or green for the header?"}`},
	}}}
	d := withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	feed := &events.Memory{}
	s.Events = feed
	now := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	store := &events.MemoryQuestions{}
	q := &Questions{Server: s, Store: store, Now: clock}
	s.Questions = q
	r := &Routines{Server: s, Git: g, Now: clock}
	ctx := context.Background()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("waited in vain for %s; posts: %+v", what, poster.all())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waiting := func() []events.Question {
		list, _ := store.Questions(ctx, events.QuestionWaiting)
		return list
	}

	r.Check(ctx) // first seen
	now = now.Add(61 * time.Minute)
	r.Check(ctx)
	waitFor("the question", func() bool { return len(waiting()) == 1 })
	waitFor("the routine to end", func() bool {
		es, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindRoutine}, Status: events.StatusOK})
		return len(es) == 1
	})

	// Posted in the unit's channel, naming bob; nothing else is, as the
	// routine waits.
	posts := poster.all()
	if len(posts) != 1 || posts[0].Mention != "bob" || posts[0].Channel != "" || !strings.Contains(posts[0].Text, "Blue or green for the header?") ||
		!strings.Contains(posts[0].Text, "Answer here") {
		t.Fatalf("posts: %+v", posts)
	}
	x := waiting()[0]
	if x.Person != "bob" || x.Channel != "ch-homepage" || x.Message != "m1" || x.Root != "m1" || x.User != "u-bob" || x.Key != "routine\x00homepage/dev/colours" {
		t.Errorf("question: %+v", x)
	}
	// bob's dashboard lists it.
	mine, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{Person: "bob", Members: map[string]bool{"homepage": true}},
		Kinds: []string{events.KindQuestion}, Actor: "bob", Status: events.StatusWaiting})
	if len(mine) != 1 || !strings.Contains(mine[0].Title, "homepage/dev asks bob: Blue or green") || mine[0].Link != "https://app.garrison.example.com/inbox" {
		t.Errorf("waiting for bob: %+v", mine)
	}

	// Someone else's reply is not the answer.
	poster.reply("ch-homepage", "m1", "u-alice", "Red!")
	q.Check(ctx)
	if len(waiting()) != 1 {
		t.Fatal("alice answered for bob")
	}

	// bob's is: the run goes on in the same sandbox, and says so in the
	// thread.
	poster.reply("ch-homepage", "m1", "u-bob", "Green, please.")
	q.Check(ctx)
	waitFor("the answer in the thread", func() bool { return len(poster.all()) == 2 })
	q.wg.Wait()
	reply := poster.all()[1]
	if reply.Parent != "m1" || reply.Channel != "ch-homepage" || !strings.Contains(reply.Text, "Their answer: Green, please.") {
		t.Errorf("reply: %+v", reply)
	}
	if d.Created != 1 {
		t.Errorf("%d sandboxes; the run goes on in its own", d.Created)
	}
	if len(waiting()) != 0 {
		t.Error("still waiting")
	}
	if es, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindQuestion}}); len(es) != 2 || es[0].Status != events.StatusOK || !strings.Contains(es[0].Detail, "bob answered: Green, please.") || es[1].Status != events.StatusWaiting {
		t.Errorf("the question in the feed: %+v", es)
	}

	// Asked again and left unanswered: after a day, it stops waiting.
	now = now.Add(time.Hour)
	r.Check(ctx)
	waitFor("the second question", func() bool { return len(waiting()) == 1 })
	now = now.Add(QuestionWait + time.Minute)
	q.Check(ctx)
	if len(waiting()) != 0 {
		t.Fatal("waits forever")
	}
	last := poster.all()[len(poster.all())-1]
	if last.Parent != "m3" || !strings.Contains(last.Text, "No answer within 24 hours") {
		t.Errorf("expired: %+v", last)
	}
}

// In a chat, the person reads the answer: the agent asks there.
func TestAskPersonOnlyWithNobodyWatching(t *testing.T) {
	s, _, _ := setup(t)
	withSandboxes(t, s)
	s.Poster = &fakePoster{}
	s.Questions = &Questions{Server: s, Store: &events.MemoryQuestions{}}
	_, content := chatIn(t, s, "chat-1", "homepage/reader", Message{Role: "user", Content: `call ask_person {"question":"Which?"}`})
	if !strings.Contains(content, "not needed: a person reads your answer") {
		t.Errorf("content: %q", content)
	}
	if list, _ := s.Questions.Store.Questions(context.Background(), events.QuestionWaiting); len(list) != 0 {
		t.Errorf("kept: %+v", list)
	}
}

// In the app, a routine's question starts a chat of the person's own with
// the agent; their message there is the answer, which starts no turn of its
// own: the routine goes on in that chat.
func TestARoutineAsksInTheAppAndGoesOn(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "colours", Every: time.Hour, Raw: "1h", Owner: "bob", Task: `call ask_person {"question":"Blue or green for the header?"}`},
	}}}
	d := withSandboxes(t, s)
	s.Verifier = fakeVerifier{"tok-bob": {Name: "bob"}, "tok-alice": {Name: "alice"}}
	chats := &events.MemoryChats{}
	feed := &events.Memory{}
	s.Chats, s.Events = chats, feed
	s.Poster = &AppPoster{Chats: chats, Events: feed, Domain: "example.com"}
	now := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	store := &events.MemoryQuestions{}
	q := &Questions{Server: s, Store: store, Now: clock}
	s.Questions = q
	r := &Routines{Server: s, Git: g, Now: clock}
	ctx := context.Background()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("waited in vain for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waiting := func() []events.Question {
		list, _ := store.Questions(ctx, events.QuestionWaiting)
		return list
	}
	r.Check(ctx)
	now = now.Add(61 * time.Minute)
	r.Check(ctx)
	waitFor("the question", func() bool { return len(waiting()) == 1 })

	// bob's new chat with the agent holds it; the feed links it.
	mine, _ := chats.PersonChats(ctx, "bob", "homepage/dev")
	if len(mine) != 1 || !strings.Contains(mine[0].Title, "Blue or green") {
		t.Fatalf("bob's chats: %+v", mine)
	}
	id := mine[0].ID
	x := waiting()[0]
	if x.Channel != AppChannel(id) || x.User != "bob" {
		t.Errorf("question: %+v", x)
	}
	asked, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindQuestion}})
	if len(asked) != 1 || asked[0].Link != fmt.Sprintf("https://app.garrison.example.com/u/homepage/dev?chat=%d", id) {
		t.Errorf("the question in the feed: %+v", asked)
	}
	// alice cannot answer in bob's chat.
	if code, _ := say(t, s, "tok-alice", fmt.Sprint(id), "Red!"); code != http.StatusNotFound {
		t.Errorf("alice in bob's chat: %d", code)
	}
	// bob's message is the answer: no turn of its own.
	code, got := say(t, s, "tok-bob", fmt.Sprint(id), "Green, please.")
	if code != 200 || len(got) != 1 || !strings.Contains(got[0], "goes on with your answer") {
		t.Fatalf("bob answers: %d %v", code, got)
	}
	q.Check(ctx)
	waitFor("the run to go on", func() bool { return len(waiting()) == 0 })
	q.wg.Wait()
	msgs, _ := chats.ChatMessages(ctx, id)
	if len(msgs) != 3 || msgs[1].Text != "Green, please." || msgs[2].Role != events.ChatAgent || !strings.Contains(msgs[2].Text, "Their answer: Green, please.") {
		t.Errorf("the chat: %+v", msgs)
	}
	if d.Created != 1 {
		t.Errorf("%d sandboxes; the run goes on in its own", d.Created)
	}
}

// What an agent says to a unit goes into its feed; a follow-up for a person
// goes on in their latest chat with the agent.
func TestAppPosterPostsToTheFeedAndIntoChats(t *testing.T) {
	ctx := context.Background()
	chats := &events.MemoryChats{}
	feed := &events.Memory{}
	p := &AppPoster{Chats: chats, Events: feed, Domain: "example.com"}
	if _, err := p.Post(ctx, gateway.Post{Agent: "todo/commander", Text: "A quiet day.\nNothing failed."}); err != nil {
		t.Fatal(err)
	}
	es, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindPost}})
	if len(es) != 1 || es[0].Unit != "todo" || es[0].Audience != events.AudienceMembers || es[0].Title != "todo/commander: A quiet day." || !strings.Contains(es[0].Detail, "Nothing failed.") {
		t.Fatalf("the unit's post: %+v", es)
	}
	old, _ := chats.MakeChat(ctx, events.Chat{Person: "bob", Agent: "todo/coder"})
	chats.MakeChat(ctx, events.Chat{Person: "bob", Agent: "todo/coder"})
	time.Sleep(time.Millisecond)
	// The older chat is the one bob talked in last.
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: old, Role: events.ChatPerson, Text: "Make it blue."})
	posted, err := p.Post(ctx, gateway.Post{Agent: "todo/coder", Mention: "bob", Text: "Merged."})
	if err != nil || posted.Channel != AppChannel(old) {
		t.Fatalf("follow-up: %+v %v", posted, err)
	}
	// A question starts a chat of its own.
	if q, _ := p.Post(ctx, gateway.Post{Agent: "todo/coder", Mention: "bob", Fresh: true, Text: "Which one?"}); q.Channel == AppChannel(old) {
		t.Errorf("a question went into bob's chat: %+v", q)
	}
	// Its thread is that chat, bob's messages his.
	thread, _ := p.Thread(ctx, posted.Channel, "")
	if len(thread) == 0 || thread[len(thread)-1].Content != "Merged." {
		t.Errorf("thread: %+v", thread)
	}
	if url, _ := p.UnitChannel(ctx, "todo"); url != "https://app.garrison.example.com/u/todo" {
		t.Errorf("the unit's place: %s", url)
	}
}

// An answer given in time counts though it is read after the wait ran out
// (review finding 09); an answer whose run did not go on to the end, as
// when the service stopped, goes on after a restart, once (finding 10).
func TestAnAnswerInTimeAndAfterARestart(t *testing.T) {
	s, _, _ := setup(t)
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev."}}
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	store := &events.MemoryQuestions{}
	ctx := context.Background()
	asked := time.Now().Add(-QuestionWait - time.Minute)
	question := func(status, answer string) *events.Question {
		x := &events.Question{At: asked, Unit: "homepage", Agent: "homepage/dev", Person: "bob", Text: "Blue or green?",
			Channel: "ch-homepage", User: "u-bob", Key: "routine\x00homepage/dev/colours", Run: []byte(`{"started_by":"routine colours"}`),
			Status: status, Answer: answer, Message: "m-" + status, Root: "m-" + status}
		if err := store.AddQuestion(ctx, x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	said := func(answer string) int {
		n := 0
		for _, p := range poster.all() {
			if strings.Contains(p.Text, "Their answer: "+answer) {
				n++
			}
		}
		return n
	}
	statusOf := func(id int64) string {
		for _, st := range []string{events.QuestionWaiting, events.QuestionResuming, events.QuestionAnswered, events.QuestionExpired} {
			list, _ := store.Questions(ctx, st)
			for _, x := range list {
				if x.ID == id {
					return st
				}
			}
		}
		return ""
	}

	x := question(events.QuestionWaiting, "")
	poster.mu.Lock()
	poster.threads = map[string][]gateway.ThreadMessage{"ch-homepage/" + x.Root: {{ID: "r1", User: "u-bob", Content: "Green.",
		At: asked.Add(QuestionWait - time.Minute).UnixNano()}}}
	poster.mu.Unlock()
	q := &Questions{Server: s, Store: store}
	q.Check(ctx)
	q.wg.Wait()
	if said("Green.") != 1 || statusOf(x.ID) != events.QuestionAnswered {
		t.Errorf("an answer in time, read late: %d runs, %s; posts %+v", said("Green."), statusOf(x.ID), poster.all())
	}

	y := question(events.QuestionResuming, "Blue.")
	q = &Questions{Server: s, Store: store} // restarted
	q.Check(ctx)
	q.Check(ctx)
	q.wg.Wait()
	q.Check(ctx)
	q.wg.Wait()
	if said("Blue.") != 1 || statusOf(y.ID) != events.QuestionAnswered {
		t.Errorf("after a restart: %d runs, %s", said("Blue."), statusOf(y.ID))
	}
}
