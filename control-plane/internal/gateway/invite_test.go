package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestProposeMember(t *testing.T) {
	members := "# Who may change this unit.\n# admins approve.\nadmins: [dave]\nmembers: [erin]\n"
	env, g := newGit(t)
	env.Unit("todo", []string{"dave"}, []string{"erin"})
	env.Repo("todo", "config", map[string]string{"members.yaml": members})
	ctx := context.Background()

	c, err := g.ProposeMember(ctx, "dave", "todo", "carla", "member", "")
	if err != nil {
		t.Fatal(err)
	}
	ch := env.Get("todo", "config", int64(c.Number))
	proposed, by, title := env.Read("todo", "config", "members.yaml", ch.Head), ch.Author, ch.Title
	r, err := ParseRoster([]byte(proposed))
	if by != "dave" || err != nil || r.Role("carla") != "member" || r.Role("erin") != "member" || r.Role("dave") != "admin" ||
		!strings.HasPrefix(proposed, "# Who may change this unit.\n# admins approve.\n") || title != "Add carla to todo as member" {
		t.Errorf("by %s, #%d %q:\n%s", by, c.Number, title, proposed)
	}
	// erin as admin moves her; one there already, garrison and odd roles are refused.
	if c, err := g.ProposeMember(ctx, "dave", "todo", "erin", "admin", ""); err != nil {
		t.Error(err)
	} else if proposed := env.Read("todo", "config", "members.yaml", env.Get("todo", "config", int64(c.Number)).Head); !strings.Contains(proposed, "erin") {
		t.Errorf("erin:\n%s", proposed)
	} else if r, _ := ParseRoster([]byte(proposed)); r.Role("erin") != "admin" {
		t.Errorf("erin:\n%s", proposed)
	}
	for _, c := range [][3]string{{"todo", "erin", "member"}, {"garrison", "carla", "member"}, {"todo", "carla", "owner"}} {
		if _, err := g.ProposeMember(ctx, "dave", c[0], c[1], c[2], ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", c, err)
		}
	}
}
