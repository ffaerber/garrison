package home

// Notifications on people's phones and browsers (docs/notifications.md): a
// person turns them on for the device in their hand and chooses what for.
// What they are told of is what is new in their inbox, read as they see it
// (inbox.go), so there is one rule for what waits for whom. A message says
// little, as it shows on a locked screen; the page it opens says the rest.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/push"
)

// What a person can be told of.
const (
	tellWaits  = "waits"  // an agent's question, a change theirs to approve or merge
	tellDone   = "done"   // an agent wrote to them: an answer, work that is finished
	tellAlerts = "alerts" // an alert or a failed deploy in their units
)

var tellKinds = []string{tellWaits, tellDone, tellAlerts}

// maxDevices is the most devices of one person.
const maxDevices = 20

// Push tells people on their devices.
type Push struct {
	Store events.Pushes
	// Extra are push services besides the browsers' makers' (push.Sender).
	Extra []string

	mu     sync.Mutex
	sender *push.Sender
}

// sending is the sender with Garrison's key, which the first use makes.
func (p *Push) sending(ctx context.Context) (*push.Sender, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sender != nil {
		return p.sender, nil
	}
	fresh, err := push.NewKey()
	if err != nil {
		return nil, err
	}
	kept, err := p.Store.PushKey(ctx, fresh)
	if err != nil {
		return nil, err
	}
	key, err := push.ParseKey(kept)
	if err != nil {
		return nil, err
	}
	p.sender = &push.Sender{Key: key, Extra: p.Extra}
	return p.sender, nil
}

// notice is what a device shows: the service worker reads it (ui/public/sw.js).
type notice struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Path  string `json:"path"` // the app's page a tap opens
	Tag   string `json:"tag"`  // a later one of the same tag takes its place
}

// news is one thing to tell a person once, by its key.
type news struct {
	key, kind string
	notice
}

// openIt is every message's second line.
const openIt = "Open Garrison to see it."

// seenWithin is how long an agent's message may stay unread before the
// person is told of it: a chat open before them reads it at once.
const seenWithin = 15 * time.Second

