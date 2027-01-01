package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"garrison/control-plane/internal/secrets"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/chromedp/chromedp/remote"
)

// Browsing: an agent uses a page as a person would, click by click, in the
// gateway's Chrome, signed in with its own account (Tools.signIn). Each
// person and agent has a tab of its own in a browser context of its own,
// kept between calls for a few minutes, so a page can be filled in over
// several calls. Like Shoot, it reaches only the installation's own names.

// BrowseIdle is how long a browsing tab is kept without a call.
const BrowseIdle = 5 * time.Minute

type tab struct {
	web     bool         // the public web's browser, through the proxy
	mu      sync.Mutex   // one action at a time
	in      atomic.Value // SignIn
	ctx     context.Context
	cancel  func()
	last    time.Time
	blocked atomic.Int32
}

type browsing struct {
	mu   sync.Mutex
	tabs map[string]*tab
	web  map[string]bool // whether a key's last page was on the public web
}

// Action is one step of browsing.
type Action struct {
	URL    string // open this page
	Click  int    // click the element with this number
	Type   int    // type Text into the element with this number
	Text   string
	Submit bool // then press Enter
	// Site, for a login's part as Text: it is typed only while the page is
	// on the login's site; Password only into a password field, whose value
	// no page snapshot shows.
	Site     *secrets.Login
	Password bool
}

// Page is what the agent sees of a page.
type Page struct {
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	Text     string    `json:"text"`
	Elements []Element `json:"elements"`
	// Pictures are its pictures and videos, which Text does not tell of: an
	// agent asked whether a photo is on a page took the code's word for it.
	Pictures []Picture `json:"pictures"`
}

// Picture is a picture or video on a page, and how it came out.
type Picture struct {
	Kind  string `json:"kind"` // picture, video, or background
	Src   string `json:"src"`
	Alt   string `json:"alt,omitempty"`
	State string `json:"state"`          // shown, hidden, loading or broken
	Size  string `json:"size,omitempty"` // as shown, e.g. 220x147
}

// Element is a thing on a page to click or type into, numbered.
type Element struct {
	N     int    `json:"n"`
	Tag   string `json:"tag"`
	Type  string `json:"type,omitempty"`
	Label string `json:"label"`
	Value string `json:"value,omitempty"`
	// Options are a list's choices, for type_into with one of them.
	Options []string `json:"options,omitempty"`
}

// choose picks the option of the list %s whose words or value are %q, as a
// person would, and says whether there was one.
const choose = `(() => { const e = document.querySelector(%q); const want = %q.trim().toLowerCase();
  const o = [...e.options].find(o => o.text.trim().toLowerCase() === want || o.value.toLowerCase() === want);
  if (!o) return false;
  e.value = o.value; e.dispatchEvent(new Event('input', {bubbles: true})); e.dispatchEvent(new Event('change', {bubbles: true}));
  return true; })()`

// typeJS is the script that types text into the field sel: focused, its
// value set through its native setter (frameworks watch that one), then
// the events a person's typing fires. It says whether sel is such a field.
func typeJS(sel, text string) string {
	q, _ := json.Marshal(sel)
	t, _ := json.Marshal(text)
	return fmt.Sprintf(`(() => { const e = document.querySelector(%s);
  if (!e || !('value' in e) || e.tagName === 'SELECT') return false;
  e.focus();
  const d = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(e), 'value');
  if (d && d.set) d.set.call(e, %s); else e.value = %s;
  e.dispatchEvent(new Event('input', {bubbles: true}));
  e.dispatchEvent(new Event('change', {bubbles: true}));
  return true; })()`, q, t, t)
}

// isSelect tells whether the element sel is a list to choose from.
func isSelect(ctx context.Context, sel string) bool {
	yes, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](fmt.Sprintf(`(document.querySelector(%q) || {}).tagName === 'SELECT'`, sel)))
	return yes
}

