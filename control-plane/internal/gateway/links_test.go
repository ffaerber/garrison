package gateway

import (
	"context"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// A share link ends with its maker's place in the unit, and with its app.
func TestLinksEndWithTheirMakerAndTheirApp(t *testing.T) {
	env, g := newGit(t)
	const private = "entrypoint: web\nservices:\n  web: { image: x, port: 80 }\nenvironments:\n  main: { private: true }\n"
	env.Repo("game", "config", map[string]string{MembersFile: "admins: [alice]\nmembers: [bob]\n",
		"stacks/web.yaml": private, "stacks/open.yaml": "entrypoint: web\nservices:\n  web: { image: x, port: 80 }\nenvironments:\n  main: {}\n"})
	links := &events.MemoryLinks{}
	ctx := context.Background()
	for _, l := range [][2]string{{"bob", "web"}, {"carol", "web"}, {"root", "web"}, {"bob", "gone"}, {"bob", "open"}} {
		links.MakeLink(ctx, events.AppLink{Hash: l[0] + l[1], Unit: "game", App: l[1], By: l[0], Expires: time.Now().Add(time.Hour)})
	}
	m := &Members{Git: g, Links: links, Events: &events.Memory{}}
	want := func(what string, ids ...int64) {
		t.Helper()
		if err := m.endLinks(ctx, []string{"root"}); err != nil {
			t.Fatal(err)
		}
		open, _ := links.OpenLinks(ctx)
		var got []int64
		for _, l := range open {
			got = append(got, l.ID)
		}
		if len(got) != len(ids) {
			t.Fatalf("%s: %v are open, not %v", what, got, ids)
		}
		for i := range ids {
			if got[i] != ids[i] {
				t.Errorf("%s: %v are open, not %v", what, got, ids)
			}
		}
	}
	want("a stranger's, a gone app's and an open app's end", 3, 1)
	env.Write("game", "config", "main", "bob leaves", map[string]string{MembersFile: "admins: [alice]\n"})
	want("bob left", 3)
}
