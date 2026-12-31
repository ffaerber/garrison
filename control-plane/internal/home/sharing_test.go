package home

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"garrison/control-plane/internal/door"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/health"
)

type someApps []health.App

func (a someApps) Apps(context.Context) ([]health.App, error) { return a, nil }

// A person of the unit makes a link of its app and takes it back; nobody
// else does, and only an app behind the sign-in has any.
func TestSharingAnApp(t *testing.T) {
	s, m := server()
	s.Access = access{
		"alice": {All: true, Person: "alice"},
		"bob":   {Person: "bob", Members: map[string]bool{"game": true}, Repos: map[string]bool{"game/config": true}},
		"dave":  {Person: "dave", Repos: map[string]bool{"game/config": true}},
	}
	links := &events.MemoryLinks{}
	s.Links = links
	app := func(unit, name, env, access string, hosts ...string) health.App {
		stackName := name + "." + unit
		if env != "main" {
			stackName = env + "-" + stackName
		}
		return health.App{Unit: unit, App: name, Environment: env, Stack: stackName, Hosts: hosts, Access: access}
	}
	s.Apps = someApps{
		app("game", "web", "main", health.AccessPeople, "game.home.test", "api.game.home.test", "web.game.home.test"),
		app("game", "web", "dev", health.AccessPeople, "dev-web.game.home.test"),
		app("game", "blog", "main", "", "blog.game.home.test"),
		app("garrison", "home", "main", health.AccessPeople, "garrison.home.test"),
	}
	h := s.APIHandler("https://app.garrison.home.test")
	for _, c := range []struct {
		who, path, body string
		want            int
	}{
		{"dave", "/v1/apps/game/web.game/links", `{}`, 403},
		{"bob", "/v1/apps/game/dev-web.game/links", `{}`, 400},
		{"bob", "/v1/apps/game/blog.game/links", `{}`, 400},
		{"bob", "/v1/apps/game/nothing/links", `{}`, 404},
		{"bob", "/v1/apps/game/web.game/links", `{"days":91}`, 400},
		{"bob", "/v1/apps/game/web.game/links", `{"days":-1}`, 400},
		{"alice", "/v1/apps/garrison/home.garrison/links", `{}`, 403},
	} {
		if w := apiSend(h, "POST", c.who, c.path, c.body); w.Code != c.want || errorOf(w) == "" {
			t.Errorf("%s %s %s: %d %s", c.who, c.path, c.body, w.Code, w.Body)
		}
	}
	if open, _ := links.OpenLinks(context.Background()); len(open) != 0 {
		t.Fatalf("links were made: %v", open)
	}
	w := apiSend(h, "POST", "bob", "/v1/apps/game/web.game/links", `{}`)
	var made struct{ Link, Expires string }
	json.Unmarshal(w.Body.Bytes(), &made)
	if w.Code != 200 || !strings.HasPrefix(made.Link, "https://game.home.test"+door.LinkPath) || made.Expires == "" {
		t.Fatalf("bob's link: %d %s", w.Code, w.Body)
	}
	token := made.Link[strings.LastIndex(made.Link, "/")+1:]
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Limit: 100})
	said := false
	for _, e := range es {
		said = said || strings.HasPrefix(e.Title, "bob shared game/web by a link")
		if strings.Contains(e.Title+e.Detail+e.Link, token) {
			t.Error("the feed has the link's token")
		}
	}
	if !said {
		t.Error("the feed does not say that bob shared it")
	}
	if body := apiGet(h, "bob", "/v1/apps").Body.String(); !strings.Contains(body, `"by":"bob"`) || strings.Contains(body, token) {
		t.Errorf("bob's apps: %s", body)
	}
	if body := apiGet(h, "dave", "/v1/apps").Body.String(); strings.Contains(body, `"by":"bob"`) || strings.Contains(body, `"share"`) {
		t.Errorf("dave sees the links: %s", body)
	}
	if w := apiSend(h, "DELETE", "dave", "/v1/apps/links/1", ""); w.Code != 404 {
		t.Errorf("dave takes it back: %d", w.Code)
	}
	if w := apiSend(h, "DELETE", "bob", "/v1/apps/links/1", ""); w.Code != 200 {
		t.Errorf("bob takes it back: %d %s", w.Code, w.Body)
	}
	if open, _ := links.OpenLinks(context.Background()); len(open) != 0 {
		t.Errorf("still open: %v", open)
	}
}
