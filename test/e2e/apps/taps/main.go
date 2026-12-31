// Taps is a game of the tests: everyone who has the page open taps a button,
// and all see each other's points at once. A player is whom the sign-in in
// front of the app says they are: a person, or a guest.
package main

import (
	"cmp"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"slices"
	"sync"
)

type player struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
	open   int
}

var (
	mu      sync.Mutex
	players = map[string]*player{}
	screens = map[chan []byte]bool{}
)

// tell sends everyone the players who are there; mu is held.
func tell() {
	there := slices.DeleteFunc(slices.Collect(maps.Values(players)), func(p *player) bool { return p.open == 0 })
	slices.SortFunc(there, func(a, b *player) int { return cmp.Compare(a.Name, b.Name) })
	data, _ := json.Marshal(there)
	for c := range screens {
		select {
		case c <- data:
		default:
		}
	}
}

// who is the player a request comes from.
func who(r *http.Request) (string, *player) {
	id := r.Header.Get("X-Auth-Request-Preferred-Username")
	p := players[id]
	if p == nil {
		p = &player{Name: cmp.Or(r.Header.Get("X-Garrison-Guest"), id)}
		players[id] = p
	}
	return id, p
}

func main() {
	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(page))
	})
	http.HandleFunc("POST /tap", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id, p := who(r)
		p.Points++
		log.Printf("tap by %s, who has %d", id, p.Points)
		tell()
		w.WriteHeader(http.StatusNoContent)
	})
	http.HandleFunc("GET /live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		c := make(chan []byte, 16)
		mu.Lock()
		id, p := who(r)
		p.open++
		screens[c] = true
		log.Printf("%s is there", id)
		tell()
		mu.Unlock()
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			delete(screens, c)
			p.open--
			tell()
		}()
		for {
			select {
			case <-r.Context().Done():
				return
			case data := <-c:
				w.Write([]byte("data: " + string(data) + "\n\n"))
				w.(http.Flusher).Flush()
			}
		}
	})
	log.Fatal(http.ListenAndServe(":8080", nil))
}

const page = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Taps</title>
<style>body{font:22px/1.5 system-ui,sans-serif;margin:2rem;background:#f3f7ef;color:#1d2b1a}button{font:inherit;padding:1rem 2.5rem;border:0;border-radius:14px;background:#2f7d32;color:#fff}ul{padding:0;list-style:none}</style>
<h1>Taps</h1><button id="tap">Tap</button><ul id="players"></ul>
<script>
document.getElementById('tap').onclick = () => fetch('/tap', {method: 'POST'});
new EventSource('/live').onmessage = (e) => {
  document.getElementById('players').replaceChildren(...JSON.parse(e.data).map(p => {
    const li = document.createElement('li'); li.textContent = p.name + ': ' + p.points; return li; }));
};
</script></html>`
