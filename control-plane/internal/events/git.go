package events

import (
	"fmt"
	"strings"

	"garrison/control-plane/internal/gitserver"
)

// Kinds of events.
const (
	KindPush          = "push"
	KindBranchCreated = "branch-created"
	KindBranchDeleted = "branch-deleted"
	KindRepoCreated   = "repo-created"
	KindRepoDeleted   = "repo-deleted"
	KindPROpened      = "pr-opened"
	KindPRUpdated     = "pr-updated"
	KindPRMerged      = "pr-merged"
	KindPRClosed      = "pr-closed"
	KindPRReopened    = "pr-reopened"
	KindApproved      = "review-approved"
	KindRejected      = "review-rejected"
	KindPipeline      = "pipeline"
	KindApprovalCheck = "approval-check"
	// KindFilesCheck: a pushed commit's files do not parse, or Garrison
	// would refuse them (gitserver.FilesContext). Only failures are told.
	KindFilesCheck    = "files-check"
	KindDeploy        = "deploy"
	KindUndeploy      = "undeploy"
	KindRestore       = "restore"
	KindSnapshot      = "snapshot"      // a snapshot someone asked for
	KindMove          = "move"          // an environment moved to another machine
	KindRename        = "rename"        // a machine renamed
	KindMachine       = "machine"       // a machine's own system updated, or a new version of it is out
	KindMigration     = "migration"     // a migration's steps, in order
	KindJob           = "job"           // a stack's job at a deploy, or a migration's run step
	KindCopy          = "copy"          // a machine's data copied to another
	KindPool          = "pool"          // a pool made on a machine's disks, or refused
	KindDisk          = "disk"          // a disk found that nothing uses
	KindMirror        = "mirror"        // a repo's copy elsewhere, e.g. on GitHub
	KindOffsite       = "offsite"       // every machine's data backed up off-site
	KindVulnerability = "vulnerability" // what runs has a known vulnerability that is urgent
	KindRelease       = "release"       // a new version of Garrison, taken as changes into garrison's repos
	KindConflict      = "conflict"      // a change that conflicts with its base, and what became of it
	KindTransfer      = "transfer"      // an app moved from one unit to another
	KindInterrupted   = "interrupted"   // an agent's turn cut off by a restart of the agent service
	KindAutonomy      = "autonomy"      // who decides in a unit changed, or is proposed to
	KindRoutine       = "routine"
	KindAsk           = "ask" // an agent handed work to another
	KindAlert         = "alert"
	KindSecret        = "secret"   // a secret set or deleted in the app
	KindPeople        = "people"   // an invite or reset link made, a person joined
	KindModel         = "model"    // an agent's model cannot be used: it got the default
	KindQuestion      = "question" // an agent asks a person and waits for the answer
	KindUnit          = "unit"     // a unit is set up
	KindMedia         = "media"    // an agent made pictures or videos into a media library
	KindPost          = "post"     // an agent tells a unit's people something no one asked for now: a routine's report, a brief
	KindLesson        = "lesson"   // an agent learnt something: a sharper ask helped, a skill proposed or merged
)

// ApprovalContext is the check the gateway's approval check posts.
const ApprovalContext = "garrison/approval"

// ChangeLink is a change's card in the app, relative to it.
func ChangeLink(ns, repo string, n int64) string { return fmt.Sprintf("/c/%s/%s/%d", ns, repo, n) }

