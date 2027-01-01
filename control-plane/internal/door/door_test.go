package door

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

type world struct {
	d     *Door
	links *events.MemoryLinks
	now   time.Time
	asked int
}

// setup is a door before a login proxy that knows alice's session.
func setup(t *testing.T) *world {
	w := &world{now: time.Now()}
	sso := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.asked++
		if c, err := r.Cookie("_oauth2_proxy"); err == nil && c.Value == "alice" {
			rw.Header().Set("X-Auth-Request-Preferred-Username", "alice")
			rw.Header().Add("Set-Cookie", "_oauth2_proxy=alice; Path=/")
			rw.WriteHeader(202)
			return
		}
		http.Redirect(rw, r, "https://keycloak.garrison.home.test/?for="+r.Header.Get("X-Forwarded-Host"), 302)
	}))
	t.Cleanup(sso.Close)
	u, _ := url.Parse(sso.URL)
	clock := func() time.Time { return w.now }
	w.links = &events.MemoryLinks{Now: clock}
	w.d = &Door{Links: w.links, SSO: u, Key: KeyFrom("pw"), Domain: "home.test", Now: clock}
	w.d.pause = func(_ context.Context, t time.Duration) { w.now = w.now.Add(t) }
	return w
}

func (w *world) link(unit, app string, hosts ...string) (string, int64) {
	token, hash := NewToken()
	id, _ := w.links.MakeLink(context.Background(), events.AppLink{Hash: hash, Unit: unit, App: app, Hosts: hosts, By: "bob", At: w.now, Expires: w.now.Add(7 * 24 * time.Hour)})
	w.now = w.now.Add(fresh)
	return token, id
}

func (w *world) get(host, uri string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-Host", host)
	r.Header.Set("X-Forwarded-Uri", uri)
	r.Header.Set("Accept", "text/html")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.d.ServeHTTP(rec, r)
	return rec.Result()
}

const id = "X-Auth-Request-Preferred-Username"

func TestALinkOpensItsAppAndNothingElse(t *testing.T) {
	w := setup(t)
	token, _ := w.link("game", "web", "game.home.test", "web.game.home.test", "api.game.home.test")
	if r := w.get("game.home.test", "/"); r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "keycloak") {
		t.Fatalf("without a link: %d %v", r.StatusCode, r.Header)
	}
	r := w.get("game.home.test", LinkPath+token)
	if r.StatusCode != 302 || r.Header.Get("Location") != "https://game.home.test/" || len(r.Cookies()) != 1 {
		t.Fatalf("the link: %d %v", r.StatusCode, r.Header)
	}
	c := r.Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || strings.TrimPrefix(c.Domain, ".") != "game.home.test" {
		t.Errorf("the cookie: %+v", c)
	}
	r = w.get("game.home.test", "/", c)
	who := r.Header.Get(id)
	if r.StatusCode != 200 || !strings.HasPrefix(who, GuestPrefix) || r.Header.Get(GuestHeader) == "" {
		t.Fatalf("the app: %d %v", r.StatusCode, r.Header)
	}
	if r := w.get("api.game.home.test:443", "/v1/x", c); r.StatusCode != 200 || r.Header.Get(id) != who {
		t.Errorf("its back end: %d %v", r.StatusCode, r.Header)
	}
	for _, other := range []string{"photos.game.home.test", "todo.home.test", "app.garrison.home.test"} {
		if r := w.get(other, "/", c); r.StatusCode != 302 || r.Header.Get(id) != "" {
			t.Errorf("%s: %d %v", other, r.StatusCode, r.Header)
		}
		if r := w.get(other, LinkPath+token); r.StatusCode != 410 || len(r.Cookies()) != 0 {
			t.Errorf("the link at %s: %d", other, r.StatusCode)
		}
	}
	// A path in the query is no link.
	if r := w.get("game.home.test", "/?x="+LinkPath+token); r.StatusCode != 302 || len(r.Cookies()) != 0 {
		t.Errorf("in the query: %d %v", r.StatusCode, r.Header)
	}
	// Another browser is another guest; this one stays the same.
	if r := w.get("game.home.test", LinkPath+token); w.get("game.home.test", "/", r.Cookies()[0]).Header.Get(id) == who {
		t.Error("two browsers are one guest")
	}
	if r := w.get("game.home.test", LinkPath+token, c); w.get("game.home.test", "/", r.Cookies()[0]).Header.Get(id) != who {
		t.Error("the same browser is another guest")
	}
}

