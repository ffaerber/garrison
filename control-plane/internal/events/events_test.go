package events

import (
	"context"
	"garrison/control-plane/internal/gitserver"
	"strconv"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func TestFromGit(t *testing.T) {
	type gev = gitserver.Event
	for _, c := range []struct {
		in          gev
		kind, title string
		status      string
		commit      string
		pr          int
	}{
		{gev{ID: 1, Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Actor: "bob", Branch: "main", After: "abc123", Commits: []string{"Heading"}},
			KindPush, "bob pushed 1 commit to main", StatusInfo, "abc123", 0},
		{gev{ID: 2, Kind: gitserver.EvChangeOpened, Unit: "todo", Repo: "app", Actor: "bob", Change: 4, Title: "Our todos", Head: "change/bob-1", Base: "main", After: "h1"},
			KindPROpened, "bob proposed #4 Our todos (change/bob-1 → main)", StatusInfo, "h1", 4},
		{gev{ID: 3, Kind: gitserver.EvChangeMerged, Unit: "todo", Repo: "app", Actor: "carol", Change: 4, Title: "Our todos", Base: "main", After: "m1"},
			KindPRMerged, "carol merged #4 Our todos into main", StatusOK, "m1", 4},
		{gev{ID: 4, Kind: gitserver.EvApproved, Unit: "todo", Repo: "config", Actor: "carol", Change: 2, Title: "Add bob", After: "h2"},
			KindApproved, "carol approved #2 Add bob", StatusOK, "h2", 2},
		{gev{ID: 5, Kind: gitserver.EvBuild, Unit: "todo", Repo: "app", Branch: "main", After: "m1", State: gitserver.Failure, Build: 9},
			KindPipeline, "build on main: failure", StatusFailed, "m1", 0},
		{gev{ID: 6, Kind: gitserver.EvBuild, Unit: "todo", Repo: "app", Branch: "main", After: "m1", State: gitserver.Pending, Build: 9}, "", "", "", "", 0},
		{gev{ID: 7, Kind: gitserver.EvCheck, Unit: "todo", Repo: "config", After: "h2", Context: ApprovalContext, State: "failure", Body: "needs an admin"},
			KindApprovalCheck, "approval check: needs an admin", StatusRefused, "h2", 0},
		{gev{ID: 8, Kind: gitserver.EvCheck, Unit: "todo", Repo: "config", After: "h2", Context: "ci", State: "success"}, "", "", "", "", 0},
		{gev{ID: 10, Kind: gitserver.EvCheck, Unit: "todo", Repo: "config", Actor: "bob", Branch: "main", After: "h3", Context: gitserver.FilesContext, State: gitserver.Failure, Body: "stacks/todo.yaml: not valid YAML: line 29"},
			KindFilesCheck, "bob pushed files to main that Garrison cannot read: stacks/todo.yaml: not valid YAML: line 29", StatusRefused, "h3", 0},
		{gev{ID: 11, Kind: gitserver.EvCheck, Unit: "todo", Repo: "config", After: "h3", Context: gitserver.FilesContext, State: gitserver.Success}, "", "", "", "", 0},
		{gev{ID: 9, Kind: gitserver.EvRepoCreated, Unit: "todo", Repo: "secret", Actor: "alice"},
			KindRepoCreated, "alice created the repo todo/secret", StatusInfo, "", 0},
	} {
		es := FromGit(c.in)
		if c.kind == "" {
			if len(es) != 0 {
				t.Errorf("%s: %+v, want none", c.in.Kind, es)
			}
			continue
		}
		if len(es) != 1 {
			t.Fatalf("%s: %d events", c.in.Kind, len(es))
		}
		e := es[0]
		if e.Kind != c.kind || e.Title != c.title || e.Status != c.status || e.Commit != c.commit || e.PR != c.pr || e.Unit == "" || e.Key == "" {
			t.Errorf("%s: %+v", c.in.Kind, e)
		}
	}
}

// A skill an agent proposes is a lesson beside its change: waiting while
// proposed, then learnt when merged, in the same entry and a new one.
func TestSkillLessons(t *testing.T) {
	ch := func(id int64, kind, actor string) gitserver.Event {
		return gitserver.Event{ID: id, Kind: kind, Unit: "garrison", Repo: "config", Actor: actor, Change: 7, Title: "scout: the skill e2e-sources",
			Body: "It got stuck on paywalls.", Head: "skill/scout/e2e-sources-1764000000000", Base: "main", After: "h7"}
	}
	m := &Memory{}
	opened := FromGit(ch(1, gitserver.EvChangeOpened, "garrison-admin"))
	if len(opened) != 2 || opened[1].Kind != KindLesson || opened[1].Status != StatusWaiting || opened[1].Agent != "garrison/scout" ||
		opened[1].Title != "scout may learn the skill e2e-sources, proposed in #7: a root admin reviews it" || opened[1].Detail != "It got stuck on paywalls." {
		t.Fatalf("opened: %+v", opened)
	}
	for _, e := range opened {
		m.Record(ctx, e)
	}
	for _, e := range FromGit(ch(2, gitserver.EvChangeMerged, "alice")) {
		m.Record(ctx, e)
	}
	var lessons []string
	for _, e := range m.All() {
		if e.Kind == KindLesson {
			lessons = append(lessons, e.Status+" "+e.Title)
		}
	}
	// The proposal stays as it was said; its merge is an event of its own.
	want := []string{"waiting scout may learn the skill e2e-sources, proposed in #7: a root admin reviews it",
		"ok scout may learn the skill e2e-sources, proposed in #7: merged", "ok scout learnt the skill e2e-sources: alice merged #7"}
	if strings.Join(lessons, "|") != strings.Join(want, "|") {
		t.Errorf("lessons:\n%q\nwant\n%q", lessons, want)
	}
	if closed := FromGit(ch(3, gitserver.EvChangeClosed, "alice")); len(closed) != 2 || closed[1].Title != "scout may learn the skill e2e-sources, proposed in #7: alice closed it unmerged" {
		t.Errorf("closed: %+v", closed)
	}
	// Not garrison/config, or not a skill branch: no lesson.
	other := ch(4, gitserver.EvChangeOpened, "bob")
	other.Unit = "todo"
	branch := ch(5, gitserver.EvChangeOpened, "bob")
	branch.Head = "change/scout/x"
	for _, e := range []gitserver.Event{other, branch} {
		if es := FromGit(e); len(es) != 1 {
			t.Errorf("a lesson from %+v", e)
		}
	}
}

// An event never changes: the same key and status again is left out;
// another status is a new event, with what the first said.
func TestAnEventNeverChanges(t *testing.T) {
	m := &Memory{}
	m.Record(ctx, Event{Kind: KindRoutine, Status: StatusRunning, Title: "nightly runs", Key: "r1"})
	m.Record(ctx, Event{Kind: KindRoutine, Status: StatusRunning, Title: "nightly runs", Key: "r1"})
	m.Record(ctx, Event{Kind: KindRoutine, Status: StatusOK, Detail: "all fine", Key: "r1"})
	m.Record(ctx, Event{Kind: KindRoutine, Status: StatusOK, Detail: "all fine", Key: "r1"})
	all := m.All()
	if len(all) != 2 || all[0].Status != StatusRunning || all[0].Detail != "" ||
		all[1].Status != StatusOK || all[1].Title != "nightly runs" || all[1].Detail != "all fine" || all[1].Key != "r1~1" {
		t.Errorf("%+v", all)
	}
}

func TestVisibility(t *testing.T) {
	m := &Memory{}
	m.Record(ctx, Event{Kind: KindDeploy, Title: "system"})
	m.Record(ctx, Event{Kind: KindPush, Unit: "todo", Repo: "app", Title: "public"})
	m.Record(ctx, Event{Kind: KindPush, Unit: "todo", Repo: "secret", Title: "private"})
	m.Record(ctx, Event{Kind: KindRoutine, Unit: "todo", Audience: AudienceMembers, Title: "routine"})
	m.Record(ctx, Event{Kind: KindDeploy, Unit: "todo", Title: "config"})
	titles := func(v Visibility) string {
		es, _ := m.List(ctx, Query{Visibility: v})
		var out []string
		for _, e := range es {
			out = append(out, e.Title)
		}
		return strings.Join(out, ",")
	}
	outsider := Visibility{Repos: map[string]bool{"todo/app": true, "todo/config": true}}
	member := Visibility{Repos: map[string]bool{"todo/app": true, "todo/config": true, "todo/secret": true}, Members: map[string]bool{"todo": true}}
	if got := titles(outsider); got != "config,public,system" {
		t.Errorf("outsider sees %s", got)
	}
	if got := titles(member); got != "config,routine,private,public,system" {
		t.Errorf("member sees %s", got)
	}
	if got := titles(Visibility{All: true}); got != "config,routine,private,public,system" {
		t.Errorf("root admin sees %s", got)
	}
}

func TestRelatedFollowsThePullRequestToItsDeploy(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	m := &Memory{Now: func() time.Time { now = now.Add(time.Second); return now }}
	app := func(e Event) Event { e.Unit, e.Repo = "todo", "app"; return e }
	m.Record(ctx, Event{Kind: KindRoutine, Unit: "todo", Audience: AudienceMembers, StartedBy: "routine todo/developer/nightly", Status: StatusRunning, Key: "r"}) // 1
	m.Record(ctx, app(Event{Kind: "propose_patch", StartedBy: "routine todo/developer/nightly", PR: 7}))                                                           // 2
	m.Record(ctx, app(Event{Kind: KindPROpened, PR: 7, Commit: "h"}))                                                                                              // 3
	m.Record(ctx, app(Event{Kind: KindPRMerged, PR: 7, Commit: "m"}))                                                                                              // 4
	m.Record(ctx, app(Event{Kind: KindPipeline, Commit: "m"}))                                                                                                     // 5
	m.Record(ctx, app(Event{Kind: KindDeploy, Commit: "m"}))                                                                                                       // 6
	m.Record(ctx, app(Event{Kind: KindPush, Commit: "other"}))                                                                                                     // 7
	m.Record(ctx, Event{Kind: KindRoutine, Status: StatusOK, Key: "r"})                                                                                            // 8: its end, an event of its own
	all := Visibility{All: true}
	merged, _, _ := m.Get(ctx, 4, all)
	got, _ := m.Related(ctx, merged, all)
	if ids := idsOf(got); ids != "2 3 4 5 6" {
		t.Errorf("the merge's thread: %s", ids)
	}
	run, _, _ := m.Get(ctx, 1, all)
	got, _ = m.Related(ctx, run, all)
	if ids := idsOf(got); ids != "1 2 3 4 8" {
		t.Errorf("the routine's thread: %s", ids)
	}
}

func idsOf(es []Event) string {
	var s []string
	for _, e := range es {
		s = append(s, strconv.FormatInt(e.ID, 10))
	}
	return strings.Join(s, " ")
}

func TestCleanTrims(t *testing.T) {
	e := Event{Title: "a\n  b " + strings.Repeat("é", 400)}.clean(time.Now())
	if strings.Contains(e.Title, "\n") || len(e.Title) > maxTitle+len("…") || e.Status != StatusInfo {
		t.Errorf("%q", e.Title)
	}
}