// snapshot numbers the visible links, buttons and fields of the page and
// returns them with its visible text.
const snapshot = `(() => {
  const seen = (e) => { const r = e.getBoundingClientRect(); const s = getComputedStyle(e);
    return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  document.querySelectorAll('[data-hc]').forEach(e => e.removeAttribute('data-hc'));
  const out = []; let n = 0;
  for (const e of document.querySelectorAll('a[href], button, input, select, textarea, [role=button], [role=link], [contenteditable=true]')) {
    if (!seen(e) || e.disabled || (e.type === 'hidden')) continue;
    n++; e.setAttribute('data-hc', String(n));
    let label = (e.getAttribute('aria-label') || e.innerText || e.value || e.placeholder || e.name || e.title || '').trim().replace(/\s+/g, ' ');
    if (!label && e.id) { const l = document.querySelector('label[for="' + e.id + '"]'); if (l) label = l.innerText.trim(); }
    const el = {n, tag: e.tagName.toLowerCase(), label: label.slice(0, 80)};
    if (e.type && e.tagName !== 'BUTTON') el.type = e.type;
    if ((e.tagName === 'INPUT' || e.tagName === 'TEXTAREA') && e.type !== 'password') el.value = String(e.value || '').slice(0, 80);
    if (e.tagName === 'SELECT') { el.value = (e.selectedOptions[0] ? e.selectedOptions[0].text : '').trim().slice(0, 80);
      el.options = [...e.options].slice(0, 30).map(o => o.text.trim().slice(0, 60)); }
    out.push(el);
    if (n >= 150) break;
  }
  const pictures = [];
  const add = (kind, src, alt, state, r) => { if (pictures.length < 40) pictures.push({kind, src: String(src || '').slice(0, 200), alt: String(alt || '').trim().slice(0, 80), state,
    size: state === 'shown' ? Math.round(r.width) + 'x' + Math.round(r.height) : ''}); };
  for (const e of document.querySelectorAll('img, video')) {
    const video = e.tagName === 'VIDEO', src = e.currentSrc || e.src || '';
    const broken = video ? !!e.error : e.complete && !e.naturalWidth, loading = video ? false : !e.complete;
    add(video ? 'video' : 'picture', src.startsWith('data:') ? 'data:…' : src, e.alt || e.title, broken ? 'broken' : loading ? 'loading' : seen(e) ? 'shown' : 'hidden', e.getBoundingClientRect());
  }
  for (const e of [...document.querySelectorAll('body, body *')].slice(0, 2000)) {
    const m = /url\("?(https?:[^")]+)/.exec(getComputedStyle(e).backgroundImage);
    if (m && seen(e)) add('background', m[1], '', 'shown', e.getBoundingClientRect());
  }
  return JSON.stringify({pictures, title: document.title, url: location.href,
    text: (document.body ? document.body.innerText : '').replace(/\n{3,}/g, '\n\n').slice(0, 6000), elements: out});
})()`

// webTab is key's tab in the public web's browser: requests go through the
// internet proxy, which the browser answers as agent; nothing but http and
// https leaves it.
func (b *Browser) webTab(ctx context.Context, key, agent string) (*tab, error) {
	b.browsing.mu.Lock()
	defer b.browsing.mu.Unlock()
	if b.browsing.tabs == nil {
		b.browsing.tabs = map[string]*tab{}
		go b.reap()
	}
	key += "\x00web"
	if t := b.browsing.tabs[key]; t != nil && t.ctx.Err() == nil {
		return t, nil
	}
	devtools, err := devtoolsOf(ctx, b.Web)
	if err != nil {
		return nil, err
	}
	actx, cancelAlloc := remote.NewAllocator(context.Background(), devtools)
	tctx, cancelTab := chromedp.NewContext(actx, chromedp.WithNewBrowserContext())
	t := &tab{web: true, ctx: tctx, cancel: func() { cancelTab(); cancelAlloc() }, last: time.Now()}
	password := BrowserProxyPassword(b.ProxyKey, agent)
	auth := chromedp.Events(tctx, fetch.AuthRequired)
	go func() {
		for e, err := range auth {
			if err != nil {
				return
			}
			// Only the proxy gets the agent's name; a site asking for a
			// password gets none.
			resp := &fetch.AuthChallengeResponse{Response: fetch.AuthChallengeResponseResponseCancelAuth}
			if e.AuthChallenge != nil && e.AuthChallenge.Source == fetch.AuthChallengeSourceProxy {
				resp = &fetch.AuthChallengeResponse{Response: fetch.AuthChallengeResponseResponseProvideCredentials, Username: agent, Password: password}
			}
			go chromedp.Call(tctx, fetch.ContinueWithAuth, fetch.ContinueWithAuthParams{RequestID: e.RequestID, AuthChallengeResponse: resp})
		}
	}()
	intercept(tctx, &t.blocked, func(e *fetch.EventRequestPaused) (fetch.ContinueRequestParams, bool) {
		if u, err := url.Parse(e.Request.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return fetch.ContinueRequestParams{}, false
		}
		return fetch.ContinueRequestParams{RequestID: e.RequestID}, true
	})
	if err := chromedp.Do(tctx, enableFetch(true), chromedp.EmulateViewport(1280, 900)); err != nil {
		t.cancel()
		return nil, fmt.Errorf("browser: %w", err)
	}
	b.browsing.tabs[key] = t
	return t, nil
}