func TestALinkEnds(t *testing.T) {
	for how, end := range map[string]func(w *world, id int64){
		"taken back": func(w *world, id int64) { w.links.EndLink(context.Background(), id); w.now = w.now.Add(fresh) },
		"ran out":    func(w *world, _ int64) { w.now = w.now.Add(8 * 24 * time.Hour) },
	} {
		w := setup(t)
		token, id1 := w.link("game", "web", "game.home.test")
		c := w.get("game.home.test", LinkPath+token).Cookies()[0]
		who := w.get("game.home.test", "/", c).Header.Get(id)
		end(w, id1)
		if r := w.get("game.home.test", LinkPath+token); r.StatusCode != 410 {
			t.Errorf("%s: the link: %d", how, r.StatusCode)
		}
		r := w.get("game.home.test", "/", c)
		if r.StatusCode != 410 || r.Header.Get(id) != "" || len(r.Cookies()) != 1 {
			t.Fatalf("%s: the app: %d %v", how, r.StatusCode, r.Header)
		}
		// Told once; then the sign-in, and a new link finds the same guest.
		told := r.Cookies()[0]
		if r := w.get("game.home.test", "/", told); r.StatusCode != 302 {
			t.Errorf("%s: after being told: %d", how, r.StatusCode)
		}
		again, _ := w.link("game", "web", "game.home.test")
		c = w.get("game.home.test", LinkPath+again, told).Cookies()[0]
		if got := w.get("game.home.test", "/", c).Header.Get(id); got != who || who == "" {
			t.Errorf("%s: with a new link %q, before %q", how, got, who)
		}
	}
}

func TestNobodyMakesTheirOwnGuest(t *testing.T) {
	w := setup(t)
	token, _ := w.link("game", "web", "game.home.test")
	w.link("game", "photos", "photos.game.home.test")
	c := w.get("game.home.test", LinkPath+token).Cookies()[0]
	f := strings.Split(c.Value, ".")
	for what, bad := range map[string]*http.Cookie{
		"another id":    {Name: c.Name, Value: strings.Join(append([]string{"alice"}, f[1:]...), ".")},
		"another app":   {Name: cookiePrefix + "photos", Value: c.Value},
		"another link":  {Name: c.Name, Value: strings.Join([]string{f[0], f[1], "web", "2", f[4], f[5]}, ".")},
		"no signature":  {Name: c.Name, Value: strings.Join(f[:5], ".")},
		"another key's": (&Door{Key: KeyFrom("other"), Domain: "home.test"}).cookie("game.home.test", nil, guest{id: f[0], unit: "game", app: "web", link: 1}),
	} {
		for _, host := range []string{"game.home.test", "photos.game.home.test"} {
			if r := w.get(host, "/", bad); r.StatusCode != 302 || r.Header.Get(id) != "" {
				t.Errorf("%s at %s: %d %v", what, host, r.StatusCode, r.Header)
			}
		}
	}
	w.now = w.now.Add(KeepGuest)
	if _, ok := w.d.read(c); ok {
		t.Error("a cookie holds for ever")
	}
}

func TestPeopleStayThemselves(t *testing.T) {
	w := setup(t)
	alice := &http.Cookie{Name: "_oauth2_proxy", Value: "alice"}
	r := w.get("game.home.test", "/", alice)
	if r.StatusCode != 202 || r.Header.Get(id) != "alice" || len(r.Cookies()) != 1 {
		t.Fatalf("alice: %d %v", r.StatusCode, r.Header)
	}
	token, _ := w.link("game", "web", "game.home.test")
	c := w.get("game.home.test", LinkPath+token, alice).Cookies()[0]
	if r := w.get("game.home.test", "/", c, alice); r.Header.Get(id) != "alice" {
		t.Errorf("alice with a link: %v", r.Header)
	}
	lapsed := &http.Cookie{Name: "_oauth2_proxy_0", Value: "old"}
	if r := w.get("game.home.test", "/", c, lapsed); r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get(id), GuestPrefix) {
		t.Errorf("a lapsed session with a link: %d %v", r.StatusCode, r.Header)
	}
}

func TestADoorThatCannotCheckStaysShut(t *testing.T) {
	w := setup(t)
	token, _ := w.link("game", "web", "game.home.test")
	c := w.get("game.home.test", LinkPath+token).Cookies()[0]
	w.links.Err = errors.New("no database")
	w.now = w.now.Add(fresh)
	for _, uri := range []string{"/", LinkPath + token} {
		if r := w.get("game.home.test", uri, c); r.StatusCode != 503 || r.Header.Get(id) != "" {
			t.Errorf("%s: %d %v", uri, r.StatusCode, r.Header)
		}
	}
	// People need no database.
	if r := w.get("game.home.test", "/", &http.Cookie{Name: "_oauth2_proxy", Value: "alice"}); r.Header.Get(id) != "alice" {
		t.Errorf("alice: %d", r.StatusCode)
	}
	w.d.SSO, _ = url.Parse("http://127.0.0.1:1")
	if r := w.get("game.home.test", "/"); r.StatusCode != 503 {
		t.Errorf("without the login proxy: %d", r.StatusCode)
	}
}

