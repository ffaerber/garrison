package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"garrison/control-plane/internal/events"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// The film of a game: each player's screen, side by side, with their name
// above it and what happens below. Chrome sent the screens while they
// played, one picture per change; a page of its own draws them onto a canvas
// in the same order and records that (MediaRecorder, WebM), so nothing else
// is needed to make a video. The canvas is opaque: one that may be seen
// through gives a film marked so, which browsers refuse to play.

const (
	filmFor  = 40 * time.Second        // no longer, as it is recorded at the speed it plays
	stillFor = 1500 * time.Millisecond // of a time in which nothing changes
	readFor  = 900 * time.Millisecond  // at least, of what is said below
	lastFor  = 2 * time.Second         // the end stays in view
)

// tile is how large a player's screen of this size is in the film.
func tile(width, height int) (int, int) {
	h := 640
	w := width * h / height
	if w > 480 {
		w, h = 480, height*480/width
	}
	return w &^ 1, h &^ 1
}

// cut gives the times at, in order, as they are in the film, and how long
// that is: a time without anything new is no longer than stillFor, and what
// is said (says) stays for readFor, so the film waits there. What is past
// filmFor is at -1.
func cut(at []time.Duration, says func(i int) bool) ([]time.Duration, time.Duration) {
	out := make([]time.Duration, len(at))
	var last, now time.Duration
	said := -readFor
	for i, t := range at {
		if i > 0 {
			now += min(t-last, stillFor)
		}
		if says(i) {
			now = max(now, said+readFor)
			said = now
		}
		last, out[i] = t, now
		if now > filmFor-lastFor {
			for ; i < len(at); i++ {
				out[i] = -1
			}
			return out, filmFor
		}
	}
	return out, now + lastFor
}

const filmJS = `
window.shots = [];
window.film = async (names, tw, th, length, rate) => {
  const gap = 12, head = 34, foot = 44, W = names.length * (tw + gap) + gap, H = th + head + foot;
  const c = document.createElement('canvas'); c.width = W; c.height = H;
  const g = c.getContext('2d', {alpha: false}), stream = c.captureStream(0), track = stream.getVideoTracks()[0];
  const pics = names.map(() => null); let says = '';
  const draw = () => {
    g.fillStyle = '#1d2230'; g.fillRect(0, 0, W, H); g.textBaseline = 'middle'; g.textAlign = 'center'; g.fillStyle = '#fff';
    names.forEach((n, i) => {
      const x = gap + i * (tw + gap); g.font = '600 17px sans-serif'; g.fillStyle = '#fff'; g.fillText(n, x + tw / 2, head / 2, tw);
      g.fillStyle = '#3a4154'; g.fillRect(x, head, tw, th); if (pics[i]) g.drawImage(pics[i], x, head, tw, th);
    });
    g.font = '16px sans-serif'; g.fillStyle = '#ffd98a'; g.fillText(says, W / 2, head + th + foot / 2, W - 2 * gap);
  };
  for (const s of shots) if (s.jpeg) { const p = new Image(); p.src = 'data:image/jpeg;base64,' + s.jpeg; await p.decode(); s.pic = p; s.jpeg = ''; }
  const rec = new MediaRecorder(stream, {mimeType: 'video/webm;codecs=vp8', videoBitsPerSecond: rate}), parts = [];
  rec.ondataavailable = e => parts.push(e.data);
  let i = 0; const next = (t) => { for (; i < shots.length && shots[i].at <= t; i++) { const s = shots[i]; if (s.pic) pics[s.who] = s.pic; else says = s.says; } };
  next(0); draw(); rec.start(); const t0 = performance.now(); track.requestFrame();
  for (let t = 0; t < length; t = performance.now() - t0) { next(t); draw(); track.requestFrame(); await new Promise(r => setTimeout(r, 80)); }
  await new Promise(r => { rec.onstop = r; rec.stop(); });
  const read = new FileReader(); await new Promise(async r => { read.onload = r; read.readAsDataURL(new Blob(parts)); });
  return read.result.slice(read.result.indexOf(',') + 1);
}; true`

// shotOf is one thing that changes in the film: a player's screen, or what
// is said below.
type shotOf struct {
	At   int64  `json:"at"` // ms
	Who  int    `json:"who"`
	JPEG string `json:"jpeg,omitempty"`
	Says string `json:"says"`
}

// film makes the WebM of what the players' screens showed until over.
func film(ctx, browser context.Context, players []*player, told []moment, over time.Duration, width, height int) ([]byte, error) {
	var shots []shotOf
	var at []time.Duration
	idx := make([]int, len(players))
	frames := make([][]frame, len(players))
	names := make([]string, len(players))
	for i, p := range players {
		p.mu.Lock()
		frames[i], names[i] = p.frames, p.name
		p.mu.Unlock()
	}
	// Merged by time: what is said before what it changed.
	for t := 0; ; {
		who, next := -1, over
		for i, f := range frames {
			if idx[i] < len(f) && f[idx[i]].at < next {
				who, next = i, f[idx[i]].at
			}
		}
		if t < len(told) && told[t].at <= next {
			shots, at = append(shots, shotOf{Who: -1, Says: told[t].says}), append(at, told[t].at)
			t++
			continue
		}
		if who < 0 {
			break
		}
		shots, at = append(shots, shotOf{Who: who, JPEG: frames[who][idx[who]].jpeg}), append(at, next)
		idx[who]++
	}
	if len(shots) == 0 {
		return nil, errors.New("nothing was seen")
	}
	at, length := cut(at, func(i int) bool { return shots[i].Who < 0 })
	tctx, cancel := chromedp.NewContext(browser, chromedp.WithNewBrowserContext())
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	if err := chromedp.Do(tctx, chromedp.Navigate("about:blank")); err != nil {
		return nil, err
	}
	if _, err := chromedp.Run(tctx, chromedp.Evaluate[bool](filmJS)); err != nil {
		return nil, err
	}
	// In parts: one message of all the pictures would be tens of megabytes.
	var part []shotOf
	size := 0
	send := func() error {
		raw, err := json.Marshal(part)
		if err == nil {
			_, err = chromedp.Run(tctx, chromedp.Evaluate[int](fmt.Sprintf("shots.push(...%s)", raw)))
		}
		part, size = nil, 0
		return err
	}
	for i, s := range shots {
		if at[i] < 0 {
			break
		}
		s.At = at[i].Milliseconds()
		part, size = append(part, s), size+len(s.JPEG)
		if size > 1<<20 {
			if err := send(); err != nil {
				return nil, err
			}
		}
	}
	if err := send(); err != nil {
		return nil, err
	}
	n, _ := json.Marshal(names)
	w, h := tile(width, height)
	rate := min(1_500_000, int(float64(events.MaxShot*8)*0.8/length.Seconds()))
	raw, err := chromedp.Run(tctx, chromedp.Evaluate[string](fmt.Sprintf("film(%s, %d, %d, %d, %d)", n, w, h, length.Milliseconds(), rate),
		func(p *runtime.EvaluateParams) { chromedp.EvalAwaitPromise(p) }))
	if err != nil {
		return nil, err
	}
	webm, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	if len(webm) > events.MaxShot {
		return nil, fmt.Errorf("the film is larger than %d MB", events.MaxShot>>20)
	}
	return webm, nil
}
