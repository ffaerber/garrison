package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"

	"garrison/control-plane/internal/door"
)

// Browser takes screenshots with the control plane's headless Chrome, with
// the sign-in of whoever asks: an agent's own account. Chrome sends every name to Traefik; this lets through only
// requests to the installation's own names, those to private environments
// with that account's Keycloak token, which the sign-in in front of them
// accepts and removes. Each screenshot
// gets a fresh browser context, so nothing of one person stays for the next.
type Browser struct {
	URL    string // Chrome's DevTools, e.g. http://browser:9222
	Domain string
	// Private tells whether a hostname (todo, of todo.<domain>) is behind
	// the sign-in, which takes the token and removes it before the
	// request reaches the app. Only those, and the dashboard, get the token:
	// any other page would receive it as it is, and could use it elsewhere
	// as that account. nil: only the dashboard.
	Private func(host string) bool

	// Web is the DevTools of a second Chrome, for the public web
	// (http://webbrowser:9222): it reaches the internet only through the
	// agent service's internet proxy, as the agent browsing, so the agent's
	// internet in agent.yaml holds, and never the home network. It checks
	// certificates, and holds no one's token. "": browse stays at the
	// installation's own names.
	Web string
	// ProxyKey is the service key, from which the proxy password of each
	// agent comes (BrowserProxyPassword).
	ProxyKey string

	// Unit is the unit whose app answers at a hostname, "" for none: for the
	// passes to apps that only their unit's people open.
	Unit func(host string) string

	// PlayerKey signs the cookies that make the players of play guests of a
	// private app, and those passes (door.KeyFrom); nil: they come as
	// strangers, and there are no passes.
	PlayerKey []byte

	browsing browsing // tabs of browse, by person and agent
}

// BrowserProxyPassword is the password with which the public web's browser
// names agent to the agent service's internet proxy: only the gateway,
// which holds the service key, can make it.
func BrowserProxyPassword(serviceKey, agent string) string {
	m := hmac.New(sha256.New, []byte(serviceKey))
	m.Write([]byte("garrison browser proxy v1\x00" + agent))
	return hex.EncodeToString(m.Sum(nil))
}

// Public tells whether u is a page of the public web to browse: http or
// https, with no user in it, outside the installation's names.
func (b *Browser) Public(u string) bool {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.User != nil || p.Hostname() == "" {
		return false
	}
	return !b.Allowed("https://" + p.Host + "/")
}

// SignIn is who the browser is at the installation's own pages.
type SignIn struct {
	Token string // the account's, in Keycloak
	// May tells whether it may open unit's apps that are for the unit's
	// people alone, for whom it works (Tools.signIn); nil: the door knows by
	// the account.
	May func(unit string) bool
}

// pass is what the door lets the browser into the app at host by, if in may
// open it and the door cannot know that by its account; "" for none.
func (b *Browser) pass(u string, in SignIn) string {
	if in.May == nil || b.Unit == nil || len(b.PlayerKey) == 0 {
		return ""
	}
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	unit := b.Unit(strings.TrimSuffix(strings.ToLower(p.Hostname()), "."+b.Domain))
	if unit == "" || !in.May(unit) {
		return ""
	}
	return door.Pass(b.PlayerKey, unit, time.Now())
}

// Shot is a screenshot and what the page was.
type Shot struct {
	PNG     []byte
	Title   string
	URL     string // where the page ended up
	Blocked int    // requests to other hosts that were refused
}

const maxShot = 10 << 20

// Allowed tells whether the browser may load u: https at the installation's
// own names only.
func (b *Browser) Allowed(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.User != nil {
		return false
	}
	host := strings.ToLower(p.Hostname())
	return host == b.Domain || strings.HasSuffix(host, "."+b.Domain)
}

// SendsToken tells whether a request to u carries the token: to
// the dashboard and to private environments, where the sign-in in front
// consumes it.
func (b *Browser) SendsToken(u string) bool {
	if !b.Allowed(u) {
		return false
	}
	p, _ := url.Parse(u)
	host := strings.ToLower(p.Hostname())
	if host == "garrison."+b.Domain {
		return true
	}
	name := strings.TrimSuffix(host, "."+b.Domain)
	return b.Private != nil && b.Private(name)
}

