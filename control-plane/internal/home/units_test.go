package home

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
)

type fakeUnitPages map[string]string // unit -> unit.md, as bob sees it

func (f fakeUnitPages) UnitMD(_ context.Context, unit, person string) (string, error) {
	md, ok := f[unit]
	if !ok {
		return "", ErrUnitHidden
	}
	return md, nil
}
func (f fakeUnitPages) PersonUnitsMD(_ context.Context, person string) (string, error) {
	return f["todo"], nil
}

func TestTheUnits(t *testing.T) {
	s, _ := server()
	s.Units = fakeUnitPages{"todo": "# todo: Our <b>todo</b> list\n\nPeople: alice (admins); bob (members).\n\n## Apps\n\n- todo: https://todo.home.test/, at fedcba9, running\n\n## Agents' rights and routines here\n\n- @coder: merge on app into dev, for members\n"}
	var u unitJSON
	json.Unmarshal(apiGet(s.APIHandler("https://app.garrison.home.test"), "bob", "/v1/units/todo").Body.Bytes(), &u)
	for _, want := range []string{"<h1>todo: Our &lt;b&gt;todo&lt;/b&gt; list</h1>", `<a href="https://todo.home.test/">https://todo.home.test/</a>`, `@coder</span>: merge on app`, "<h2>Apps</h2>"} {
		if !strings.Contains(u.HTML, want) {
			t.Errorf("no %q in %s", want, u.HTML)
		}
	}
	if strings.Contains(u.HTML, "<b>todo</b>") {
		t.Error("unit.md's HTML is not escaped")
	}
	// unit.md as Markdown stays here; its page is the front end's.
	w := get(s, "bob", "/u/todo.md")
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || !strings.HasPrefix(w.Body.String(), "# todo") {
		t.Errorf("as Markdown: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(s, "bob", "/u/todo"); w.Code != http.StatusFound || w.Header().Get("Location") != "https://app.garrison.home.test/u/todo" {
		t.Errorf("its page: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := get(s, "bob", "/u/secret.md"); w.Code != 404 {
		t.Errorf("a hidden unit: %d", w.Code)
	}
}

// A screenshot shown in a chat: to the person who asked, the unit's people
// and root admins; to nobody else, as if it were not there.
func TestShotsAreServedToWhomMaySee(t *testing.T) {
	s, _ := server()
	shots := &events.MemoryShots{}
	s.Shots = shots
	s.Access = access{"alice": {All: true}, "bob": {Members: map[string]bool{"todo": true}}, "carl": {}, "erin": {Members: map[string]bool{"lab": true}}}
	id, _ := shots.SaveShot(context.Background(), events.Shot{Unit: "todo", Person: "carl", URL: "https://todo.home.test/", PNG: []byte("\x89PNG")})
	for who, want := range map[string]int{"carl": 200, "bob": 200, "alice": 200, "erin": 404} {
		w := get(s, who, "/shots/"+id+".png")
		if w.Code != want {
			t.Errorf("%s: %d, want %d", who, w.Code, want)
		}
		if want == 200 && (w.Header().Get("Content-Type") != "image/png" || w.Body.String() != "\x89PNG") {
			t.Errorf("%s: %s %q", who, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	film, _ := shots.SaveShot(context.Background(), events.Shot{Unit: "todo", Person: "carl", PNG: []byte("webm"), Film: true})
	if w := get(s, "carl", "/shots/"+film+".webm"); w.Code != 200 || w.Header().Get("Content-Type") != "video/webm" || w.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("a film: %d %v", w.Code, w.Header())
	}
	if w := get(s, "carl", "/shots/"+film+".png"); w.Code != 404 {
		t.Errorf("a film as a picture: %d", w.Code)
	}
	if w := get(s, "carl", "/shots/nothing.png"); w.Code != 404 {
		t.Errorf("no such shot: %d", w.Code)
	}
}

// fakeAutonomy: todo, where alice is the admin; set records each switch.
type fakeAutonomy struct {
	decide string
	set    []string
}

func (f *fakeAutonomy) Autonomy(_ context.Context, ns string) (agents.Autonomy, error) {
	return agents.Autonomy{Decide: f.decide}, nil
}
func (f *fakeAutonomy) MayDecide(_ context.Context, ns, person string) (bool, error) {
	return person == "alice", nil
}
func (f *fakeAutonomy) SetDecide(_ context.Context, ns, person, decide string) (int, error) {
	f.set = append(f.set, person+" "+decide)
	if decide == agents.DecideAgents {
		return 7, nil // a change to approve
	}
	f.decide = decide
	return 0, nil
}

// A unit's page says who decides; its admins switch it: to the agents as
// a change to approve, back to people at once.
func TestWhoDecides(t *testing.T) {
	s, m := server()
	s.Units = fakeUnitPages{"todo": "# todo\n"}
	f := &fakeAutonomy{decide: agents.DecidePeople}
	s.Autonomy = f
	h := s.APIHandler("https://app.garrison.home.test")
	var u unitJSON
	json.Unmarshal(apiGet(h, "bob", "/v1/units/todo").Body.Bytes(), &u)
	if u.Decide != agents.DecidePeople || u.MayDecide {
		t.Errorf("bob, a member: %+v", u)
	}
	if w := apiSendFrom(h, "POST", "alice", "https://shop.home.test", "/v1/units/todo/decide", `{"decide":"agents"}`); w.Code != http.StatusForbidden {
		t.Errorf("from an app's page: %d", w.Code)
	}
	if w := apiSend(h, "POST", "alice", "/v1/units/todo/decide", `{"decide":"agents"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"change":7`) {
		t.Errorf("to the agents: %d %s", w.Code, w.Body)
	}
	f.decide = agents.DecideAgents
	if w := apiSend(h, "POST", "alice", "/v1/units/todo/decide", `{"decide":"people"}`); w.Code != 200 || f.decide != agents.DecidePeople {
		t.Errorf("back to people: %d %s %s", w.Code, w.Body, f.decide)
	}
	if strings.Join(f.set, ",") != "alice agents,alice people" {
		t.Errorf("switched: %v", f.set)
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindAutonomy}})
	if len(es) != 2 {
		t.Errorf("the feed has %d switches", len(es))
	}
}
