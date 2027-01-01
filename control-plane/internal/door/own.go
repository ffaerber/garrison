package door

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/stack"
)

// Signing in at a unit's own domain (docs/domains.md). A browser keeps the
// login proxy's session for the installation's domain and shows it nowhere
// else. So the door sends a visitor of shop.example without a session there
// to its own address, door.garrison.<domain>, where the session is sent
// along (or the login proxy asks for the sign-in), and back with a code
// that works once, at that address and in that browser alone.
//
// What the browser then has at shop.example is a random name for a session
// the door keeps: the login proxy's own, which it is asked about at every
// request, as at the installation's addresses. So a person who is taken out
// of Garrison is out everywhere, and no app is ever sent that session. It
// is kept in memory: after a restart of the door a page goes round once
// more, and nobody types a password again.

const (
	// SigninPath is where the door sends a visitor at its own address, and
	// where they come back to at the app's.
	SigninPath = "/.garrison/signin"

	stateCookie = "_garrison_signin"
	codeFor     = time.Minute
	stateFor    = 10 * time.Minute
	idleFor     = 7 * 24 * time.Hour // as long as the login proxy's session
	mostKept    = 20000              // sessions and codes in memory
	longestPath = 2000
)

// realm is one of the two kinds of accounts, by its login proxy.
type realm struct {
	name    string   // in the door's own addresses and cookies
	sso     *url.URL // the login proxy
	session string   // its session cookie, whole or in parts (_0, _1...)
}

func (d *Door) people() realm { return realm{"people", d.SSO, peopleCookie} }
func (d *Door) public() realm { return realm{"public", d.SSOPublic, "_garrison_public"} }

func (rl realm) ticketCookie() string { return "_garrison_door_" + rl.name }

// Own is a unit's own domain in use: an app's, or without App the unit's.
type Own struct{ Domain, Unit, App string }

// hostOf is the host at the installation's domain that a host at o stands for.
func (o Own) hostOf(host, installation string) string {
	unit := "." + o.Unit + "." + installation
	switch label := strings.TrimSuffix(host, "."+o.Domain); {
	case host != o.Domain:
		return label + unit
	case o.App != "":
		return o.App + unit
	}
	return stack.WebApp + unit
}

// owned are the domains in use, read again every few seconds; what was read
// last while the deployer does not answer.
type owned struct {
	mu   sync.Mutex
	at   time.Time
	list []Own
	ok   bool
}

var errDomains = errors.New("the domains in use are not known")

// ownOf is the unit's own domain host is at; nil at the installation's.
func (d *Door) ownOf(ctx context.Context, host string) (*Own, error) {
	if d.Domains == nil || stack.Within(host, d.Domain) {
		return nil, nil
	}
	d.owned.mu.Lock()
	defer d.owned.mu.Unlock()
	if now := d.now(); d.owned.at.IsZero() || now.Sub(d.owned.at) >= fresh {
		list, err := d.Domains(ctx)
		if err != nil {
			log.Printf("door: the units' domains: %v", err)
		} else {
			d.owned.list, d.owned.ok = list, true
		}
		d.owned.at = now
	}
	if !d.owned.ok {
		return nil, errDomains
	}
	for _, o := range d.owned.list {
		if stack.Within(host, o.Domain) {
			return &o, nil
		}
	}
	return nil, nil
}

// RemoteDomains reads the domains in use from the deployer at base.
func RemoteDomains(base string) func(context.Context) ([]Own, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context) ([]Own, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/domains", nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("the deployer answered %s", resp.Status)
		}
		var list []struct {
			Domain, Unit, App string
			Live              bool
		}
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			return nil, err
		}
		out := []Own{}
		for _, l := range list {
			if l.Live {
				out = append(out, Own{l.Domain, l.Unit, l.App})
			}
		}
		return out, nil
	}
}