// newsFor is what there is to tell the person now, told already or not;
// with chats only, just what agents wrote to them. settled leaves out
// what they may be looking at.
func (s *Server) newsFor(ctx context.Context, v events.Visibility, chatsOnly, settled bool) ([]news, error) {
	var out []news
	qs, err := s.Events.List(ctx, events.Query{Visibility: v, Kinds: []string{events.KindQuestion}, Actor: v.Person, Limit: 200})
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{} // the chats a question waits in
	for _, q := range stillWaiting(qs, 20) {
		k, _, _ := strings.Cut(q.Key, "~")
		if k == "" {
			k = fmt.Sprint(q.ID)
		}
		path := fmt.Sprintf("/e/%d", q.ID)
		if strings.HasPrefix(q.Link, "/") && !strings.HasPrefix(q.Link, "//") {
			path = q.Link
		} else if rest, ok := strings.CutPrefix(q.Link, s.app()+"/"); ok {
			path = "/" + rest
		}
		if _, chat, ok := strings.Cut(path, "?chat="); ok {
			asked[chat] = true
		}
		out = append(out, news{"question " + k, tellWaits, notice{"An agent asks you something", openIt, path, "question-" + k}})
	}
	if s.Chats != nil {
		chats, err := s.Chats.PersonChats(ctx, v.Person, "")
		if err != nil {
			return nil, err
		}
		for _, c := range chats {
			if !c.Unread || c.Working || asked[fmt.Sprint(c.ID)] || settled && s.now().Sub(c.Updated) < seenWithin {
				continue
			}
			out = append(out, news{fmt.Sprintf("chat %d %d", c.ID, c.Updated.UnixMilli()), tellDone,
				notice{"An agent wrote to you", openIt, chatPath(c), fmt.Sprintf("chat-%d", c.ID)}})
		}
	}
	if chatsOnly {
		return out, nil
	}
	for _, e := range s.broken(ctx, v) {
		// A pipeline that fails is the work of whoever pushed; and of a
		// repo they may only read, nobody is woken.
		if e.Kind == events.KindPipeline || !v.All && !v.Members[e.Unit] {
			continue
		}
		title := "A deploy failed"
		if e.Kind == events.KindAlert {
			title = "Something needs a look"
		}
		out = append(out, news{fmt.Sprintf("broken %d", e.ID), tellAlerts, notice{title, openIt, fmt.Sprintf("/e/%d", e.ID), "broken-" + subject(e)}})
	}
	if s.Changes == nil {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cards, err := s.Changes.Waiting(ctx, v.Person, inboxChanges)
	if err != nil {
		return out, err
	}
	for _, c := range cards {
		if title := callsFor(c); title != "" {
			name := fmt.Sprintf("%s/%s/%d", c.Unit, c.Repo, c.Number)
			out = append(out, news{"change " + name, tellWaits, notice{title, openIt, "/c/" + name, "change-" + name}})
		}
	}
	return out, nil
}

// chatPath is the chat's page; the commander's and the operator's too.
func chatPath(c events.Chat) string {
	unit, agent, _ := strings.Cut(c.Agent, "/")
	return fmt.Sprintf("/u/%s/%s?chat=%d", unit, agent, c.ID)
}

// approvalCheck waits for the person themselves, so it holds nothing back.
const approvalCheck = "garrison/approval"

// callsFor says what a waiting change calls the person for; "" while its
// checks run or one failed, and for their own that others must approve.
func callsFor(c changes.Card) string {
	if c.Mine {
		if c.Ready() {
			return "Your change can be merged"
		}
		return ""
	}
	for _, k := range c.Checks {
		if k.Name == approvalCheck {
			continue
		}
		switch k.State {
		case "pending", "", "error", "failure":
			return ""
		}
	}
	if c.Approved {
		return ""
	}
	return "A change waits for you"
}

// together puts more than two new things of a kind into one message: a
// phone that was told little for a night is not to ring ten times.
func together(list []news) []news {
	count := map[string]int{}
	for _, n := range list {
		count[n.kind]++
	}
	var out []news
	done := map[string]bool{}
	for _, n := range list {
		if count[n.kind] > 2 {
			if done[n.kind] {
				continue
			}
			done[n.kind] = true
			title := map[string]string{tellWaits: "%d things wait for you", tellDone: "Agents wrote to you in %d chats", tellAlerts: "%d things need a look"}[n.kind]
			n.notice = notice{fmt.Sprintf(title, count[n.kind]), openIt, "/inbox", "many-" + n.kind}
		}
		out = append(out, n)
	}
	return out
}

// How often RunPush looks: for what agents wrote every pushEvery, as the
// feed does not tell of that; for the rest when the feed has something new,
// and every pushAll in any case, as a check that passes is no event.
var (
	pushEvery = 10 * time.Second
	pushAll   = 2 * time.Minute
)

// RunPush tells people of what is new until ctx ends.
func (s *Server) RunPush(ctx context.Context) {
	s.hubOnce.Do(func() {
		if l, ok := s.Events.(events.Listener); ok {
			s.hub.Source = l
		}
	})
	fed, stop := s.hub.Follow()
	defer stop()
	tick := time.NewTicker(pushEvery)
	defer tick.Stop()
	all, last := true, time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-fed:
			all = true // read at the next tick: a deploy makes several events
			continue
		case <-tick.C:
		}
		if all || time.Since(last) > pushAll {
			s.tellAll(ctx, false)
			all, last = false, time.Now()
		} else {
			s.tellAll(ctx, true)
		}
	}
}

