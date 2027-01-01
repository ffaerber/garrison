package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"garrison/control-plane/internal/door"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/chromedp/chromedp/remote"
)

// Playing: an agent tries an app with several people at once, as friends
// who got a link would use it (docs/play.md). Each player has a browser
// context of their own in the gateway's Chrome, with an identity of their
// own: a guest (door.PlayerCookie), whom the sign-in in front of the unit's
// private apps lets in. One call opens the page for each and goes through a
// list of steps; the answer says of each step whether it worked, what
// changed on whose screen and after how long, and the screens are recorded
// side by side (playfilm.go).

const (
	maxPlayers  = 4
	maxSteps    = 60
	playFor     = 50 * time.Second // the steps; the agents' tool calls end after two minutes
	playInAll   = 105 * time.Second
	seesWithin  = 1000 * time.Millisecond
	settle      = 400 * time.Millisecond // before a look at what a step changed
	longestStep = 10 * time.Second
)

// PlayStep is one step of playing: a player does or sees one thing.
type PlayStep struct {
	Player   string `json:"player"`
	Click    string `json:"click"`     // the words on the element, or a CSS selector
	TypeInto string `json:"type_into"` // the field's label, or a CSS selector
	Nth      int    `json:"nth"`       // which of several with these words, from 1
	Text     string `json:"text"`
	Submit   bool   `json:"submit"`
	ClickAt  []int  `json:"click_at"` // x, y in the window, for a page that draws itself
	Press    string `json:"press"`    // a key
	HoldMS   int    `json:"hold_ms"`
	Sees     string `json:"sees"`
	Gone     bool   `json:"gone"` // sees: no longer
	WithinMS int    `json:"within_ms"`
	Leave    bool   `json:"leave"`
	Return   bool   `json:"return"`
	WaitMS   int    `json:"wait_ms"`
	Together bool   `json:"together"` // at the same moment as the step before
}

// what the step does, as told in the report and under the film.
func (s PlayStep) what() string {
	nth := ""
	if s.Nth > 1 {
		nth = fmt.Sprintf(" (number %d)", s.Nth)
	}
	switch {
	case s.Click != "":
		return fmt.Sprintf("clicks %q%s", s.Click, nth)
	case s.TypeInto != "":
		return fmt.Sprintf("types %q into %q%s", s.Text, s.TypeInto, nth)
	case len(s.ClickAt) > 0:
		return fmt.Sprintf("clicks at %d,%d", s.ClickAt[0], s.ClickAt[1])
	case s.Press != "" && s.HoldMS > 0:
		return fmt.Sprintf("holds %s for %d ms", s.Press, s.HoldMS)
	case s.Press != "":
		return "presses " + s.Press
	case s.Sees != "" && s.Gone:
		return fmt.Sprintf("no longer sees %q", s.Sees)
	case s.Sees != "":
		return fmt.Sprintf("sees %q", s.Sees)
	case s.Leave:
		return "closes the page"
	case s.Return:
		return "opens the page again"
	}
	return fmt.Sprintf("waits %d ms", s.WaitMS)
}

// checkPlay says what is wrong with players and steps before anything runs.
func checkPlay(players []string, steps []PlayStep) error {
	bad := func(f string, a ...any) error { return fmt.Errorf("%w: "+f, append([]any{ErrInvalid}, a...)...) }
	if len(players) < 1 || len(players) > maxPlayers {
		return bad("play takes 1 to %d players", maxPlayers)
	}
	for i, p := range players {
		if strings.TrimSpace(p) == "" || len(p) > 20 || slices.Contains(players[:i], p) {
			return bad("each player needs a short name of their own")
		}
	}
	if len(steps) > maxSteps {
		return bad("at most %d steps in one call", maxSteps)
	}
	for i, s := range steps {
		n := 0
		for _, set := range []bool{s.Click != "", s.TypeInto != "", len(s.ClickAt) > 0, s.Press != "", s.Sees != "", s.Leave, s.Return, s.WaitMS > 0} {
			if set {
				n++
			}
		}
		_, known := playKey(s.Press)
		switch {
		case n != 1:
			return bad("step %d must do one thing: click, type_into, click_at, press, sees, leave, return or wait_ms", i+1)
		case s.WaitMS == 0 && !slices.Contains(players, s.Player):
			return bad("step %d names the player %q, who is none of %s", i+1, s.Player, strings.Join(players, ", "))
		case len(s.ClickAt) > 0 && len(s.ClickAt) != 2:
			return bad("step %d: click_at is [x, y]", i+1)
		case s.Press != "" && !known:
			return bad("step %d: %q is no key; one character, or one of %s", i+1, s.Press, strings.Join(keyNames, ", "))
		case time.Duration(max(s.WaitMS, s.HoldMS, s.WithinMS))*time.Millisecond > longestStep:
			return bad("step %d takes longer than %s", i+1, longestStep)
		}
	}
	return nil
}

