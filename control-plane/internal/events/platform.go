package events

import (
	"regexp"
	"strings"

	"garrison/control-plane/internal/gitserver"
)

// The platform's own account works for the agents where a unit's human in
// the loop is off: it merges their changes, which pushes the merge and
// deletes the branch. The Git server names that account in its events; the
// feed names the agent and its person instead, from the line the gateway
// writes into every agent's change, and the account's own work as
// Garrison's.

// AskedBy finds that line: "Asked by alice through research/coder."
var AskedBy = regexp.MustCompile(`(?m)^(?:Changes added, a|A)sked by ([A-Za-z0-9._-]+)(?: \(not in [a-z0-9-]+\))? through ([a-z0-9-]+/[a-z0-9-]+)[,.]`)

// PlatformName is how the feed names the platform's own account.
const PlatformName = "Garrison"

// FromGitFor is FromGit knowing the platform's account (platform; "" for
// none).
func FromGitFor(platform string, g gitserver.Event) []Event {
	es := FromGit(g)
	if platform == "" {
		return es
	}
	for i := range es {
		e := &es[i]
		if e.Actor != platform {
			continue
		}
		rest := strings.TrimPrefix(e.Title, platform+" ")
		if e.Kind == KindPRMerged {
			if m := AskedBy.FindStringSubmatch(g.Body); m != nil {
				person, agent := m[1], m[2]
				e.Actor, e.Agent = person, agent
				e.Title = agent + " " + rest + ", for " + person
				continue
			}
		}
		e.Actor = ""
		if rest != e.Title {
			e.Title = PlatformName + " " + rest
		}
	}
	return es
}