// tellAll tells each person with a device what is new to them.
func (s *Server) tellAll(ctx context.Context, chatsOnly bool) {
	devices, err := s.Push.Store.PushDevices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("push: devices: %v", err)
		}
		return
	}
	of := map[string][]events.PushDevice{}
	var people []string
	for _, d := range devices {
		if of[d.Person] == nil {
			people = append(people, d.Person)
		}
		of[d.Person] = append(of[d.Person], d)
	}
	for _, who := range people {
		if err := s.tell(ctx, who, of[who], chatsOnly); err != nil && ctx.Err() == nil {
			log.Printf("push: %s: %v", who, err)
		}
	}
}

// tell sends the person what they were not told of yet. What no device of
// theirs wants counts as told: turned on later, it starts from then.
func (s *Server) tell(ctx context.Context, who string, devices []events.PushDevice, chatsOnly bool) error {
	v, err := s.visibility(ctx, who)
	if errors.Is(err, events.ErrNoAccount) {
		// Gone from Garrison: nothing is theirs to know any more.
		for _, d := range devices {
			s.Push.Store.DropPushDevice(ctx, d.ID, who)
		}
		return nil
	}
	if err != nil {
		return err
	}
	// What could be read is told, also when a part could not.
	list, readErr := s.newsFor(ctx, v, chatsOnly, true)
	fresh, err := s.Push.Store.TellOnce(ctx, who, keysOf(list))
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(n news) bool { return !slices.Contains(fresh, n.key) })
	for _, n := range together(list) {
		for _, d := range devices {
			if slices.Contains(d.Kinds, n.kind) {
				s.send(ctx, d, n.notice)
			}
		}
	}
	return readErr
}

func keysOf(list []news) []string {
	keys := make([]string, len(list))
	for i, n := range list {
		keys[i] = n.key
	}
	return keys
}

// send sends n to the device, three times if its service does not take it;
// a device that is gone is forgotten. The log names the person and the
// service, not the device's address.
func (s *Server) send(ctx context.Context, d events.PushDevice, n notice) error {
	sender, err := s.Push.sending(ctx)
	if err != nil {
		return err
	}
	msg, err := json.Marshal(n)
	if err != nil {
		return err
	}
	for i := 1; ; i++ {
		err = sender.Send(ctx, push.Device{Endpoint: d.Endpoint, P256dh: d.P256dh, Auth: d.Auth}, msg, 24*time.Hour)
		if errors.Is(err, push.ErrGone) {
			s.Push.Store.DropPushDevice(ctx, d.ID, d.Person)
			log.Printf("push: %s: %s takes no more notifications, forgotten", d.Person, d.Name)
			return err
		}
		if err == nil || i == 3 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i) * time.Second):
		}
	}
	if err != nil {
		log.Printf("push: %s: %v", d.Person, err)
	}
	return err
}

// deviceJSON is a device as the API tells it: without its address.
type deviceJSON struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Kinds []string  `json:"kinds"`
	At    time.Time `json:"at"`
}

// theirs are the person's devices.
func (s *Server) theirs(ctx context.Context, who string) ([]events.PushDevice, error) {
	all, err := s.Push.Store.PushDevices(ctx)
	return slices.DeleteFunc(all, func(d events.PushDevice) bool { return d.Person != who }), err
}

// apiPush: GET /v1/push: the key a browser subscribes with, and the
// person's devices.
func (s *Server) apiPush(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	sender, err := s.Push.sending(r.Context())
	var ds []events.PushDevice
	if err == nil {
		ds, err = s.theirs(r.Context(), v.Person)
	}
	if err != nil {
		log.Printf("push: %s: %v", v.Person, err)
		apiError(w, http.StatusBadGateway, "cannot read your devices")
		return
	}
	out := []deviceJSON{}
	for _, d := range ds {
		out = append(out, deviceJSON{d.ID, d.Name, d.Kinds, d.At})
	}
	writeJSON(w, map[string]any{"key": sender.PublicKey(), "devices": out})
}