// FromGit turns one event of the Git server into the feed's; nil for what
// the feed leaves out. Its ID is the key, so reading it twice changes
// nothing.
func FromGit(g gitserver.Event) []Event {
	if g.Unit == "" {
		return nil
	}
	e := Event{Source: SourceGit, Unit: g.Unit, Repo: g.Repo, Actor: g.Actor, Status: StatusInfo,
		Key: fmt.Sprintf("git:%d", g.ID), Link: g.URL}
	if !g.At.IsZero() {
		e.At = g.At
	}
	what := fmt.Sprintf("#%d %s", g.Change, g.Title)
	if g.Change != 0 {
		e.PR, e.Link, e.Commit = int(g.Change), ChangeLink(g.Unit, g.Repo, g.Change), g.After
	}
	switch g.Kind {
	case gitserver.EvPush:
		if g.After == "" {
			return nil
		}
		e.Kind, e.Commit = KindPush, g.After
		e.Title = fmt.Sprintf("%s pushed %s to %s", e.Actor, plural(max(len(g.Commits), 1), "commit"), g.Branch)
		if len(g.Commits) > 0 {
			e.Detail = g.Commits[len(g.Commits)-1]
		}
	case gitserver.EvBranchCreated:
		e.Kind, e.Title = KindBranchCreated, fmt.Sprintf("%s created the branch %s", e.Actor, g.Branch)
	case gitserver.EvBranchDeleted:
		e.Kind, e.Title = KindBranchDeleted, fmt.Sprintf("%s deleted the branch %s", e.Actor, g.Branch)
	case gitserver.EvRepoCreated:
		e.Kind, e.Title = KindRepoCreated, fmt.Sprintf("%s created the repo %s/%s", e.Actor, g.Unit, g.Repo)
	case gitserver.EvRepoDeleted:
		e.Kind, e.Title = KindRepoDeleted, fmt.Sprintf("%s deleted the repo %s/%s", e.Actor, g.Unit, g.Repo)
	case gitserver.EvChangeOpened:
		e.Kind, e.Title = KindPROpened, fmt.Sprintf("%s proposed %s (%s → %s)", e.Actor, what, g.Head, g.Base)
	case gitserver.EvChangeUpdated:
		e.Kind, e.Title = KindPRUpdated, "new commits on "+what
	case gitserver.EvChangeMerged:
		e.Kind, e.Title, e.Status = KindPRMerged, fmt.Sprintf("%s merged %s into %s", e.Actor, what, g.Base), StatusOK
	case gitserver.EvChangeClosed:
		e.Kind, e.Title = KindPRClosed, e.Actor+" closed "+what
	case gitserver.EvApproved:
		e.Kind, e.Title, e.Status, e.Detail = KindApproved, e.Actor+" approved "+what, StatusOK, g.Body
	case gitserver.EvRejected:
		e.Kind, e.Title, e.Detail = KindRejected, e.Actor+" asked for changes to "+what, g.Body
	case gitserver.EvCheck:
		if g.Context == gitserver.FilesContext {
			// Broken files: told, the branch and why; a passing check is
			// no news.
			if g.State != gitserver.Failure {
				return nil
			}
			e.Kind, e.Commit, e.Status = KindFilesCheck, g.After, StatusRefused
			e.Title = fmt.Sprintf("%s pushed files to %s that Garrison cannot read: %s", g.Actor, g.Branch, g.Body)
			e.Key = "files:" + g.Unit + "/" + g.Repo + "@" + g.After
			break
		}
		// Of the other checks, the feed keeps the approval check's
		// verdicts; builds come as builds.
		if g.Context != ApprovalContext || (g.State != "success" && g.State != "failure" && g.State != "error") {
			return nil
		}
		e.Kind, e.Commit, e.Actor = KindApprovalCheck, g.After, ""
		e.Title, e.Status = "approval check: "+g.Body, StatusOK
		if g.State != "success" {
			e.Status = StatusRefused
		}
		// One verdict per commit and outcome, however often it is posted.
		e.Key = "approval:" + g.Unit + "/" + g.Repo + "@" + g.After + ":" + g.State + ":" + g.Body
	case gitserver.EvBuild:
		switch g.State {
		case gitserver.Success:
			e.Status = StatusOK
		case gitserver.Failure, gitserver.Errored:
			e.Status = StatusFailed
		default:
			return nil // the end of a build is news, its start not
		}
		e.Kind, e.Commit, e.Actor = KindPipeline, g.After, ""
		e.Title = fmt.Sprintf("build on %s: %s", g.Branch, g.State)
		e.Key = fmt.Sprintf("build:%s/%s:%d", g.Unit, g.Repo, g.Build)
	default:
		return nil
	}
	switch g.Kind {
	case gitserver.EvChangeOpened, gitserver.EvChangeMerged, gitserver.EvChangeClosed:
		if ls := skillLessons(e, g.Unit, g.Repo, g.Head, g.Body); ls != nil {
			return append([]Event{e}, ls...)
		}
	}
	return []Event{e}
}

// skillLessons are the lessons a skill change of garrison/config tells,
// beside its own event. Opened, an agent may learn a skill: waiting for a
// root admin. Merged, that entry is done and a new one says the agent
// learnt it; closed, the entry says it was not taken. Its branch, from the
// gateway's propose_skill, is skill/<agent>/<skill>-<ms>.
func skillLessons(pr Event, ns, repo, branch, body string) []Event {
	rest, ok := strings.CutPrefix(branch, "skill/")
	agent, skill, _ := strings.Cut(rest, "/")
	if i := strings.LastIndex(skill, "-"); i > 0 {
		skill = skill[:i]
	}
	// garrison/config, the platform's own, named here as events cannot
	// import the gateway.
	if !ok || ns != "garrison" || repo != "config" || agent == "" || skill == "" {
		return nil
	}
	proposed := pr
	proposed.Kind, proposed.Agent, proposed.Detail = KindLesson, "garrison/"+agent, strings.TrimSpace(body)
	proposed.Key = fmt.Sprintf("lesson:%s/%s#%d", ns, repo, pr.PR)
	proposed.Title = fmt.Sprintf("%s may learn the skill %s, proposed in #%d", agent, skill, pr.PR)
	switch pr.Kind {
	case KindPROpened:
		proposed.Status, proposed.Title = StatusWaiting, proposed.Title+": a root admin reviews it"
		return []Event{proposed}
	case KindPRMerged:
		proposed.Status, proposed.Title = StatusOK, proposed.Title+": merged"
		learnt := proposed
		learnt.Key, learnt.Title = proposed.Key+":learnt", fmt.Sprintf("%s learnt the skill %s: %s merged #%d", agent, skill, pr.Actor, pr.PR)
		return []Event{proposed, learnt}
	case KindPRClosed:
		proposed.Status, proposed.Title = StatusInfo, proposed.Title+": "+pr.Actor+" closed it unmerged"
		return []Event{proposed}
	}
	return nil
}

func plural(n int, s string) string {
	if n == 1 {
		return "1 " + s
	}
	return fmt.Sprintf("%d %ss", n, s)
}