var (
	keyNames = []string{"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Enter", "Space", "Escape", "Tab", "Backspace"}
	keyCodes = []string{kb.ArrowUp, kb.ArrowDown, kb.ArrowLeft, kb.ArrowRight, kb.Enter, " ", kb.Escape, kb.Tab, kb.Backspace}
)

// playKey is the key named so, as kb writes it.
func playKey(name string) (rune, bool) {
	if i := slices.Index(keyNames, name); i >= 0 {
		return []rune(keyCodes[i])[0], true
	}
	r := []rune(name)
	return append(r, 0)[0], len(r) == 1
}

// player is one of those playing.
type player struct {
	name string
	ctx  context.Context
	away bool

	mu     sync.Mutex
	frames []frame
	errs   []string // of the page's scripts
	text   string   // the page's, when last looked at
}

// frame is a player's screen from at on: a JPEG, base64.
type frame struct {
	at   time.Duration
	jpeg string
}

// changedSince is when the player's screen first changed after at.
func (p *player) changedSince(at time.Duration) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.frames {
		if f.at > at {
			return f.at - at, true
		}
	}
	return 0, false
}

// Played is what came of playing.
type Played struct {
	Report string
	Failed int
	Film   []byte // WebM; nil if there is none
	NoFilm error  // why
}

// playJS are the page's part of a step. find gives the middle of the element
// with these words that a person would click, or into which they would type;
// says is what the page shows, its fields' values included.
const playJS = `
const shown = (e) => { const r = e.getBoundingClientRect(), s = getComputedStyle(e); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
const flat = (t) => String(t || '').trim().replace(/\s+/g, ' ').toLowerCase();
const words = (e) => { const l = e.id && document.querySelector('label[for="' + CSS.escape(e.id) + '"]');
  return [e.getAttribute('aria-label'), 'value' in e && /^(button|submit|reset)$/.test(e.type) ? e.value : '', /^(INPUT|TEXTAREA|SELECT)$/.test(e.tagName) ? '' : e.innerText,
    e.placeholder, l && l.innerText, e.closest('label') && e.closest('label').innerText, e.name, e.title, e.alt].map(flat).filter(Boolean); };
const find = (want, field, nth) => {
  let list = [];
  if (/^[#.\[]/.test(want)) { try { list = [...document.querySelectorAll(want)].filter(shown); } catch { } }
  if (!list.length) {
    const w = flat(want), all = [...document.querySelectorAll(field ? 'input, textarea, select, [contenteditable=true]' : 'a[href], button, input, select, textarea, summary, label, [role], [onclick], [tabindex]')].filter(shown);
    for (const ok of [x => x === w, x => x.startsWith(w), x => x.includes(w)]) { list = all.filter(e => words(e).some(ok)); if (list.length) break; }
    if (!list.length && !field) list = [...document.querySelectorAll('body *')].filter(e => shown(e) && flat(e.innerText) === w && ![...e.children].some(c => flat(c.innerText) === w));
  }
  return list[nth - 1];
};
const says = () => (document.body ? document.body.innerText : '') + '\n' + [...document.querySelectorAll('input:not([type=password]), textarea')].filter(shown).map(e => e.value).join('\n');
`

type spot struct {
	Found    bool
	X, Y     float64
	Covered  string
	Disabled bool
}

// find is where the element with these words is, scrolled into view.
func (p *player) find(ctx context.Context, want string, field bool, nth int) (spot, error) {
	w, _ := json.Marshal(want)
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`(() => { %s
  const e = find(%s, %t, %d); if (!e) return '{}';
  e.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  const r = e.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2, top = document.elementFromPoint(x, y);
  document.querySelectorAll('[data-play]').forEach(o => o.removeAttribute('data-play')); e.setAttribute('data-play', '1');
  const covered = top && !e.contains(top) && !top.contains(e) && !(top.closest('label') && top.closest('label').control === e);
  return JSON.stringify({Found: true, X: x, Y: y, Disabled: !!e.disabled, Covered: covered ? (flat(top.innerText).slice(0, 40) || top.tagName.toLowerCase()) : ''}); })()`, playJS, w, field, max(nth, 1))))
	var s spot
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	}
	return s, err
}