// continueAs lets a paused request go on: with the token where
// SendsToken says so, as the page made it elsewhere.
func (b *Browser) continueAs(e *fetch.EventRequestPaused, in SignIn) fetch.ContinueRequestParams {
	p := fetch.ContinueRequestParams{RequestID: e.RequestID}
	if !b.SendsToken(e.Request.URL) {
		return p
	}
	headers := []*fetch.HeaderEntry{{Name: "Authorization", Value: "Bearer " + in.Token}}
	if pass := b.pass(e.Request.URL, in); pass != "" {
		headers = append(headers, &fetch.HeaderEntry{Name: door.PassHeader, Value: pass})
	}
	for k, v := range e.Request.Headers {
		if !strings.EqualFold(k, "Authorization") && !strings.EqualFold(k, door.PassHeader) {
			headers = append(headers, &fetch.HeaderEntry{Name: k, Value: fmt.Sprint(v)})
		}
	}
	p.Headers = headers
	return p
}

// intercept answers each request of the tab tctx, which Fetch pauses: pass
// says how it goes on, or false to block it, counted in blocked.
func intercept(tctx context.Context, blocked *atomic.Int32, pass func(e *fetch.EventRequestPaused) (fetch.ContinueRequestParams, bool)) {
	paused := chromedp.Events(tctx, fetch.RequestPaused)
	go func() {
		for e, err := range paused {
			if err != nil {
				return
			}
			go func() {
				if p, ok := pass(&e); ok {
					chromedp.Call(tctx, fetch.ContinueRequest, p)
					return
				}
				blocked.Add(1)
				chromedp.Call(tctx, fetch.FailRequest, fetch.FailRequestParams{RequestID: e.RequestID, ErrorReason: network.ErrorReasonBlockedByClient})
			}()
		}
	}()
}

// enableFetch pauses the tab's requests for intercept; auth, also the
// requests that need a password.
func enableFetch(auth bool) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		var p fetch.EnableParams
		if auth {
			p.HandleAuthRequests = new(true)
		}
		_, err := cdp.Call(ctx, t, fetch.Enable, p)
		return err
	})
}

// into runs a, which gives a value, as a step, and puts the value in dst.
func into[T any](a chromedp.Action[T], dst *T) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) (err error) {
		*dst, err = a(ctx, t)
		return err
	})
}

// devtools is Chrome's DevTools URL with the host as an IP: Chrome refuses
// requests whose Host header is a name other than localhost.
func (b *Browser) devtools(ctx context.Context) (string, error) {
	return devtoolsOf(ctx, b.URL)
}

func devtoolsOf(ctx context.Context, base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("browser: %s: %v", u.Hostname(), err)
	}
	u.Host = net.JoinHostPort(addrs[0].IP.String(), u.Port())
	return u.String(), nil
}

// Shoot loads page as in and takes a
// screenshot: of the window, or of the whole page.
func (b *Browser) Shoot(ctx context.Context, in SignIn, page string, width, height int, fullPage bool) (Shot, error) {
	if !b.Allowed(page) {
		return Shot{}, fmt.Errorf("%w: only pages at https://<name>.%s can be shot", ErrInvalid, b.Domain)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	devtools, err := b.devtools(ctx)
	if err != nil {
		return Shot{}, err
	}
	actx, cancelAlloc := remote.NewAllocator(ctx, devtools)
	defer cancelAlloc()
	tctx, cancelTab := chromedp.NewContext(actx, chromedp.WithNewBrowserContext())
	defer cancelTab()

	var blocked atomic.Int32
	intercept(tctx, &blocked, func(e *fetch.EventRequestPaused) (fetch.ContinueRequestParams, bool) {
		if !b.Allowed(e.Request.URL) {
			return fetch.ContinueRequestParams{}, false
		}
		return b.continueAs(e, in), true
	})

	var shot Shot
	capture := chromedp.CaptureScreenshot()
	if fullPage {
		capture = chromedp.FullScreenshot(100)
	}
	err = chromedp.Do(tctx,
		enableFetch(false),
		chromedp.EmulateViewport(int64(width), int64(height)),
		chromedp.Navigate(page),
		// Let scripts draw what they load after the load event.
		chromedp.Sleep(time.Second),
		into(chromedp.Title(), &shot.Title),
		into(chromedp.Location(), &shot.URL),
		into(capture, &shot.PNG),
	)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Shot{}, fmt.Errorf("browser: %s did not load within a minute", page)
		}
		return Shot{}, fmt.Errorf("browser: %w", err)
	}
	shot.Blocked = int(blocked.Load())
	// A page that sent the browser to sign in was not shot signed in.
	if p, err := url.Parse(shot.URL); err == nil {
		switch strings.ToLower(p.Hostname()) {
		case "keycloak.garrison." + b.Domain, "sso.garrison." + b.Domain:
			return Shot{}, fmt.Errorf("%s asked to sign in instead of showing the page (ended at %s)", page, shot.URL)
		}
	}
	if len(shot.PNG) > maxShot {
		return Shot{}, fmt.Errorf("%w: the screenshot is larger than %d MB; try without full_page", ErrInvalid, maxShot>>20)
	}
	return shot, nil
}