// A player of the agents' tool play is a guest of its unit's apps for a
// quarter of an hour, without a link; nowhere else, and nobody without the key.
func TestAPlayerIsAGuestOfItsUnit(t *testing.T) {
	w := setup(t)
	name, value, player := PlayerCookie(KeyFrom("pw"), "game", w.now)
	c := &http.Cookie{Name: name, Value: value}
	for _, host := range []string{"game.home.test", "web.game.home.test", "api.game.home.test"} {
		if r := w.get(host, "/", c); r.StatusCode != 200 || r.Header.Get(id) != GuestPrefix+player || r.Header.Get(GuestHeader) != NameOf(player) {
			t.Errorf("%s: %d %v", host, r.StatusCode, r.Header)
		}
	}
	if r := w.get("web.shop.home.test", "/", c); r.StatusCode == 200 {
		t.Error("another unit's app let the player in")
	}
	_, forged, _ := PlayerCookie(KeyFrom("other"), "game", w.now)
	if r := w.get("game.home.test", "/", &http.Cookie{Name: name, Value: forged}); r.StatusCode == 200 {
		t.Error("a cookie signed with another key got in")
	}
	w.now = w.now.Add(KeepPlayer)
	if r := w.get("game.home.test", "/", c); r.StatusCode == 200 {
		t.Error("the player got in after its time")
	}
}

// A link to one file passes to that file's address, names it there, and is
// no way into the file browser or anything else.
func TestALinkToOneFile(t *testing.T) {
	w := setup(t)
	token, hash := NewToken()
	id, _ := w.links.MakeLink(context.Background(), events.AppLink{Hash: hash, Unit: "shop", App: "filebrowser", Hosts: []string{"filebrowser.shop.home.test"}, File: "videos/süß & 1.mp4", By: "bob", At: w.now, Expires: w.now.Add(time.Hour)})
	whole, _ := w.link("shop", "filebrowser", "filebrowser.shop.home.test")
	const host = "filebrowser.shop.home.test"
	for _, path := range []string{token, token + "/x.mp4"} {
		r := w.get(host, FilePath+path)
		if name, _ := url.PathUnescape(r.Header.Get(FileHeader)); r.StatusCode != 200 || name != "videos/süß & 1.mp4" || len(r.Cookies()) != 0 || r.Header.Get("X-Auth-Request-Preferred-Username") != "" {
			t.Errorf("%s: %d %v", path, r.StatusCode, r.Header)
		}
	}
	for what, r := range map[string]*http.Response{
		"as a link to the app":     w.get(host, LinkPath+token),
		"a link to the app as one": w.get(host, FilePath+whole),
		"made up":                  w.get(host, FilePath+"AAAA"),
		"at another app":           w.get("web.shop.home.test", FilePath+token),
	} {
		if r.StatusCode != 410 || r.Header.Get(FileHeader) != "" || len(r.Cookies()) != 0 {
			t.Errorf("%s: %d %v", what, r.StatusCode, r.Header)
		}
	}
	if r := w.get(host, "/"); r.StatusCode != 302 {
		t.Errorf("the file browser: %d", r.StatusCode)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-Host", host)
	r.Header.Set("X-Forwarded-Uri", FilePath+token)
	r.Header.Set("X-Forwarded-Method", "POST")
	rec := httptest.NewRecorder()
	if w.d.ServeHTTP(rec, r); rec.Code != 405 {
		t.Errorf("written to: %d", rec.Code)
	}
	w.links.EndLink(context.Background(), id)
	w.now = w.now.Add(fresh)
	if r := w.get(host, FilePath+token); r.StatusCode != 410 {
		t.Errorf("taken back: %d", r.StatusCode)
	}
}

type countLinks struct {
	*events.MemoryLinks
	read atomic.Int64
}

func (c *countLinks) OpenLinks(ctx context.Context) ([]events.AppLink, error) {
	c.read.Add(1)
	return c.MemoryLinks.OpenLinks(ctx)
}

// A link opened the moment it is made works, though the door read the links
// just before; and made-up ones do not have it read them for each.
func TestALinkWorksAtOnce(t *testing.T) {
	w := setup(t)
	const host = "filebrowser.shop.home.test"
	w.get(host, LinkPath+"AAAA") // the links are read, and there are none
	make := func(file string) string {
		token, hash := NewToken()
		w.links.MakeLink(context.Background(), events.AppLink{Hash: hash, Unit: "shop", App: "filebrowser", Hosts: []string{host}, File: file, By: "bob", At: w.now, Expires: w.now.Add(time.Hour)})
		return token
	}
	if r := w.get(host, LinkPath+make("")); r.StatusCode != 302 || len(r.Cookies()) != 1 {
		t.Errorf("the app: %d", r.StatusCode)
	}
	if r := w.get(host, FilePath+make("x.mp4")); r.StatusCode != 200 {
		t.Errorf("the file: %d", r.StatusCode)
	}
	// Made-up ones, many at once, share their reads.
	var wg sync.WaitGroup
	counted := &countLinks{MemoryLinks: w.links}
	w.d = &Door{Links: counted, SSO: w.d.SSO, Key: w.d.Key, Domain: w.d.Domain}
	for range 50 {
		wg.Go(func() {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("X-Forwarded-Host", host)
			r.Header.Set("X-Forwarded-Uri", FilePath+"AAAA")
			rec := httptest.NewRecorder()
			if w.d.ServeHTTP(rec, r); rec.Code != 410 {
				t.Errorf("made up: %d", rec.Code)
			}
		})
	}
	wg.Wait()
	if n := counted.read.Load(); n > 4 {
		t.Errorf("read %d times for 50 made-up links", n)
	}
}
