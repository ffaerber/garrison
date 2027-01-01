package door

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/gitserver"
)

// unitGet asks the door as Traefik does for an app for its unit's people.
func (w *world) unitGet(host, uri string, headers map[string]string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest("GET", UnitPath, nil)
	r.Header.Set("X-Forwarded-Host", host)
	r.Header.Set("X-Forwarded-Uri", uri)
	r.Header.Set("Accept", "text/html")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.d.ServeHTTP(rec, r)
	return rec.Result()
}

func TestAnAppForItsUnitsPeople(t *testing.T) {
	w := setup(t)
	var err error
	w.d.People = func(_ context.Context, unit, name string) (bool, error) {
		return unit == "todo" && name == "alice", err
	}
	alice := &http.Cookie{Name: "_oauth2_proxy", Value: "alice"}
	for _, host := range []string{"todo.home.test", "web.todo.home.test", "dev-web.todo.home.test", "api.todo.home.test"} {
		if r := w.unitGet(host, "/", nil, alice); r.StatusCode != 202 || r.Header.Get(id) != "alice" {
			t.Errorf("%s: %d %v", host, r.StatusCode, r.Header)
		}
	}
	for _, host := range []string{"shop.home.test", "todo.shop.home.test", "nottodo.home.test", "home.test", "todo.elsewhere.org"} {
		r := w.unitGet(host, "/", nil, alice)
		if r.StatusCode == 202 || r.Header.Get(id) != "" {
			t.Errorf("%s lets alice in: %d %v", host, r.StatusCode, r.Header)
		}
	}
	r := w.unitGet("shop.home.test", "/", nil, alice)
	if body, _ := io.ReadAll(r.Body); r.StatusCode != 403 || !strings.Contains(string(body), "people of shop") || len(r.Cookies()) != 1 {
		t.Errorf("someone else's: %d %s, her session %v", r.StatusCode, body, r.Cookies())
	}
	if r := w.get("shop.home.test", "/", alice); r.StatusCode != 202 {
		t.Errorf("an app for everyone with an account: %d", r.StatusCode)
	}
	if r := w.unitGet("todo.home.test", "/", nil); r.StatusCode != 302 {
		t.Errorf("without a session: %d", r.StatusCode)
	}
	// A name of the visitor's own is none.
	if r := w.unitGet("todo.home.test", "/", map[string]string{id: "alice"}); r.StatusCode != 302 {
		t.Errorf("a made-up name: %d", r.StatusCode)
	}
	err = errors.New("no answer")
	if r := w.unitGet("todo.home.test", "/", nil, alice); r.StatusCode != 503 {
		t.Errorf("when nobody can tell: %d", r.StatusCode)
	}
	w.d.People = nil
	if r := w.unitGet("todo.home.test", "/", nil, alice); r.StatusCode != 503 {
		t.Errorf("without a way to tell: %d", r.StatusCode)
	}
}

func TestALinkOpensAUnitsApp(t *testing.T) {
	w := setup(t)
	w.d.People = func(context.Context, string, string) (bool, error) { return false, nil }
	alice := &http.Cookie{Name: "_oauth2_proxy", Value: "alice"}
	token, n := w.link("shop", "web", "shop.home.test")
	r := w.unitGet("shop.home.test", LinkPath+token, nil)
	if r.StatusCode != 302 || len(r.Cookies()) != 1 {
		t.Fatalf("the link: %d %v", r.StatusCode, r.Header)
	}
	guest := r.Cookies()[0]
	if r := w.unitGet("shop.home.test", "/", nil, guest); r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get(id), GuestPrefix) {
		t.Errorf("a guest: %d %v", r.StatusCode, r.Header)
	}
	// Someone with an account, who is not of the unit, comes as themselves.
	if r := w.unitGet("shop.home.test", "/", nil, guest, alice); r.StatusCode != 202 || r.Header.Get(id) != "alice" {
		t.Errorf("alice with the link: %d %v", r.StatusCode, r.Header)
	}
	w.links.EndLink(context.Background(), n)
	w.now = w.now.Add(fresh)
	if r := w.unitGet("shop.home.test", "/", nil, guest, alice); r.StatusCode != 403 {
		t.Errorf("once it ended: %d", r.StatusCode)
	}
}

