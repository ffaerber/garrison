package gateway

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
)

func TestPlayRefusesStepsNobodyCanPlay(t *testing.T) {
	two := []string{"Anna", "Ben"}
	for want, c := range map[string]struct {
		players []string
		steps   []PlayStep
	}{
		"1 to 4 players":  {nil, nil},
		"a short name":    {[]string{"Anna", "Anna"}, nil},
		"one thing":       {two, []PlayStep{{Player: "Anna", Click: "Start", Sees: "Go"}}},
		"none of Anna":    {two, []PlayStep{{Player: "Carol", Click: "Start"}}},
		"is no key":       {two, []PlayStep{{Player: "Anna", Press: "Up"}}},
		"longer than 10s": {two, []PlayStep{{WaitMS: 60000}}},
		"[x, y]":          {two, []PlayStep{{Player: "Ben", ClickAt: []int{3}}}},
	} {
		if err := checkPlay(c.players, c.steps); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	if err := checkPlay(two, []PlayStep{{Player: "Anna", Press: "ArrowUp"}, {Player: "Ben", Press: "w", Together: true}, {WaitMS: 100}}); err != nil {
		t.Error(err)
	}
}

func TestNewLinesAreThoseAScreenDidNotShow(t *testing.T) {
	if got := newLines("Round 1\nAnna 0\nBen 0\n", "Round 1\nAnna 1\nBen 0\nBen 0\n\n"); !slices.Equal(got, []string{"Anna 1", "Ben 0"}) {
		t.Errorf("%q", got)
	}
}

func TestTheFilmLeavesOutWhereNothingHappens(t *testing.T) {
	s := time.Second
	none := func(int) bool { return false }
	at, length := cut([]time.Duration{0, s, 9 * s, 10 * s}, none)
	if !slices.Equal(at, []time.Duration{0, s, s + stillFor, 2*s + stillFor}) || length != at[3]+lastFor {
		t.Errorf("%v, %v", at, length)
	}
	var many []time.Duration
	for i := range 100 {
		many = append(many, time.Duration(i)*s)
	}
	if at, length := cut(many, none); length != filmFor || at[99] != -1 || at[10] != 10*s {
		t.Errorf("%v %v", at, length)
	}
	// Two things said at once are read one after the other.
	if at, _ := cut([]time.Duration{0, 0, s / 100}, func(i int) bool { return i < 2 }); at[1] != readFor || at[2] != readFor+s/100 {
		t.Errorf("%v", at)
	}
}

// A game of two in a real Chrome, the image of the platform's: only with
// one started for it (test/play.sh), as go test alone has none.
func TestPlayInChrome(t *testing.T) {
	chrome, listen := os.Getenv("PLAY_CHROME"), os.Getenv("PLAY_LISTEN")
	if chrome == "" {
		t.Skip("no Chrome: test/play.sh starts one")
	}
	var mu sync.Mutex
	points, open, who := 0, map[chan string]bool{}, map[string]bool{}
	tell := func() {
		for c := range open {
			c <- fmt.Sprintf("Points: %d, players: %d", points, len(open))
		}
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("_garrison_guest_player"); err == nil {
			mu.Lock()
			who[c.Value] = true
			mu.Unlock()
		}
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!doctype html><title>Game</title><meta name=viewport content="width=device-width"><body style="font:28px sans-serif">
<h1>Tap race</h1><p id=p>-</p><label>Your name <input id=n></label><button onclick="fetch('/tap',{method:'POST'})">Tap</button>
<button disabled>Later</button><button id=broken onclick="nothing.there()">Broken</button><p id=k></p>
<script>new EventSource('/live').onmessage=e=>p.textContent=e.data;
document.onkeydown=e=>{if(!e.repeat)k.dataset.t=performance.now()};document.onkeyup=e=>k.textContent=e.key+(performance.now()-k.dataset.t>250?' held':' tapped')</script>`)
		case "/tap":
			mu.Lock()
			points++
			tell()
			mu.Unlock()
		case "/live":
			w.Header().Set("Content-Type", "text/event-stream")
			c := make(chan string, 50)
			mu.Lock()
			open[c] = true
			tell()
			mu.Unlock()
			defer func() { mu.Lock(); delete(open, c); tell(); mu.Unlock() }()
			for {
				select {
				case <-r.Context().Done():
					return
				case m := <-c:
					fmt.Fprintf(w, "data: %s\n\n", m)
					w.(http.Flusher).Flush()
				}
			}
		}
	}))
	l, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener.Close()
	srv.Listener = l
	srv.StartTLS()
	defer srv.CloseClientConnections()

	b := &Browser{URL: chrome, Domain: "home.test", PlayerKey: []byte("k")}
	out, err := b.Play(context.Background(), "https://taps.game.home.test/", "game", []string{"Anna", "Ben"}, []PlayStep{
		{Player: "Ben", Sees: "players: 2"},
		{Player: "Anna", TypeInto: "Your name", Text: "Anna"},
		{Player: "Anna", Click: "Tap"},
		{Player: "Ben", Sees: "Points: 1"},
		{Player: "Anna", Click: "Tap"},
		{Player: "Ben", Click: "Tap", Together: true},
		{Player: "Anna", Sees: "Points: 3"},
		{Player: "Ben", Sees: "Points: 99", WithinMS: 300},
		{Player: "Ben", Click: "Later"},
		{Player: "Ben", Click: "No such thing"},
		{Player: "Ben", Click: "Broken"},
		{Player: "Anna", Press: "ArrowLeft", HoldMS: 400},
		{Player: "Anna", Sees: "ArrowLeft held"},
		{Player: "Ben", Leave: true},
		{Player: "Anna", Sees: "players: 1"},
		{Player: "Ben", Return: true},
		{Player: "Ben", Sees: "Points: 3", WithinMS: 3000},
	}, 390, 844)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + out.Report)
	for _, want := range []string{"4. ok: Ben sees \"Points: 1\", after", "8. FAILED", "9. FAILED: Ben clicks \"Later\": it is disabled", "10. FAILED", "13. ok", "15. ok", "17. ok", "nothing is not defined"} {
		if !strings.Contains(out.Report, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	mu.Lock()
	if out.Failed != 3 || len(who) != 2 {
		t.Errorf("%d failed, %d players", out.Failed, len(who))
	}
	mu.Unlock()
	if out.NoFilm != nil || len(out.Film) < 10_000 || !bytes.HasPrefix(out.Film, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		t.Errorf("the film: %d bytes, %v", len(out.Film), out.NoFilm)
	}
	if f := os.Getenv("PLAY_FILM"); f != "" {
		os.WriteFile(f, out.Film, 0o644)
	}
}

// play is for the units' apps: not for Garrison's pages, pages where nothing
// is deployed, or an agent that reads the whole web.
func TestPlayIsForTheUnitsApps(t *testing.T) {
	dir := t.TempDir()
	state := `{"apps":{"todo/game@main":{"unit":"todo","repo":"game","environment":"main","stack":"game.todo","private":true,"hosts":["game.todo"]},
		"todo/news@main":{"unit":"todo","repo":"news","environment":"main","stack":"news.todo","hosts":["news.todo"]}}}`
	if err := os.WriteFile(dir+"/applied.json", []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	tools := &Tools{WorkDir: dir, Browser: &Browser{Domain: "home.test"}}
	for u, want := range map[string]string{"https://game.todo.home.test/": "todo true", "https://news.todo.home.test/x": "todo false",
		"https://api.garrison.home.test/": "garrison false", "https://gone.todo.home.test/": " false", "https://example.org/": " false"} {
		unit, private, _ := tools.appAt(u)
		if got := fmt.Sprintf("%s %t", unit, private); got != want {
			t.Errorf("%s: %q, want %q", u, got, want)
		}
	}
	for u, want := range map[string]string{"https://app.garrison.home.test/": "Garrison's own pages", "https://gone.todo.home.test/": "no app is deployed"} {
		if _, err := tools.play(context.Background(), Person{Name: "bob"}, nil, args{URL: u}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", u, err)
		}
	}
	scout := &agents.Agent{Name: "scout"}
	scout.Internet.All = true
	if _, err := tools.play(context.Background(), Person{Name: "bob"}, scout, args{URL: "https://game.todo.home.test/"}); err == nil || !strings.Contains(err.Error(), "whole web") {
		t.Errorf("the scout: %v", err)
	}
}
