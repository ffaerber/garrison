package agentapi

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/textcut"
)

// Followups close the loop on the changes agents open. Once a person merges
// one, the agent that opened it says so in their chat with it in the app,
// naming whom it was for, so they hear of it without looking; if merging deploys
// it, the agent says again once it is live, with its address, or that it
// failed. It follows the feed, from where it was when it started: what
// waits for a deploy is kept in memory, and lost with a restart.
type Followups struct {
	Feed  events.Store
	Cards interface {
		Card(ctx context.Context, person, ns, repo string, n int) (changes.Card, error)
	}
	Poster Poster
	Now    func() time.Time
	// Dashboard is the dashboard's address, https://garrison.<domain>.
	Dashboard string
	// App is the app's address, https://app.garrison.<domain>, for the welcome;
	// "": the welcome names no address.
	App string
	// Platform is the platform's account, which merges for the
	// agents where a unit's human in the loop is off: a merge by it is
	// told as the agent's, for its person.
	Platform string

	after    int64
	started  bool
	waiting  []awaited
	welcomes []welcome
}

// welcome is the greeting of a unit just set up, still to be posted.
type welcome struct {
	ns, person string
	until      time.Time
}

// How long a welcome is tried again.
const welcomeWait = 10 * time.Minute

// awaited is a merged change whose deploy is still to come.
type awaited struct {
	card   changes.Card
	agent  string // <unit>/<agent>
	person string
	commit string   // an app's: the merge commit its deploy names
	stacks []string // the config's: the stacks it changes, <ns>/<stack>
	until  time.Time
	said   map[string]bool // the environments it was said of
}

// How long a merged change waits for its deploy: an app's image is built
// first.
const followupWait = 45 * time.Minute

var askedByNote = events.AskedBy

func (f *Followups) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// Run follows the feed until ctx ends.
func (f *Followups) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		f.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check reads what is new in the feed and says what is to be said.
func (f *Followups) Check(ctx context.Context) {
	all := events.Visibility{All: true}
	if !f.started {
		// From now on: what happened before is not news.
		es, err := f.Feed.List(ctx, events.Query{Visibility: all, Limit: 1})
		if err != nil {
			log.Printf("followups: %v", err)
			return
		}
		if len(es) > 0 {
			f.after = es[0].ID
		}
		f.started = true
		return
	}
	es, err := f.Feed.List(ctx, events.Query{Visibility: all, After: f.after, Kinds: []string{events.KindPRMerged, events.KindDeploy, events.KindUnit}, Limit: 200})
	if err != nil {
		log.Printf("followups: %v", err)
		return
	}
	// Oldest first.
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.ID > f.after {
			f.after = e.ID
		}
		switch e.Kind {
		case events.KindPRMerged:
			f.merged(ctx, e)
		case events.KindDeploy:
			// A deploy that started says nothing yet: how it ended is an
			// event of its own, later (events never change).
			f.deployed(ctx, e)
		case events.KindUnit:
			if e.Unit != "" && e.Actor != "" {
				f.welcomes = append(f.welcomes, welcome{ns: e.Unit, person: e.Actor, until: f.now().Add(welcomeWait)})
			}
		}
	}
	now := f.now()
	pending := f.welcomes[:0]
	for _, w := range f.welcomes {
		_, err := f.Poster.Post(ctx, gateway.Post{Agent: agents.PlatformUnit + "/" + agents.CommanderName, Mention: w.person, Text: f.welcomeText(w.ns)})
		switch {
		case err == nil:
		case now.Before(w.until):
			pending = append(pending, w) // tried again
		default:
			log.Printf("followups: welcome in %s: %v", w.ns, err)
		}
	}
	f.welcomes = pending
	kept := f.waiting[:0]
	for _, w := range f.waiting {
		if now.Before(w.until) {
			kept = append(kept, w)
		} else if len(w.said) == 0 {
			log.Printf("followups: %s/%s#%d: no deploy within %s", w.card.Unit, w.card.Repo, w.card.Number, followupWait)
		}
	}
	f.waiting = kept
}

func (f *Followups) post(ctx context.Context, agent, person, text string) {
	if _, err := f.Poster.Post(ctx, gateway.Post{Agent: agent, Mention: person, Text: text}); err != nil {
		log.Printf("followups: %s: post: %v", agent, err)
	}
}

