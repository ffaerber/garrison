package home

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
)

// pushService stands for a browser maker's: it counts what comes for each
// device, and says status.
type pushService struct {
	*httptest.Server
	got    map[string]int
	status int
}

func newPushService(t *testing.T) *pushService {
	p := &pushService{got: map[string]int{}, status: http.StatusCreated}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.got[r.URL.Path]++
		w.WriteHeader(p.status)
	}))
	t.Cleanup(p.Close)
	return p
}

// subscribe is a browser's subscription at path, for kinds, as JSON.
func (p *pushService) subscribe(path string, kinds ...string) string {
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	b, _ := json.Marshal(map[string]any{"endpoint": p.URL + path, "p256dh": base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		"auth": base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef")), "name": "Chrome on Android", "kinds": kinds})
	return string(b)
}

func pushServer(t *testing.T) (*Server, *events.Memory, *events.MemoryChats, *pushService) {
	s, m := server()
	p := newPushService(t)
	chats := &events.MemoryChats{}
	s.Chats = chats
	s.Push = &Push{Store: &events.MemoryPushes{}, Extra: []string{p.URL}}
	return s, m, chats, p
}

// A person is told once of what is new, on each device that wants it, and
// not of what waited before they turned it on.
func TestToldOnceOfWhatIsNew(t *testing.T) {
	s, m, chats, p := pushServer(t)
	h := s.APIHandler("https://app.garrison.home.test")
	ctx := context.Background()
	later := time.Now()
	s.Now = func() time.Time { return later }
	alert := func(n int) {
		m.Record(ctx, events.Event{Source: events.SourceAlerts, Kind: events.KindAlert, Status: events.StatusFailed, Unit: "todo", Audience: events.AudienceMembers, Title: fmt.Sprintf("DiskFull %d", n), Key: fmt.Sprintf("alert:%d:1", n)})
	}
	alert(1)
	for _, body := range []string{p.subscribe("/phone", "waits", "done", "alerts"), p.subscribe("/laptop", "alerts")} {
		if w := chatSend(h, "POST", "alice", "/v1/push", body); w.Code != http.StatusCreated {
			t.Fatalf("turned on: %d %s", w.Code, w.Body)
		}
	}
	told := func(what string, phone, laptop int) {
		t.Helper()
		clear(p.got)
		s.tellAll(ctx, false)
		if p.got["/phone"] != phone || p.got["/laptop"] != laptop {
			t.Errorf("%s: %v, want phone %d, laptop %d", what, p.got, phone, laptop)
		}
	}
	told("what waited before", 0, 0)
	alert(2)
	told("an alert", 1, 1)
	told("the same alert", 0, 0)
	m.Record(ctx, events.Event{Source: events.SourceGit, Kind: events.KindPipeline, Status: events.StatusFailed, Unit: "todo", Repo: "app", Title: "a pipeline failed", Key: "run:1"})
	told("a pipeline that failed", 0, 0)

	// What an agent wrote: not while alice may have it before her.
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "garrison/commander"})
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: "It is live."})
	told("an answer a moment ago", 0, 0)
	later = later.Add(time.Minute)
	chats.SetChatWorking(ctx, id, true)
	told("while the agent goes on", 0, 0)
	chats.SetChatWorking(ctx, id, false)
	told("an answer unread for a minute", 1, 0)
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: "And shared."})
	chats.ReadChat(ctx, id)
	later = later.Add(time.Minute)
	told("one she has read", 0, 0)

	// A question in a chat is told as a question, not as a message too.
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: "Which colour?"})
	m.Record(ctx, events.Event{Source: events.SourceAgents, Kind: events.KindQuestion, Status: events.StatusWaiting, Unit: "todo", Actor: "alice", Title: "Which colour?", Key: "question:7",
		Link: fmt.Sprintf("https://app.garrison.home.test/u/garrison/commander?chat=%d", id)})
	later = later.Add(time.Minute)
	told("a question", 1, 0)
	m.Record(ctx, events.Event{Source: events.SourceAgents, Kind: events.KindQuestion, Status: events.StatusOK, Unit: "todo", Actor: "alice", Title: "Which colour?", Key: "question:7"})
	chats.ReadChat(ctx, id)

	// Many at once are one message.
	for n := 3; n < 9; n++ {
		alert(n)
	}
	told("six alerts at once", 1, 1)

	// A browser that unsubscribed is forgotten.
	p.status = http.StatusGone
	alert(10)
	s.tellAll(ctx, false)
	if ds, _ := s.Push.Store.PushDevices(ctx); len(ds) != 0 {
		t.Errorf("still kept: %+v", ds)
	}
}

// Each is told of their own units only, and someone who is gone of nothing.
func TestToldOfTheirOwn(t *testing.T) {
	s, m, _, p := pushServer(t)
	s.Access = access{"bob": {Members: map[string]bool{"news": true}, Repos: map[string]bool{"news/config": true, "todo/config": true}}, "dave": {Members: map[string]bool{"news": true}}}
	h := s.APIHandler("https://app.garrison.home.test")
	ctx := context.Background()
	for _, who := range []string{"bob", "dave"} {
		if w := chatSend(h, "POST", who, "/v1/push", p.subscribe("/"+who, "alerts")); w.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", who, w.Code, w.Body)
		}
	}
	m.Record(ctx, events.Event{Source: events.SourceDeployer, Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Title: "a deploy in todo, whose repo bob may read", Key: "d:1"})
	s.tellAll(ctx, false)
	if len(p.got) != 0 {
		t.Errorf("told of another unit: %v", p.got)
	}
	s.Access = gone{s.Access, "dave"}
	s.cache = nil
	m.Record(ctx, events.Event{Source: events.SourceAlerts, Kind: events.KindAlert, Status: events.StatusFailed, Unit: "news", Audience: events.AudienceMembers, Title: "Down", Key: "alert:1:1"})
	s.tellAll(ctx, false)
	if p.got["/bob"] != 1 || p.got["/dave"] != 0 {
		t.Errorf("told: %v", p.got)
	}
	if ds, _ := s.Push.Store.PushDevices(ctx); len(ds) != 1 || ds[0].Person != "bob" {
		t.Errorf("devices: %+v", ds)
	}
}

