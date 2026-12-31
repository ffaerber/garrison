package home

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitops"
	"garrison/control-plane/internal/health"
)

type fakeDomains struct {
	list  []gitops.DomainState
	asked []string
}

func (f *fakeDomains) List(context.Context) ([]gitops.DomainState, error) { return f.list, nil }

func (f *fakeDomains) Propose(_ context.Context, person, unit, domain, app string, drop bool) (int, error) {
	if domain == "game.example" && !drop {
		return 0, fmt.Errorf("%w: game.example stands for the app web already", gateway.ErrInvalid)
	}
	f.asked = append(f.asked, fmt.Sprintf("%s %s %s %q %t", person, unit, domain, app, drop))
	return 7, nil
}

// An app is shown, and shared, at its own domain first.
func TestAnAppsOwnDomainComesFirst(t *testing.T) {
	s, _ := server()
	s.Links = &events.MemoryLinks{}
	s.Access = access{"alice": {All: true, Person: "alice"}}
	s.Apps = someApps{{Unit: "game", App: "chess", Environment: "main", Stack: "chess.game", Access: health.AccessPeople,
		Hosts: []string{"chess.game.home.test", "chess-with-friends.example"}}}
	h := s.APIHandler("https://app.garrison.home.test")
	if body := apiGet(h, "alice", "/v1/apps").Body.String(); !strings.Contains(body, `"urls":["https://chess-with-friends.example/","https://chess.game.home.test/"]`) {
		t.Errorf("the app: %s", body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/apps/game/chess.game/links", `{}`); !strings.Contains(w.Body.String(), `"link":"https://chess-with-friends.example/`) {
		t.Errorf("the link: %d %s", w.Code, w.Body)
	}
}

// The people of a unit see its domains with the records to set, and
// propose one; what cannot be is refused before a change is made.
func TestDomainsOfTheUnits(t *testing.T) {
	s, _ := server()
	s.Access = access{
		"alice": {All: true, Person: "alice"},
		"bob":   {Person: "bob", Members: map[string]bool{"game": true}, Repos: map[string]bool{"game/config": true}},
		"dave":  {Person: "dave", Repos: map[string]bool{"game/config": true}},
		"erin":  {Person: "erin"},
	}
	f := &fakeDomains{list: []gitops.DomainState{
		{Domain: "game.example", Unit: "game", App: "web", State: gitops.DomainMissing, Detail: "There is no record yet.", Records: []gitops.Record{{Name: "game.example", Type: "A", To: "192.0.2.1"}}},
		{Domain: "lab.example", Unit: "lab", State: gitops.DomainRight, Live: true},
	}}
	s.Domains = f
	s.Apps = someApps{
		{Unit: "game", App: "web", Environment: "main", Stack: "web.game", Hosts: []string{"game.home.test"}, Access: health.AccessPeople},
		{Unit: "game", App: "worker", Environment: "main", Stack: "worker.game"},
		{Unit: "garrison", App: "home", Environment: "main", Stack: "home.garrison", Hosts: []string{"garrison.home.test"}},
	}
	h := s.APIHandler("https://app.garrison.home.test")
	for who, want := range map[string][3]bool{"alice": {true, true, true}, "bob": {true, false, true}, "dave": {true, false, false}, "erin": {}} {
		body := apiGet(h, who, "/v1/domains").Body.String()
		got := [3]bool{strings.Contains(body, `"to":"192.0.2.1"`), strings.Contains(body, "lab.example"), strings.Contains(body, `"units":["game"]`)}
		if got != want {
			t.Errorf("%s sees %s", who, body)
		}
	}
	for _, c := range []struct {
		who, body string
		want      int
	}{
		{"dave", `{"unit":"game","domain":"new.example","app":"web"}`, 403},
		{"alice", `{"unit":"garrison","domain":"new.example"}`, 403},
		{"bob", `{"unit":"game","domain":"not a domain"}`, 400},
		{"bob", `{"unit":"game","domain":"x\" }, { domain: \"y.example"}`, 400},
		{"bob", `{"unit":"game","domain":"api.lab.example"}`, 400},
		{"bob", `{"unit":"game","domain":"x.home.test"}`, 400},
		{"bob", `{"unit":"game","domain":"new.example","app":"worker"}`, 400},
		{"bob", `{"unit":"game","domain":"game.example","app":"web"}`, 400},
	} {
		if w := apiSend(h, "POST", c.who, "/v1/domains", c.body); w.Code != c.want || errorOf(w) == "" {
			t.Errorf("%s %s: %d %s", c.who, c.body, w.Code, w.Body)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("proposed: %v", f.asked)
	}
	if w := apiSend(h, "POST", "bob", "/v1/domains", `{"unit":"game","domain":" https://New.Example/ ","app":"web"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"change":7`) {
		t.Errorf("bob proposes: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "DELETE", "bob", "/v1/domains/game/game.example", ""); w.Code != 200 {
		t.Errorf("bob gives it up: %d %s", w.Code, w.Body)
	}
	if got := strings.Join(f.asked, "; "); got != `bob game new.example "web" false; bob game game.example "" true` {
		t.Errorf("proposed: %s", got)
	}
}