// ticket is a session the door keeps for a browser at one own domain; as a
// code, on its way there, it is for one host and one state.
type ticket struct {
	realm   string
	domain  string
	cookies map[string]string // the login proxy's
	used    time.Time
	host    string
	state   string
}

type tickets struct {
	mu       sync.Mutex
	sessions map[string]*ticket
	codes    map[string]*ticket
}

func random() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// keep puts t into m under a new name, and drops what is older than old,
// and the least used beyond the most kept.
func keep(m map[string]*ticket, t *ticket, old time.Duration) string {
	for k, o := range m {
		if t.used.Sub(o.used) >= old {
			delete(m, k)
		}
	}
	for len(m) >= mostKept {
		var last string
		for k, o := range m {
			if last == "" || o.used.Before(m[last].used) {
				last = k
			}
		}
		delete(m, last)
	}
	id := random()
	m[id] = t
	return id
}

// mine are the login proxy's session cookies among cs.
func (rl realm) mine(cs []*http.Cookie) map[string]string {
	out := map[string]string{}
	for _, c := range cs {
		rest, ok := strings.CutPrefix(c.Name, rl.session)
		if ok && (rest == "" || len(rest) == 2 && rest[0] == '_' && rest[1] >= '0' && rest[1] <= '9') {
			out[c.Name] = c.Value
		}
	}
	return out
}

func cookieHeader(m map[string]string) string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// session is the browser's at the own domain o; "" for none.
func (d *Door) session(r *http.Request, rl realm, o Own) (string, map[string]string) {
	c, err := r.Cookie(rl.ticketCookie())
	if err != nil {
		return "", nil
	}
	d.tickets.mu.Lock()
	defer d.tickets.mu.Unlock()
	t := d.tickets.sessions[c.Value]
	if t == nil || t.realm != rl.name || t.domain != o.Domain || d.now().Sub(t.used) >= idleFor {
		return "", nil
	}
	t.used = d.now()
	return c.Value, t.cookies
}

