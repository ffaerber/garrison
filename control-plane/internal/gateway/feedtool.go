package gateway

import (
	"context"
	"fmt"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
)

// The feed for agents (read_feed): what happened in a unit, as the
// dashboard's feed shows it to the person the agent works for. The
// commander's morning brief and the herald's announcements start from it.

// Feed lists events; events.Store and events.Lazy have it.
type Feed interface {
	List(ctx context.Context, q events.Query) ([]events.Event, error)
}

// MaxFeedHours is how far back read_feed looks at most: two weeks, a
// weekly retro and some.
const MaxFeedHours = 24 * 14

// readFeed lists what happened in unit over the last hours (24 by default),
// oldest first, as the person (a routine's owner) sees it on the dashboard.
func (t *Tools) readFeed(ctx context.Context, p Person, unit string, hours int) (string, error) {
	if t.Feed == nil {
		return "", refused{"this installation keeps no feed"}
	}
	if err := validOrg(unit); err != nil {
		return "", err
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > MaxFeedHours {
		hours = MaxFeedHours
	}
	v, err := t.Gitea.Visibility(ctx, p.asker())
	if err != nil {
		return "", err
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	list, err := t.Feed.List(ctx, events.Query{Visibility: v, Unit: unit, Since: since, Limit: 400})
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return fmt.Sprintf("Nothing happened in %s in the last %d hours that %s may see.", unit, hours, p.asker()), nil
	}
	return feedText(list, t.Dashboard), nil
}

// feedText is one line per event, oldest first: when, how it went, what,
// for whom and by which agent, and its link.
func feedText(list []events.Event, dashboard string) string {
	var b strings.Builder
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i]
		fmt.Fprintf(&b, "%s %s %s: %s", e.At.UTC().Format("2006-01-02 15:04"), e.Status, e.Kind, strings.TrimSpace(e.Title))
		if e.Actor != "" {
			fmt.Fprintf(&b, " (for %s", e.Actor)
			if e.Agent != "" {
				fmt.Fprintf(&b, ", by %s", e.Agent)
			}
			b.WriteString(")")
		}
		switch {
		case e.Link != "":
			fmt.Fprintf(&b, " %s", e.Link)
		case dashboard != "" && e.ID > 0:
			fmt.Fprintf(&b, " %s/e/%d", dashboard, e.ID)
		}
		b.WriteString("\n")
	}
	return b.String()
}