// gone is Access once who has no account any more.
type gone struct {
	Access
	who string
}

func (g gone) Visibility(ctx context.Context, person string) (events.Visibility, error) {
	if person == g.who {
		return events.Visibility{}, events.ErrNoAccount
	}
	return g.Access.Visibility(ctx, person)
}

// What a waiting change calls for.
func TestWhatAChangeCallsFor(t *testing.T) {
	check := func(name, state string) changes.Check { return changes.Check{Name: name, State: state} }
	for what, c := range map[string]struct {
		card changes.Card
		want string
	}{
		"another's, checked":              {changes.Card{Checks: []changes.Check{check(approvalCheck, "pending"), check("build", "success")}}, "A change waits for you"},
		"another's, still building":       {changes.Card{Checks: []changes.Check{check(approvalCheck, "pending"), check("build", "pending")}}, ""},
		"another's, whose build failed":   {changes.Card{Checks: []changes.Check{check("build", "failure")}}, ""},
		"theirs, for others to approve":   {changes.Card{Mine: true, Checks: []changes.Check{check(approvalCheck, "pending")}}, ""},
		"theirs, approved":                {changes.Card{Mine: true, Approvals: []string{"bob"}, Checks: []changes.Check{check(approvalCheck, "success")}}, "Your change can be merged"},
		"theirs, where none must approve": {changes.Card{Mine: true, NoApproval: true}, "Your change can be merged"},
	} {
		if got := callsFor(c.card); got != c.want {
			t.Errorf("%s: %q, want %q", what, got, c.want)
		}
	}
}

// The devices over the API: a person's own, without their addresses, and
// only where a browser's maker takes messages.
func TestDevices(t *testing.T) {
	s, _, _, p := pushServer(t)
	h := s.APIHandler("https://app.garrison.home.test")
	post := func(who, path, body string) int { return chatSend(h, "POST", who, path, body).Code }
	sub := p.subscribe("/secret", "waits")
	if c := post("alice", "/v1/push", sub); c != http.StatusCreated {
		t.Fatalf("turned on: %d", c)
	}
	for what, body := range map[string]string{
		"an address within": strings.Replace(sub, p.URL, "http://postgres:5432", 1),
		"no kind":           strings.Replace(sub, `["waits"]`, `[]`, 1),
		"an unknown kind":   strings.Replace(sub, `"waits"`, `"all"`, 1),
		"no JSON":           "x",
	} {
		if c := post("alice", "/v1/push", body); c != http.StatusBadRequest {
			t.Errorf("%s: %d", what, c)
		}
	}
	list := func(who string) (ids []string) {
		w := apiGet(h, who, "/v1/push")
		if strings.Contains(w.Body.String(), "/secret") {
			t.Errorf("%s reads the address: %s", who, w.Body)
		}
		var in struct{ Devices []deviceJSON }
		json.Unmarshal(w.Body.Bytes(), &in)
		for _, d := range in.Devices {
			ids = append(ids, d.ID)
		}
		return ids
	}
	id := deviceID(p.URL + "/secret")
	if !slices.Equal(list("alice"), []string{id}) || list("dave") != nil {
		t.Errorf("alice's %v, dave's %v", list("alice"), list("dave"))
	}
	if c := post("dave", "/v1/push/"+id+"/try", ""); c != http.StatusNotFound || p.got["/secret"] != 0 {
		t.Errorf("dave tries alice's device: %d", c)
	}
	if c := post("alice", "/v1/push/"+id+"/try", ""); c != http.StatusOK || p.got["/secret"] != 1 {
		t.Errorf("alice tries it: %d", c)
	}
	chatSend(h, "DELETE", "dave", "/v1/push/"+id, "")
	if len(list("alice")) != 1 {
		t.Error("dave removed alice's device")
	}
	// The same browser, with dave signed in now: no longer alice's.
	if post("dave", "/v1/push", sub); len(list("alice")) != 0 || len(list("dave")) != 1 {
		t.Errorf("alice's %v, dave's %v", list("alice"), list("dave"))
	}
	chatSend(h, "DELETE", "dave", "/v1/push/"+id, "")
	if len(list("dave")) != 0 {
		t.Error("it is still there")
	}
}

// The page computes the same ID (ui/test/push.test.js).
func TestADevicesID(t *testing.T) {
	if id := deviceID("https://push.example/abc"); id != "f7a263f8786e9f9540c48a757245e312" {
		t.Error(id)
	}
}

// A page nobody looks at reads the chat and leaves it unread.
func TestPeeking(t *testing.T) {
	s, _, chats, _ := pushServer(t)
	s.ChatAgents = &fakeChatAgents{}
	h := s.APIHandler("https://app.garrison.home.test")
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "garrison/commander"})
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: "Done."})
	for _, x := range []struct {
		query  string
		unread bool
	}{{"?peek=1", true}, {"", false}} {
		if w := apiGet(h, "alice", fmt.Sprintf("/v1/chats/%d%s", id, x.query)); !strings.Contains(w.Body.String(), "Done.") {
			t.Fatalf("%q: %s", x.query, w.Body)
		}
		if c, _, _ := chats.ChatByID(ctx, id); c.Unread != x.unread {
			t.Errorf("%q: unread %v", x.query, c.Unread)
		}
	}
}