func (b *Browser) tab(ctx context.Context, key string, in SignIn) (*tab, error) {
	b.browsing.mu.Lock()
	defer b.browsing.mu.Unlock()
	if b.browsing.tabs == nil {
		b.browsing.tabs = map[string]*tab{}
		go b.reap()
	}
	if t := b.browsing.tabs[key]; t != nil && t.ctx.Err() == nil {
		t.in.Store(in)
		return t, nil
	}
	devtools, err := b.devtools(ctx)
	if err != nil {
		return nil, err
	}
	actx, cancelAlloc := remote.NewAllocator(context.Background(), devtools)
	tctx, cancelTab := chromedp.NewContext(actx, chromedp.WithNewBrowserContext())
	t := &tab{ctx: tctx, cancel: func() { cancelTab(); cancelAlloc() }, last: time.Now()}
	t.in.Store(in)
	intercept(tctx, &t.blocked, func(e *fetch.EventRequestPaused) (fetch.ContinueRequestParams, bool) {
		if !b.Allowed(e.Request.URL) {
			return fetch.ContinueRequestParams{}, false
		}
		return b.continueAs(e, t.in.Load().(SignIn)), true
	})
	if err := chromedp.Do(tctx, enableFetch(false), chromedp.EmulateViewport(1280, 900)); err != nil {
		t.cancel()
		return nil, fmt.Errorf("browser: %w", err)
	}
	b.browsing.tabs[key] = t
	return t, nil
}

// reap closes tabs nobody used for BrowseIdle.
func (b *Browser) reap() {
	for range time.Tick(time.Minute) {
		b.browsing.mu.Lock()
		for k, t := range b.browsing.tabs {
			if t.mu.TryLock() {
				if time.Since(t.last) > BrowseIdle || t.ctx.Err() != nil {
					t.cancel()
					delete(b.browsing.tabs, k)
				}
				t.mu.Unlock()
			}
		}
		b.browsing.mu.Unlock()
	}
}