// deviceID is the device at endpoint: the page computes the same, to know
// its own browser in the list (ui/src/lib/push.js).
func deviceID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:16])
}

// apiPushKeep: POST /v1/push: tell the person on this browser, of kinds.
func (s *Server) apiPushKeep(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Endpoint, P256dh, Auth, Name string
		Kinds                        []string
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		apiError(w, http.StatusBadRequest, "that is no subscription")
		return
	}
	if len(in.Kinds) == 0 || slices.ContainsFunc(in.Kinds, func(k string) bool { return !slices.Contains(tellKinds, k) }) {
		apiError(w, http.StatusBadRequest, "kinds: choose of "+strings.Join(tellKinds, ", "))
		return
	}
	slices.Sort(in.Kinds)
	in.Kinds = slices.Compact(in.Kinds)
	name := strings.Join(strings.Fields(in.Name), " ")
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	if name == "" {
		name = "A browser"
	}
	sender, err := s.Push.sending(r.Context())
	if err != nil {
		log.Printf("push: %s: %v", v.Person, err)
		apiError(w, http.StatusBadGateway, "cannot turn on notifications right now")
		return
	}
	if err := sender.Check(push.Device{Endpoint: in.Endpoint, P256dh: in.P256dh, Auth: in.Auth}); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	d := events.PushDevice{ID: deviceID(in.Endpoint), Person: v.Person, Name: name, Kinds: in.Kinds, Endpoint: in.Endpoint, P256dh: in.P256dh, Auth: in.Auth}
	had, err := s.theirs(r.Context(), v.Person)
	if err == nil && len(had) >= maxDevices && !slices.ContainsFunc(had, func(x events.PushDevice) bool { return x.ID == d.ID }) {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("at most %d devices: remove one first", maxDevices))
		return
	}
	if err == nil && len(had) == 0 {
		// The first device: what waits already is in the inbox before
		// them, and not news. What cannot be read now they are told of.
		list, _ := s.newsFor(r.Context(), v, false, false)
		_, err = s.Push.Store.TellOnce(r.Context(), v.Person, keysOf(list))
	}
	if err == nil {
		err = s.Push.Store.KeepPushDevice(r.Context(), d)
	}
	if err != nil {
		log.Printf("push: %s: keep: %v", v.Person, err)
		apiError(w, http.StatusBadGateway, "cannot keep this device")
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, deviceJSON{d.ID, d.Name, d.Kinds, s.now()})
}

// apiPushDrop: DELETE /v1/push/{id}: no more on that device of theirs.
func (s *Server) apiPushDrop(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if err := s.Push.Store.DropPushDevice(r.Context(), r.PathValue("id"), v.Person); err != nil {
		log.Printf("push: %s: drop: %v", v.Person, err)
		apiError(w, http.StatusBadGateway, "cannot remove this device")
		return
	}
	writeJSON(w, map[string]string{})
}

// apiPushTry: POST /v1/push/{id}/try: a message to that device of theirs
// now, to see that it arrives.
func (s *Server) apiPushTry(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	ds, err := s.theirs(r.Context(), v.Person)
	if err != nil {
		apiError(w, http.StatusBadGateway, "cannot read your devices")
		return
	}
	i := slices.IndexFunc(ds, func(d events.PushDevice) bool { return d.ID == r.PathValue("id") })
	if i < 0 {
		apiError(w, http.StatusNotFound, "no such device of yours")
		return
	}
	err = s.send(r.Context(), ds[i], notice{"It works", "Garrison tells you here.", "/inbox", "try"})
	switch {
	case errors.Is(err, push.ErrGone):
		apiError(w, http.StatusGone, "this browser has dropped its notifications: turn them on again")
	case err != nil:
		apiError(w, http.StatusBadGateway, "the browser maker's push service did not take it: is Garrison's machine online?")
	default:
		writeJSON(w, map[string]string{})
	}
}