// askAtOwn answers for a visitor at host, an address at the own domain o:
// the login proxy is asked about the session kept for them, and one without
// is sent to sign in, or let in by guest if that is set. may is as in ask.
func (d *Door) askAtOwn(w http.ResponseWriter, r *http.Request, rl realm, o Own, host string, may func(http.Header) bool, guest func()) {
	id, cookies := d.session(r, rl, o)
	if id != "" || r.Header.Get("Authorization") != "" {
		resp, err := d.question(r, rl, host, r.Header.Get("X-Forwarded-Uri"), cookies)
		if err != nil {
			d.unanswered(w, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			d.refreshed(id, rl, resp.Cookies())
			if may != nil && !may(resp.Header) {
				return
			}
			for k, vs := range resp.Header {
				if strings.HasPrefix(k, "X-Auth-Request-") && k != "X-Auth-Request-Access-Token" {
					w.Header()[k] = vs
				}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if resp.StatusCode >= 500 {
			d.unanswered(w, errors.New(resp.Status))
			return
		}
	}
	if guest != nil {
		guest()
		return
	}
	if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		// A call of a page's: it may not be sent round.
		http.Error(w, "sign in first: open the page again", http.StatusUnauthorized)
		return
	}
	state, uri := random(), r.Header.Get("X-Forwarded-Uri")
	if len(uri) > longestPath || !strings.HasPrefix(uri, "/") {
		uri = "/"
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state + "." + base64.RawURLEncoding.EncodeToString([]byte(uri)), Path: SigninPath,
		MaxAge: int(stateFor / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	away(w, "https://"+d.address()+SigninPath+"?"+url.Values{"to": {host}, "as": {rl.name}, "state": {state}}.Encode())
}

// address is the door's own.
func (d *Door) address() string { return "door.garrison." + d.Domain }

// refreshed keeps what the login proxy renewed of a session.
func (d *Door) refreshed(id string, rl realm, cs []*http.Cookie) {
	renewed := rl.mine(cs)
	if id == "" || len(renewed) == 0 {
		return
	}
	for k, v := range renewed {
		if v == "" {
			delete(renewed, k)
		}
	}
	d.tickets.mu.Lock()
	defer d.tickets.mu.Unlock()
	if t := d.tickets.sessions[id]; t != nil && len(renewed) > 0 {
		t.cookies = renewed
	}
}

// atHome answers at the door's own address, where the browser has the login
// proxy's session: a visitor who is signed in goes back to the app with a
// code, any other to the sign-in, which leads here again.
func (d *Door) atHome(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	to, state, rl := strings.ToLower(q.Get("to")), q.Get("state"), d.people()
	if q.Get("as") == "public" {
		rl = d.public()
	}
	if r.URL.Path != SigninPath || r.Method != http.MethodGet || len(state) != len(random()) || rl.sso == nil {
		http.NotFound(w, r)
		return
	}
	// Only to an address in use here: a code, and a person's click, never
	// go to someone else's.
	o, err := d.ownOf(r.Context(), to)
	if err != nil {
		d.unanswered(w, err)
		return
	}
	if o == nil {
		http.Error(w, "no app of this Garrison is at that address", http.StatusNotFound)
		return
	}
	resp, err := d.question(r, rl, d.address(), r.URL.RequestURI(), rl.mine(r.Cookies()))
	if err != nil {
		d.unanswered(w, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		relay(w, resp)
		return
	}
	t := &ticket{realm: rl.name, domain: o.Domain, cookies: rl.mine(r.Cookies()), used: d.now(), host: to, state: state}
	if renewed := rl.mine(resp.Cookies()); len(renewed) > 0 {
		t.cookies = renewed
		for _, c := range resp.Header.Values("Set-Cookie") {
			w.Header().Add("Set-Cookie", c)
		}
	}
	d.tickets.mu.Lock()
	if d.tickets.codes == nil {
		d.tickets.codes, d.tickets.sessions = map[string]*ticket{}, map[string]*ticket{}
	}
	code := keep(d.tickets.codes, t, codeFor)
	d.tickets.mu.Unlock()
	away(w, "https://"+to+SigninPath+"?"+url.Values{"code": {code}, "state": {state}}.Encode())
}

// back takes a visitor's code at the app's own address and keeps their
// session. A code that is not for this browser and address does nothing:
// the page they are sent to starts again.
func (d *Door) back(w http.ResponseWriter, r *http.Request, rl realm, o Own, host, query string) {
	q, _ := url.ParseQuery(query)
	uri := "/"
	state := ""
	if c, err := r.Cookie(stateCookie); err == nil {
		s, p, _ := strings.Cut(c.Value, ".")
		state = s
		if b, err := base64.RawURLEncoding.DecodeString(p); err == nil && strings.HasPrefix(string(b), "/") && !strings.HasPrefix(string(b), SigninPath) {
			uri = string(b)
		}
	}
	d.tickets.mu.Lock()
	t := d.tickets.codes[q.Get("code")]
	delete(d.tickets.codes, q.Get("code"))
	id := ""
	if t != nil && state != "" && t.state == state && q.Get("state") == state && t.host == host && t.realm == rl.name && t.domain == o.Domain && d.now().Sub(t.used) < codeFor {
		t.used, t.host, t.state = d.now(), "", ""
		id = keep(d.tickets.sessions, t, idleFor)
	}
	d.tickets.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: SigninPath, MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	if id != "" {
		http.SetCookie(w, &http.Cookie{Name: rl.ticketCookie(), Value: id, Path: "/", Domain: o.Domain, MaxAge: int(idleFor / time.Second),
			Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	} else {
		uri = "/"
	}
	away(w, "https://"+host+uri)
}

func away(w http.ResponseWriter, to string) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Location", to)
	w.WriteHeader(http.StatusFound)
}