func TestThePassOfTheAgentsBrowser(t *testing.T) {
	w := setup(t)
	w.d.People = func(context.Context, string, string) (bool, error) { return false, nil }
	alice := &http.Cookie{Name: "_oauth2_proxy", Value: "alice"} // stands for the agent's account
	pass := Pass(w.d.Key, "todo", w.now)
	with := func(p string) map[string]string { return map[string]string{PassHeader: p} }
	if r := w.unitGet("api.todo.home.test", "/", with(pass), alice); r.StatusCode != 202 {
		t.Errorf("the pass: %d", r.StatusCode)
	}
	if r := w.unitGet("todo.home.test", "/", with(pass)); r.StatusCode != 302 {
		t.Errorf("a pass is no sign-in: %d", r.StatusCode)
	}
	if r := w.unitGet("shop.home.test", "/", with(pass), alice); r.StatusCode != 403 {
		t.Errorf("at another unit: %d", r.StatusCode)
	}
	for _, p := range []string{"", "todo", "todo.99999999999.x", "..", strings.Replace(pass, "todo", "shop", 1), Pass([]byte("other"), "todo", w.now)} {
		if r := w.unitGet("todo.home.test", "/", with(p), alice); r.StatusCode != 403 {
			t.Errorf("%q: %d", p, r.StatusCode)
		}
	}
	w.now = w.now.Add(KeepPass + time.Second)
	if r := w.unitGet("todo.home.test", "/", with(pass), alice); r.StatusCode != 403 {
		t.Errorf("an old one: %d", r.StatusCode)
	}
}

func TestWhoIsInAUnitByTheGitServer(t *testing.T) {
	admins, down, asked := []string{"Alice"}, false, 0
	git := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		say := func(v any) { json.NewEncoder(w).Encode(v) }
		switch {
		case down:
			http.Error(w, "down", http.StatusBadGateway)
		case strings.HasSuffix(r.URL.Path, "/units/todo"):
			say(gitserver.Unit{Name: "todo", Admins: admins, Members: []string{"bob"}})
		case strings.HasSuffix(r.URL.Path, "/accounts/root"):
			say(gitserver.Account{Name: "root", Root: true})
		case strings.HasSuffix(r.URL.Path, "/accounts/gone"):
			say(gitserver.Account{Name: "gone", Root: true, Locked: true})
		case strings.HasSuffix(r.URL.Path, "/accounts/carol"), strings.HasSuffix(r.URL.Path, "/accounts/alice"):
			say(gitserver.Account{Name: "carol"})
		default:
			w.WriteHeader(http.StatusNotFound)
			say(map[string]string{"error": "no such thing"})
		}
	}))
	defer git.Close()
	now := time.Now()
	in := UnitPeople(&gitserver.Client{URL: git.URL}, func() time.Time { return now })
	is := func(unit, name string, want bool) {
		t.Helper()
		if got, err := in(context.Background(), unit, name); err != nil || got != want {
			t.Errorf("%s in %s: %v %v", name, unit, got, err)
		}
	}
	is("todo", "alice", true)
	is("todo", "bob", true)
	is("todo", "carol", false)
	is("todo", "root", true)
	is("todo", "gone", false)
	is("todo", "nobody", false)
	is("nothing", "carol", false)
	before := asked
	is("todo", "alice", true)
	if asked != before {
		t.Error("asked again at once")
	}
	down = true
	now = now.Add(time.Hour)
	is("todo", "alice", true) // as it was last
	is("todo", "carol", false)
	if ok, err := in(context.Background(), "new", "alice"); ok || err == nil {
		t.Errorf("a unit never read: %v %v", ok, err)
	}
	down, admins = false, nil
	is("todo", "alice", false) // taken out
}