// notDone is a step that did not work, as opposed to a browser that broke.
type notDone struct{ msg string }

func (e notDone) Error() string { return e.msg }

// do goes through one step; since is when the last thing was done, from
// which what is seen is timed.
func (p *player) do(ctx context.Context, s PlayStep, home string, since time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, longestStep+5*time.Second)
	defer cancel()
	if p.away && !s.Return {
		return "", notDone{p.name + " has closed the page; return opens it again"}
	}
	place := func(want string, field bool) (spot, error) {
		at, err := p.find(ctx, want, field, s.Nth)
		switch {
		case err != nil:
			return at, err
		case !at.Found:
			return at, notDone{fmt.Sprintf("nothing like that is on %s's screen", p.name)}
		case at.Disabled:
			return at, notDone{"it is disabled"}
		case at.Covered != "":
			return at, notDone{fmt.Sprintf("%q lies over it", at.Covered)}
		}
		return at, nil
	}
	switch {
	case s.Click != "":
		at, err := place(s.Click, false)
		if err != nil {
			return "", err
		}
		return "", chromedp.Do(ctx, chromedp.MouseClickXY(at.X, at.Y))
	case len(s.ClickAt) == 2:
		return "", chromedp.Do(ctx, chromedp.MouseClickXY(float64(s.ClickAt[0]), float64(s.ClickAt[1])))
	case s.TypeInto != "":
		if _, err := place(s.TypeInto, true); err != nil {
			return "", err
		}
		script := typeJS("[data-play]", s.Text)
		if isSelect(ctx, "[data-play]") {
			script = fmt.Sprintf(choose, "[data-play]", s.Text)
		}
		if ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](script)); err != nil || !ok {
			return "", errors.Join(err, notDone{"it does not take that"})
		}
		if s.Submit {
			return "", chromedp.Do(ctx, chromedp.KeyEvent(kb.Enter))
		}
		return "", nil
	case s.Press != "":
		key, _ := playKey(s.Press)
		events := kb.Encode(key)
		for i, e := range events {
			if i == len(events)-1 && s.HoldMS > 0 {
				time.Sleep(time.Duration(s.HoldMS) * time.Millisecond)
			}
			if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, *e); err != nil {
				return "", err
			}
		}
		return "", nil
	case s.Sees != "":
		return p.sees(ctx, s, since)
	case s.Leave:
		// As a closed tab: the app loses the connection, the browser keeps
		// its cookies and what the app stored, but not the tab's own.
		p.away = true
		chromedp.Run(ctx, chromedp.Evaluate[bool](`(sessionStorage.clear(), true)`))
		return "", chromedp.Do(ctx, chromedp.Navigate("about:blank"))
	case s.Return:
		p.away = false
		return "", chromedp.Do(ctx, chromedp.Navigate(home))
	}
	time.Sleep(time.Duration(s.WaitMS) * time.Millisecond)
	return "", nil
}