// Browse does one action in the tab of key and returns the page as it is
// then: on the installation's own pages as signIn
// says, on the public web as agent, anonymous, through the internet proxy.
// Without a url, it acts where key's last page was.
func (b *Browser) Browse(ctx context.Context, key, agent string, signIn func() (SignIn, error), a Action) (p Page, err error) {
	b.browsing.mu.Lock()
	web := b.browsing.web[key]
	b.browsing.mu.Unlock()
	switch {
	case a.URL == "":
	case b.Allowed(a.URL):
		web = false
	case b.Public(a.URL) && b.Web != "" && agent != "":
		web = true
	case b.Web == "" || agent == "":
		return Page{}, fmt.Errorf("%w: only pages at https://<name>.%s can be opened here", ErrInvalid, b.Domain)
	default:
		return Page{}, fmt.Errorf("%w: %q is not a web page to open (http or https, no user or password in it)", ErrInvalid, a.URL)
	}
	var t *tab
	if web {
		t, err = b.webTab(ctx, key, agent)
	} else {
		var in SignIn
		if in, err = signIn(); err != nil {
			return Page{}, err
		}
		t, err = b.tab(ctx, key, in)
	}
	if err != nil {
		return Page{}, err
	}
	b.browsing.mu.Lock()
	if b.browsing.web == nil {
		b.browsing.web = map[string]bool{}
	}
	b.browsing.web[key] = web
	b.browsing.mu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = time.Now()
	actx, cancel := context.WithTimeout(t.ctx, 45*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel) // the caller gave up
	defer stop()
	sel := func(n int) string { return fmt.Sprintf(`[data-hc="%d"]`, n) }
	var steps []chromedp.Action[chromedp.Void]
	switch {
	case a.URL != "":
		steps = append(steps, chromedp.Navigate(a.URL))
	case a.Click > 0:
		steps = append(steps, chromedp.Click(chromedp.CSS(sel(a.Click)), chromedp.AtLeast(0)))
	case a.Type > 0 && isSelect(actx, sel(a.Type)):
		// A list: the option whose words or value are the text.
		var ok bool
		steps = append(steps, into(chromedp.Evaluate[bool](fmt.Sprintf(choose, sel(a.Type), a.Text)), &ok))
		defer func() {
			if !ok && err == nil {
				err = fmt.Errorf("%w: the list %d has no option %q; read the page for its options", ErrInvalid, a.Type, a.Text)
			}
		}()
	case a.Type > 0:
		// The value as the page's own code sees one typed: through the
		// field's native setter, with input and change events. chromedp's
		// SetValue and SendKeys fail on this Chrome ("could not set value
		// on node"); Enter then goes to the focused field as a key press.
		var typed bool
		steps = append(steps, into(chromedp.Evaluate[bool](typeJS(sel(a.Type), a.Text)), &typed))
		if a.Submit {
			steps = append(steps, chromedp.KeyEvent(kb.Enter))
		}
		defer func() {
			if !typed && err == nil {
				err = fmt.Errorf("%w: element %d takes no text; read the page for its fields", ErrInvalid, a.Type)
			}
		}()
	}
	if a.Site != nil {
		// A login goes only into its own site, and a password only into a
		// password field, so that no page can have it typed where it is
		// shown, sent elsewhere or read back.
		var where, kind string
		if err := chromedp.Do(actx, into(chromedp.Evaluate[string](`location.href`), &where),
			into(chromedp.Evaluate[string](fmt.Sprintf(`((document.querySelector('[data-hc="%d"]') || {}).type || '')`, a.Type)), &kind)); err != nil {
			return Page{}, fmt.Errorf("browser: %w", err)
		}
		if !a.Site.For(where) {
			return Page{}, refused{fmt.Sprintf("the login is for %s, and this page is at %s: it is typed only on its own site", a.Site.Site, where)}
		}
		if a.Password && kind != "password" {
			return Page{}, refused{fmt.Sprintf("element %d is not a password field (%q): a password goes only into one", a.Type, kind)}
		}
	}
	if a.Click > 0 || a.Type > 0 {
		// The numbers are those of the last look at the page.
		n := a.Click + a.Type
		if exists, err := chromedp.Run(actx, chromedp.Evaluate[bool](fmt.Sprintf(`!!document.querySelector('[data-hc="%d"]')`, n))); err != nil || !exists {
			return Page{}, fmt.Errorf("%w: there is no element %d on the page now; read the page again for the current numbers", ErrInvalid, n)
		}
	}
	steps = append(steps, chromedp.Sleep(time.Second)) // let the page react
	var raw string
	steps = append(steps, into(chromedp.Evaluate[string](snapshot), &raw))
	if err := chromedp.Do(actx, steps...); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Page{}, errors.New("browser: the page did not answer within 45 seconds")
		}
		return Page{}, fmt.Errorf("browser: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Page{}, fmt.Errorf("browser: %w", err)
	}
	if u, err := url.Parse(p.URL); err == nil {
		switch strings.ToLower(u.Hostname()) {
		case "keycloak.garrison." + b.Domain, "sso.garrison." + b.Domain:
			return p, fmt.Errorf("the page asked to sign in (at %s): the sign-in did not reach it", p.URL)
		}
	}
	return p, nil
}

// String is the page as the agent reads it.
func (p Page) String() string {
	var s strings.Builder
	fmt.Fprintf(&s, "Page: %s\nAt: %s\n\n%s\n\n", p.Title, p.URL, strings.TrimSpace(p.Text))
	if len(p.Pictures) == 0 {
		s.WriteString("Pictures on the page: none.\n\n")
	} else {
		s.WriteString("Pictures on the page (what is not listed is not on it):\n")
		for _, x := range p.Pictures {
			fmt.Fprintf(&s, "- %s %s", x.Kind, x.Src)
			if x.Alt != "" {
				fmt.Fprintf(&s, " %q", x.Alt)
			}
			switch x.State {
			case "shown":
				fmt.Fprintf(&s, ", shown %s", x.Size)
			case "broken":
				s.WriteString(", BROKEN: it did not load, people see none")
			case "loading":
				s.WriteString(", not loaded yet")
			default:
				s.WriteString(", hidden")
			}
			s.WriteString("\n")
		}
		s.WriteString("\n")
	}
	s.WriteString("Elements (use their numbers to click or type):\n")
	for _, e := range p.Elements {
		fmt.Fprintf(&s, "[%d] %s", e.N, e.Tag)
		if e.Type != "" {
			fmt.Fprintf(&s, " (%s)", e.Type)
		}
		fmt.Fprintf(&s, " %q", e.Label)
		if e.Value != "" {
			fmt.Fprintf(&s, " value=%q", e.Value)
		}
		if len(e.Options) > 0 {
			fmt.Fprintf(&s, " options=%q", e.Options)
		}
		s.WriteString("\n")
	}
	return s.String()
}
