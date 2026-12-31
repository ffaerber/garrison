package door

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// at is a door with todo's app game at firstdomain.test and the unit lab at
// seconddomain.test.
func at(t *testing.T) *world {
	w := setup(t)
	w.d.Domains = func(context.Context) ([]Own, error) {
		return []Own{{"firstdomain.test", "todo", "game"}, {"seconddomain.test", "lab", ""}}, nil
	}
	return w
}

// home is a visit of the door's own address.
func (w *world) home(address string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest("GET", address, nil)
	r.Header.Set("X-Forwarded-Host", r.Host)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.d.ServeHTTP(rec, r)
	return rec.Result()
}

func named(r *http.Response, name string) *http.Cookie {
	for _, c := range r.Cookies() {
		if c.Name == name && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

var alice = &http.Cookie{Name: "_oauth2_proxy", Value: "alice"}

// round signs alice in at host, as her browser goes: the state it gets
// there, the address it comes back to, and the answer to that.
func (w *world) round(t *testing.T, host, uri string) (*http.Cookie, *url.URL, *http.Response) {
	t.Helper()
	r := w.get(host, uri)
	state := named(r, stateCookie)
	if r.StatusCode != 302 || state == nil || state.Domain != "" || !strings.HasPrefix(r.Header.Get("Location"), "https://door.garrison.home.test"+SigninPath+"?") {
		t.Fatalf("%s without a session: %d %v", host, r.StatusCode, r.Header)
	}
	r2 := w.home(r.Header.Get("Location"), alice)
	back, err := url.Parse(r2.Header.Get("Location"))
	if r2.StatusCode != 302 || err != nil || back.Host != host || back.Path != SigninPath {
		t.Fatalf("at the door: %d %v", r2.StatusCode, r2.Header)
	}
	return state, back, w.get(host, back.RequestURI(), state)
}

func TestSigningInAtAnOwnDomain(t *testing.T) {
	w := at(t)
	_, _, r := w.round(t, "firstdomain.test", "/scores?of=alice")
	c := named(r, "_garrison_door_people")
	if r.StatusCode != 302 || r.Header.Get("Location") != "https://firstdomain.test/scores?of=alice" || c == nil {
		t.Fatalf("back at the app: %d %v", r.StatusCode, r.Header)
	}
	if !c.Secure || !c.HttpOnly || strings.TrimPrefix(c.Domain, ".") != "firstdomain.test" || strings.Contains(c.Value, "alice") {
		t.Errorf("the cookie: %+v", c)
	}
	for _, host := range []string{"firstdomain.test", "scores.firstdomain.test"} {
		r := w.get(host, "/", c)
		if r.StatusCode != 200 || r.Header.Get(id) != "alice" || len(r.Cookies()) != 0 {
			t.Errorf("%s: %d %v", host, r.StatusCode, r.Header)
		}
	}
	// Another own domain is another sign-in, and the installation's own
	// addresses know nothing of this one.
	if r := w.get("seconddomain.test", "/", c); r.StatusCode != 302 || r.Header.Get(id) != "" {
		t.Errorf("at another domain: %d %v", r.StatusCode, r.Header)
	}
	if r := w.get("game.todo.home.test", "/", c); r.StatusCode != 302 || r.Header.Get(id) != "" {
		t.Errorf("at home: %d %v", r.StatusCode, r.Header)
	}
	// Signed out, or taken out of Garrison: the login proxy says so, here too.
	w.d.tickets.sessions[c.Value].cookies = map[string]string{"_oauth2_proxy": "ended"}
	if r := w.get("firstdomain.test", "/", c); r.StatusCode != 302 || r.Header.Get(id) != "" {
		t.Errorf("after the session ended: %d %v", r.StatusCode, r.Header)
	}
}

func TestACodeIsForOneBrowserOnce(t *testing.T) {
	w := at(t)
	state, back, _ := w.round(t, "firstdomain.test", "/")
	in := func(r *http.Response) bool { return named(r, "_garrison_door_people") != nil }
	if in(w.get("firstdomain.test", back.RequestURI(), state)) {
		t.Error("a code works twice")
	}
	code := func() (*http.Cookie, *url.URL) {
		r := w.get("firstdomain.test", "/")
		b, _ := url.Parse(w.home(r.Header.Get("Location"), alice).Header.Get("Location"))
		return named(r, stateCookie), b
	}
	// A link of an attacker's, with their own code, signs nobody in as them.
	_, theirs := code()
	mine, _ := code()
	if in(w.get("firstdomain.test", theirs.RequestURI(), mine)) || in(w.get("firstdomain.test", theirs.RequestURI())) {
		t.Error("another browser's code works")
	}
	s, b := code()
	if in(w.get("seconddomain.test", b.RequestURI(), s)) {
		t.Error("a code works at another address")
	}
	s, b = code()
	w.now = w.now.Add(codeFor)
	if in(w.get("firstdomain.test", b.RequestURI(), s)) {
		t.Error("a code works a minute later")
	}
}

func TestTheDoorSendsNobodyElsewhere(t *testing.T) {
	w := at(t)
	state := random()
	for _, to := range []string{"evil.example", "firstdomain.test.evil.example", "xfirstdomain.test", "home.test", "game.todo.home.test", ""} {
		r := w.home("https://door.garrison.home.test"+SigninPath+"?"+url.Values{"to": {to}, "state": {state}}.Encode(), alice)
		if r.StatusCode != 404 || r.Header.Get("Location") != "" {
			t.Errorf("to %q: %d %v", to, r.StatusCode, r.Header)
		}
	}
	// Who is not signed in goes to the sign-in, which leads back to the door.
	r := w.home("https://door.garrison.home.test" + SigninPath + "?" + url.Values{"to": {"firstdomain.test"}, "state": {state}}.Encode())
	if r.StatusCode != 302 || !strings.HasSuffix(r.Header.Get("Location"), "?for=door.garrison.home.test") {
		t.Errorf("not signed in: %d %v", r.StatusCode, r.Header)
	}
}

func TestACallAtAnOwnDomainIsNotSentRound(t *testing.T) {
	w := at(t)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-Forwarded-Host", "scores.firstdomain.test")
	r.Header.Set("X-Forwarded-Uri", "/v1/scores")
	rec := httptest.NewRecorder()
	w.d.ServeHTTP(rec, r)
	if rec.Code != 401 {
		t.Errorf("%d %v", rec.Code, rec.Header())
	}
	w.d.Domains = func(context.Context) ([]Own, error) { return nil, errors.New("away") }
	if r := w.get("firstdomain.test", "/"); r.StatusCode != 200 && r.StatusCode != 302 {
		t.Errorf("the deployer away for a moment: %d", r.StatusCode)
	}
	fresh := setup(t)
	fresh.d.Domains = w.d.Domains
	if r := fresh.get("firstdomain.test", "/"); r.StatusCode != 503 {
		t.Errorf("with the domains never read: %d", r.StatusCode)
	}
}

// A link made before the app had its domain opens it there too, as the old
// address leads to the new one.
func TestGuestsAtAnOwnDomain(t *testing.T) {
	w := at(t)
	token, _ := w.link("todo", "game", "game.todo.home.test", "scores.todo.home.test")
	r := w.get("firstdomain.test", LinkPath+token)
	if r.StatusCode != 302 || r.Header.Get("Location") != "https://firstdomain.test/" || len(r.Cookies()) != 1 {
		t.Fatalf("the link: %d %v", r.StatusCode, r.Header)
	}
	c := r.Cookies()[0]
	if strings.TrimPrefix(c.Domain, ".") != "firstdomain.test" {
		t.Errorf("the cookie: %+v", c)
	}
	who := w.get("firstdomain.test", "/", c).Header.Get(id)
	if !strings.HasPrefix(who, GuestPrefix) || w.get("scores.firstdomain.test", "/", c).Header.Get(id) != who {
		t.Errorf("the guest is %q", who)
	}
	if r := w.get("seconddomain.test", LinkPath+token); r.StatusCode != 410 {
		t.Errorf("at another unit's domain: %d", r.StatusCode)
	}
	whole, _ := w.link("lab", "web", "web.lab.home.test", "lab.home.test")
	if r := w.get("seconddomain.test", LinkPath+whole); r.StatusCode != 302 {
		t.Errorf("a whole unit's page: %d", r.StatusCode)
	}
	if r := w.get("photos.seconddomain.test", LinkPath+whole); r.StatusCode != 410 {
		t.Errorf("another app of it: %d", r.StatusCode)
	}
}