// sees waits until the page shows the text, or no longer does.
func (p *player) sees(ctx context.Context, s PlayStep, since time.Time) (string, error) {
	within := time.Duration(s.WithinMS) * time.Millisecond
	if within == 0 {
		within = seesWithin
	}
	p.mu.Lock()
	before := strings.Contains(flat(p.text), flat(s.Sees)) != s.Gone && p.text != ""
	p.mu.Unlock()
	// A page that loads just now has no script to ask yet: asked again.
	w, _ := json.Marshal(s.Sees)
	script := fmt.Sprintf(`(() => { %s return flat(says()).includes(flat(%s)); })()`, playJS, w)
	for {
		there, err := chromedp.Run(ctx, chromedp.Evaluate[bool](script))
		took := time.Since(since)
		if err == nil && there != s.Gone {
			if before {
				return "as before the step", nil
			}
			return fmt.Sprintf("after %d ms", took.Milliseconds()), nil
		}
		if took > within {
			return "", notDone{fmt.Sprintf("not within %d ms", within.Milliseconds())}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func flat(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// look reads the player's page and answers the lines that are new on it.
func (p *player) look(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	now, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => { `+playJS+` return says().slice(0, 20000); })()`))
	if err != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := newLines(p.text, now)
	p.text = now
	return out
}

// newLines are the lines of now that before has not, or has fewer of.
func newLines(before, now string) []string {
	had := map[string]int{}
	for l := range strings.Lines(before) {
		had[strings.TrimSpace(l)]++
	}
	var out []string
	for l := range strings.Lines(now) {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if had[l]--; had[l] < 0 {
			out = append(out, l)
		}
	}
	return out
}

// moment is what the film says from at on.
type moment struct {
	at   time.Duration
	says string
}

// Play opens home for each of the players, goes through the steps, and
// films it. unit is whose app it is if it is behind the sign-in: the players
// are then guests of it; "": the page is open to everyone.
func (b *Browser) Play(ctx context.Context, home, unit string, players []string, steps []PlayStep, width, height int) (Played, error) {
	if err := checkPlay(players, steps); err != nil {
		return Played{}, err
	}
	if !b.Allowed(home) {
		return Played{}, fmt.Errorf("%w: only pages at https://<name>.%s can be played", ErrInvalid, b.Domain)
	}
	ctx, cancel := context.WithTimeout(ctx, playInAll)
	defer cancel()
	devtools, err := b.devtools(ctx)
	if err != nil {
		return Played{}, err
	}
	actx, cancelAlloc := remote.NewAllocator(ctx, devtools)
	defer cancelAlloc()
	began := time.Now()
	in := make([]*player, len(players))
	for i, name := range players {
		p := &player{name: name}
		tctx, cancelTab := chromedp.NewContext(actx, chromedp.WithNewBrowserContext())
		defer cancelTab()
		p.ctx = tctx
		if err := b.seat(p, unit, width, height, began); err != nil {
			return Played{}, fmt.Errorf("browser: %w", err)
		}
		in[i] = p
	}
	each := func(f func(p *player) error) error {
		errs := make([]error, len(in))
		var wg sync.WaitGroup
		for i, p := range in {
			wg.Go(func() { errs[i] = f(p) })
		}
		wg.Wait()
		return errors.Join(errs...)
	}
	if err := each(func(p *player) error {
		c, cancel := context.WithTimeout(p.ctx, 30*time.Second)
		defer cancel()
		if err := chromedp.Do(c, chromedp.Navigate(home), chromedp.Sleep(time.Second)); err != nil {
			return fmt.Errorf("browser: the page did not open for %s: %w", p.name, err)
		}
		where, err := chromedp.Run(c, chromedp.Location())
		if u, e := url.Parse(where); err == nil && e == nil && slices.Contains([]string{"keycloak.garrison." + b.Domain, "sso.garrison." + b.Domain}, strings.ToLower(u.Hostname())) {
			return fmt.Errorf("%s asked %s to sign in (at %s): play tries apps that let guests in, which one with a sign-in page of its own does not", home, p.name, where)
		}
		p.look(p.ctx)
		return err
	}); err != nil {
		return Played{}, err
	}

	var r strings.Builder
	var out Played
	told := []moment{{0, strings.Join(players, " and ") + " open the page"}}
	since := time.Now()
	end := time.Now().Add(playFor)
	for i := 0; i < len(steps); {
		j := i + 1
		for j < len(steps) && steps[j].Together {
			j++
		}
		group := steps[i:j]
		if time.Now().After(end) {
			fmt.Fprintf(&r, "The %d seconds are over: steps %d to %d were not played.\n", int(playFor.Seconds()), i+1, len(steps))
			out.Failed += len(steps) - i
			break
		}
		// What is seen is timed from the last thing someone did.
		if slices.ContainsFunc(group, func(s PlayStep) bool { return s.Sees == "" && s.WaitMS == 0 }) {
			since = time.Now()
		}
		started := since.Sub(began)
		var says []string
		for _, s := range group {
			says = append(says, strings.TrimSpace(s.Player+" "+s.what()))
		}
		told = append(told, moment{time.Since(began), strings.Join(says, ", ")})
		notes, errs := make([]string, len(group)), make([]error, len(group))
		var wg sync.WaitGroup
		for k, s := range group {
			wg.Go(func() {
				p := in[0]
				if n := slices.Index(players, s.Player); n >= 0 {
					p = in[n]
				}
				notes[k], errs[k] = p.do(p.ctx, s, home, since)
			})
		}
		wg.Wait()
		for k := range group {
			n := i + k + 1
			switch {
			case errs[k] != nil:
				if ctx.Err() != nil {
					return Played{}, errors.New("browser: the time for playing was over")
				}
				out.Failed++
				fmt.Fprintf(&r, "%d. FAILED: %s: %v\n", n, says[k], errs[k])
			case notes[k] != "":
				fmt.Fprintf(&r, "%d. ok: %s, %s\n", n, says[k], notes[k])
			default:
				fmt.Fprintf(&r, "%d. ok: %s\n", n, says[k])
			}
		}
		// What it changed on whose screen, unless a step asks for it next.
		if j == len(steps) || steps[j].Sees == "" {
			if steps[i].Sees == "" {
				time.Sleep(settle)
			}
			for _, p := range in {
				if fresh := p.look(p.ctx); len(fresh) > 0 {
					fmt.Fprintf(&r, "   new on %s's screen: %s\n", p.name, clipRunes(strings.Join(fresh, " | "), 200))
				} else if ms, ok := p.changedSince(started); ok && steps[i].Sees == "" && !p.away {
					fmt.Fprintf(&r, "   %s's picture changed after %d ms, with no new text\n", p.name, ms.Milliseconds())
				}
			}
		}
		i = j
	}
	time.Sleep(settle)
	over := time.Since(began)
	for _, p := range in {
		p.mu.Lock()
		for _, e := range p.errs {
			fmt.Fprintf(&r, "Script error on %s's page: %s\n", p.name, clipRunes(e, 300))
		}
		p.mu.Unlock()
		if p.away {
			continue
		}
		c, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		if raw, err := chromedp.Run(c, chromedp.Evaluate[string](snapshot)); err == nil {
			var pg Page
			if json.Unmarshal([]byte(raw), &pg) == nil {
				pg.Text = clipRunes(pg.Text, 1200)
				fmt.Fprintf(&r, "\n%s's screen at the end:\n%s", p.name, pg)
			}
		}
		cancel()
	}
	out.Report = r.String()
	out.Film, out.NoFilm = film(ctx, actx, in, told, over, width, height)
	return out, nil
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// seat prepares p's browser: who they are, what it may load, and that its
// screen is recorded.
func (b *Browser) seat(p *player, unit string, width, height int, began time.Time) error {
	intercept(p.ctx, new(atomic.Int32), func(e *fetch.EventRequestPaused) (fetch.ContinueRequestParams, bool) {
		return fetch.ContinueRequestParams{RequestID: e.RequestID}, b.Allowed(e.Request.URL)
	})
	screens := chromedp.Events(p.ctx, page.ScreencastFrame)
	go func() {
		for e, err := range screens {
			if err != nil {
				return
			}
			p.mu.Lock()
			p.frames = append(p.frames, frame{time.Since(began), base64.StdEncoding.EncodeToString(e.Data)})
			p.mu.Unlock()
			go chromedp.Call(p.ctx, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: e.SessionID})
		}
	}()
	thrown := chromedp.Events(p.ctx, runtime.ExceptionThrown)
	go func() {
		for e, err := range thrown {
			if err != nil {
				return
			}
			if d := e.ExceptionDetails; d != nil {
				msg := d.Text
				if d.Exception != nil && d.Exception.Description != "" {
					msg = d.Exception.Description
				}
				p.mu.Lock()
				if len(p.errs) < 5 && !slices.Contains(p.errs, msg) {
					p.errs = append(p.errs, msg)
				}
				p.mu.Unlock()
			}
		}
	}()
	if err := chromedp.Do(p.ctx, enableFetch(false), chromedp.EmulateViewport(int64(width), int64(height))); err != nil {
		return err
	}
	if unit != "" && len(b.PlayerKey) > 0 {
		name, value, _ := door.PlayerCookie(b.PlayerKey, unit, time.Now())
		// The dot: without it Chrome keeps the cookie for that one address,
		// not for the apps below it (taps.<unit>.<domain>).
		if _, err := chromedp.Call(p.ctx, network.SetCookie, network.SetCookieParams{Name: name, Value: value, Domain: "." + unit + "." + b.Domain, Path: "/", Secure: new(true), HTTPOnly: new(true)}); err != nil {
			return err
		}
	}
	w, h := tile(width, height)
	_, err := chromedp.Call(p.ctx, page.StartScreencast, page.StartScreencastParams{Format: page.StartScreencastFormatJpeg, Quality: new(int64(70)), MaxWidth: int64(w), MaxHeight: int64(h)})
	return err
}