func (f *Followups) merged(ctx context.Context, e events.Event) {
	if e.Unit == "" || e.Repo == "" || e.PR == 0 {
		return
	}
	c, err := f.Cards.Card(ctx, "", e.Unit, e.Repo, e.PR)
	if err != nil {
		log.Printf("followups: %s/%s#%d: %v", e.Unit, e.Repo, e.PR, err)
		return
	}
	m := askedByNote.FindStringSubmatch(c.Body)
	if m == nil {
		return // no agent's
	}
	person, agent := m[1], m[2]
	w := awaited{card: c, agent: agent, person: person, until: f.now().Add(followupWait), said: map[string]bool{}}
	var then string
	switch {
	case c.Repo == gateway.ConfigRepo:
		for _, file := range c.Files {
			if name, ok := strings.CutPrefix(file.Path, "stacks/"); ok && strings.HasSuffix(name, ".yaml") && file.Status != "removed" && file.Status != "deleted" {
				w.stacks = append(w.stacks, c.Unit+"/"+strings.TrimSuffix(name, ".yaml"))
			}
		}
		var parts []string
		if len(w.stacks) > 0 {
			parts = append(parts, "I will say here when it is deployed.")
		}
		for _, file := range c.Files {
			switch {
			case file.Path == "routines.yaml":
				parts = append(parts, "Its routines run from now on, as routines.yaml says; what they find is posted in the unit's feed.")
			case file.Path == "grants.yaml":
				parts = append(parts, "The agents have the rights it gives from now on.")
			case file.Path == "members.yaml":
				parts = append(parts, "Who belongs here is updated within a minute.")
			case strings.HasPrefix(file.Path, "restores/"):
				parts = append(parts, "The deployer brings the data back now; the app stops for it a moment.")
			}
		}
		then = strings.Join(parts, " ")
	case c.Base == "main" || c.Base == "dev":
		w.commit = e.Commit
		then = "Its pipeline builds it now; I will say here when it is deployed."
	}
	if !strings.HasPrefix(e.Actor, "agent-") {
		// An agent that merged it with its own account said so already.
		by := "by " + e.Actor
		if (f.Platform != "" && e.Actor == f.Platform) || (e.Agent == agent && e.Actor == person) {
			// Merged for the agent, where the unit's agents decide.
			by = fmt.Sprintf("by %s for you, as the human in the loop is off in %s", agent, c.Unit)
		}
		text := fmt.Sprintf("Your change [%s](%s) (%s/%s#%d) is merged, %s.", c.Title, c.URL, c.Unit, c.Repo, c.Number, by)
		if then != "" {
			text += " " + then
		}
		f.post(ctx, agent, person, text)
	}
	if w.commit != "" || len(w.stacks) > 0 {
		f.waiting = append(f.waiting, w)
	}
}

func (f *Followups) deployed(ctx context.Context, e events.Event) {
	if e.Status != events.StatusOK && e.Status != events.StatusFailed {
		return
	}
	for i := range f.waiting {
		w := &f.waiting[i]
		if e.Unit != w.card.Unit {
			continue
		}
		match := w.commit != "" && e.Repo == w.card.Repo && e.Commit == w.commit
		for _, s := range w.stacks {
			// Its title names the environment: "deployed todo/todo@main at …".
			match = match || strings.Contains(e.Title, " "+s+"@")
		}
		if !match || w.said[e.Title] {
			continue
		}
		w.said[e.Title] = true
		var text string
		if e.Status == events.StatusOK {
			text = fmt.Sprintf("Your change %s (%s/%s#%d) is live", w.card.Title, w.card.Unit, w.card.Repo, w.card.Number)
			if e.Link != "" {
				text += ": " + e.Link
			}
			text += "."
		} else {
			text = fmt.Sprintf("Your change %s (%s/%s#%d) is merged, but deploying it failed: %s", w.card.Title, w.card.Unit, w.card.Repo, w.card.Number, e.Title)
			if d := strings.TrimSpace(e.Detail); d != "" {
				text += "\n\n" + firstLine(d)
			}
			text += "\n\nAsk me to look into it."
		}
		f.post(ctx, w.agent, w.person, text)
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 300 {
		line = textcut.To(line, 300) + "…"
	}
	return line
}

// welcomeText greets the person who made a unit, in their chat with the
// commander, where units are made: where its page is, what they can ask
// for, in words, and where what is proposed waits for them.
func (f *Followups) welcomeText(ns string) string {
	page, where := ns+"'s page in the app", "in the app's inbox, as a change"
	if f.App != "" {
		app := strings.TrimSuffix(f.App, "/")
		page = fmt.Sprintf("%s's page in the app, %s/u/%s,", ns, app, ns)
		where = "in your inbox in the app, " + app + "/inbox"
	}
	return fmt.Sprintf("Welcome to %[1]s, your new unit. %[3]s lists its agents: talk to them there, or ask me here, in words, for example:\n\n"+
		"- make a todo app in %[1]s, where everyone has a list of their own, and put it online as todo\n"+
		"- every Monday at 8, check that todo answers and tell us\n"+
		"- add bob to %[1]s as a member\n"+
		"- give %[1]s a morning brief every weekday, and a retro on Fridays\n"+
		"- have the herald write the news post for our first release\n\n"+
		"The human in the loop is off, as in every new unit: the agents build, merge and deploy what you ask for by themselves, and say what they changed, so you see quickly whether it works. When %[1]s's apps have users or matter, turn it on on its page: from then on, every change waits for you %[2]s, and you merge it with a click.", ns, where, page)
}
