package agents

import (
	"strings"
	"testing"
)

func TestPublishes(t *testing.T) {
	ps, why := ParsePublishes([]byte("- releases: app\n  to: [website]\n- releases: ../x\n  to: [a]\n- releases: docs\n"))
	if len(ps) != 1 || len(why) != 2 {
		t.Fatalf("%v %v", ps, why)
	}
	if !PublishesReleases(ps, "app", "website") || PublishesReleases(ps, "app", "shop") || PublishesReleases(ps, "docs", "website") {
		t.Error("who gets what")
	}
	if _, why := ParsePublishes([]byte("releases: app")); len(why) != 1 {
		t.Errorf("not a list: %v", why)
	}
}

func TestOnReleaseRoutines(t *testing.T) {
	ok := []Routine{{Name: "news", Owner: "bob", Task: "t", OnRelease: &Release{Unit: "todo", Repo: "app"}}}
	if _, why := checkRoutines(ok); len(why) != 0 {
		t.Errorf("%v", why)
	}
	bad := []Routine{{Name: "news", Owner: "bob", Task: "t", OnRelease: &Release{Unit: "todo"}}}
	if _, why := checkRoutines(bad); len(why) != 1 || !strings.Contains(why[0], "on_release") {
		t.Errorf("%v", why)
	}
	two := []Routine{{Name: "news", Owner: "bob", Task: "t", Raw: "1h", OnRelease: &Release{Repo: "app"}}}
	if _, why := checkRoutines(two); len(why) == 0 {
		t.Error("two triggers accepted")
	}
}

func TestOnCheckRoutines(t *testing.T) {
	ok := []Routine{{Name: "fix", Owner: "bob", Task: "t", OnCheck: &Check{Repo: "config"}}}
	if _, why := checkRoutines(ok); len(why) != 0 {
		t.Errorf("%v", why)
	}
	bad := []Routine{{Name: "fix", Owner: "bob", Task: "t", OnCheck: &Check{}}}
	if _, why := checkRoutines(bad); len(why) != 1 || !strings.Contains(why[0], "on_check") {
		t.Errorf("%v", why)
	}
	two := []Routine{{Name: "fix", Owner: "bob", Task: "t", Raw: "1h", OnCheck: &Check{Repo: "config"}}}
	if _, why := checkRoutines(two); len(why) == 0 {
		t.Error("two triggers accepted")
	}
	if got := (Agent{Routines: ok}).WorksOn(); len(got) != 1 || got[0] != "config" {
		t.Errorf("works on %v", got)
	}
}

func TestPublishedShares(t *testing.T) {
	ps, why := ParsePublishes([]byte("- share: movies\n  to: [cinema]\n- share: models\n  to: [\"*\"]\n  write: true\n- releases: app\n  to: [site]\n"))
	if len(why) != 0 || len(ps) != 3 {
		t.Fatalf("%v %v", ps, why)
	}
	for _, c := range []struct {
		share, unit string
		ok, write   bool
	}{{"movies", "cinema", true, false}, {"movies", "ai", false, false}, {"models", "ai", true, true}, {"app", "site", false, false}} {
		if ok, write := PublishesShare(ps, c.share, c.unit); ok != c.ok || write != c.write {
			t.Errorf("%s to %s: %v %v", c.share, c.unit, ok, write)
		}
	}
	if !PublishesReleases(ps, "app", "site") || PublishesReleases(ps, "movies", "cinema") {
		t.Error("releases")
	}
	if _, why := ParsePublishes([]byte("- share: movies\n  releases: app\n  to: [a]\n- releases: app\n  write: true\n  to: [a]\n- share: Movies!\n  to: [a]\n")); len(why) != 3 {
		t.Errorf("why: %v", why)
	}
}

func TestOnEventRoutines(t *testing.T) {
	if _, why := checkRoutines([]Routine{{Name: "a", Owner: "bob", Task: "t", OnEvent: &EventMatch{Kind: "deploy"}}}); len(why) != 0 {
		t.Errorf("%v", why)
	}
	for _, bad := range []*EventMatch{{}, {Kind: "routine"}, {Kind: "Deploy!"}} {
		if _, why := checkRoutines([]Routine{{Name: "a", Owner: "bob", Task: "t", OnEvent: bad}}); len(why) != 1 {
			t.Errorf("%+v: %v", bad, why)
		}
	}
}
