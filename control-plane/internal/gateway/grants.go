package gateway

// Agents' own accounts and grants. By default an agent acts as the person
// talking to it. A unit can give an agent rights of its own there in
// grants.yaml of its config, used only for requests of the groups each
// grant names, with an account of its own in the Git server. See docs/agents.md.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/runner"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
)

// AgentAccount is the Git server account of an agent: agent-<unit>-<name>,
// or a hash of it where that is longer than an account name may be.
func AgentAccount(a *agents.Agent) string {
	name := "agent-" + a.Unit + "-" + a.Name
	if len(name) <= 40 {
		return name
	}
	sum := sha256.Sum256([]byte(a.ID()))
	return "agent-" + hex.EncodeToString(sum[:8])
}

// AccountPrefix starts the full name of every agent account, which is how
// the gateway knows them.
const AccountPrefix = "Agent "

// ServiceKey is what the agent service shows the gateway to say who a run
// is for and what started it, and to run without a person. Both derive it
// from the admin password they hold, so no further secret is needed.
func ServiceKey(adminPassword string) string {
	m := hmac.New(sha256.New, []byte(adminPassword))
	m.Write([]byte("garrison agent service v1"))
	return hex.EncodeToString(m.Sum(nil))
}

// Role is a person's role in a unit, from its members.yaml on main:
// admin, member or "". In garrison, which has none, root admins are its
// admins.
func (g *Git) Role(ctx context.Context, ns, person string) (string, error) {
	if err := validOrg(ns); err != nil {
		return "", err
	}
	if ns == PlatformUnit {
		if admin, err := g.IsAdmin(ctx, person); err != nil || !admin {
			return "", err
		}
		return "admin", nil
	}
	raw, found, err := g.raw(ctx, "", ns, ConfigRepo, MembersFile, "main")
	if err != nil || !found {
		return "", err
	}
	r, err := ParseRoster([]byte(raw))
	if err != nil {
		return "", err
	}
	return r.Role(person), nil
}

// role is the role grants are checked against: that of the person asking,
// or of a routine's owner in a run without a person. Root admins are
// admins everywhere.
func (t *Tools) role(ctx context.Context, p Person, ns string) (string, error) {
	who := p.Name
	if p.Unattended {
		who = p.Owner
	} else if p.Admin {
		return "admin", nil
	}
	return t.Git.Role(ctx, ns, who)
}

// asker names who a change was for, in pull requests and logs.
func (p Person) asker() string {
	if p.Unattended {
		return p.Owner
	}
	return p.Name
}

// CanUse tells whether p may talk to agent: anyone, unless it is private
// (AgentPrivate); then the people of its unit and root admins.
func (g *Git) CanUse(ctx context.Context, a *agents.Agent, p Person) (bool, error) {
	if a == nil || p.Admin || p.Unattended {
		return true, nil
	}
	private, err := g.AgentPrivate(ctx, a)
	if err != nil || !private {
		return !private, err
	}
	role, err := g.Role(ctx, a.Unit, p.Name)
	return role != "", err
}

// refused is a refusal the agent should read as it is, with what would be
// needed.
type refused struct{ msg string }

// ChecksRun is in merge_change's refusal when only checks that have not
// ended hold a merge back: the agent service then waits for them and asks
// again (agentapi's mergeWhenGreen).
const ChecksRun = "its checks have not ended"

// ended tells whether a check's state is final.
func ended(state string) bool {
	return state == gitserver.Success || state == gitserver.Failure || state == gitserver.Errored
}

// notGreen is the refusal of a merge whose check (what) is in state at sha.
func notGreen(what, state, sha, fix string) error {
	if !ended(state) && !strings.HasPrefix(state, "not started (") {
		return refused{fmt.Sprintf("%s: %s is %s on %.12s", ChecksRun, what, state, sha)}
	}
	return refused{fmt.Sprintf("%s is %s on %.12s: %s", what, state, sha, fix)}
}

func (r refused) Error() string { return "not allowed: " + r.msg }

// instance is the agent as it works in org, with the grants org gives it:
// agent itself if it works there, else its instance in org, for a person
// who asked elsewhere (e.g. in a private chat). A run without a person
// keeps to its own unit.
func (t *Tools) instance(ctx context.Context, p Person, agent *agents.Agent, org string) (*agents.Agent, error) {
	if agent == nil || agent.Unit == org || p.Unattended || validOrg(org) != nil {
		return agent, nil
	}
	list, _, err := t.Git.Agents(ctx, org, "main")
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == agent.Name {
			return &list[i], nil
		}
	}
	return agent, nil
}

// proposer decides as whom a proposal to org/repo is made: the person, if
// they may write to it; else the agent's account, if one of its grants
// lets it propose there for them.
func (t *Tools) proposer(ctx context.Context, p Person, agent *agents.Agent, org, repo string) (as string, viaAgent bool, err error) {
	if !p.Unattended {
		err := t.Git.CanWrite(ctx, p.Name, org, repo)
		if err == nil {
			return p.Name, false, nil
		}
		if !errors.Is(err, ErrForbidden) {
			return "", false, err
		}
	}
	if agent != nil && agent.Unit == org {
		if err := t.mayRead(ctx, p, org, repo); err != nil {
			return "", false, err
		}
		role, err := t.role(ctx, p, org)
		if err != nil {
			return "", false, err
		}
		if _, ok := agent.GrantFor(repo, "", agents.LevelPropose, role, p.Unattended); ok {
			return AgentAccount(agent), true, nil
		}
	}
	if p.Unattended && agent != nil && agent.Unit == org {
		// Where agents decide, a routine proposes without a grant, by the
		// platform's account, naming the agent and its owner.
		if auto, err := t.Git.Autonomy(ctx, org); err != nil {
			return "", false, err
		} else if auto.Agents() {
			return t.Git.User, true, nil
		}
	}
	if p.Unattended {
		return "", false, refused{fmt.Sprintf("this run has no person, and %s has no grant with unattended: true to propose in %s/%s", agentID(agent), org, repo)}
	}
	return "", false, refused{fmt.Sprintf("%s may not write to %s/%s, and %s has no grant that lets it propose there for them. Say so; an admin of %s can add a grant in %s of %s/config", p.Name, org, repo, agentID(agent), org, agents.GrantsFile, org)}
}

// newBranch is the branch of a new proposal: change/<person>-<ms> when made
// as the person, agent/<agent>/<person>-<ms> when made by the agent's
// account, public/<agent>/<person>-<ms> for a public agent's either way.
func newBranch(p Person, agent *agents.Agent, viaAgent bool) string {
	ms := time.Now().UnixNano() / 1e6
	if agent != nil && agent.Public {
		return fmt.Sprintf("%s%s-%d", publicBranch(agent), p.asker(), ms)
	}
	if viaAgent {
		return fmt.Sprintf("%s%s-%d", agent.Branch(), p.asker(), ms)
	}
	return fmt.Sprintf("%s%s-%d", ChangeBranch, p.Name, ms)
}

// publicBranch is the prefix of a public agent's branches.
func publicBranch(a *agents.Agent) string { return PublicBranch + a.Name + "/" }

// askedBy is the line the gateway writes into an agent's pull requests,
// and into a comment for each later addition, naming whom it was for.
func askedBy(p Person, agent *agents.Agent, role string) string {
	who := p.asker()
	if role == "" && !p.Unattended {
		who += " (not in " + agent.Unit + ")"
	}
	via := agent.ID()
	if p.Unattended {
		via += ", " + p.StartedBy + ", with nobody watching"
	} else if p.StartedBy != "" && p.StartedBy != "person" {
		via += ", " + p.StartedBy
	}
	return fmt.Sprintf("Asked by %s through %s.", who, via)
}

var askedByLine = regexp.MustCompile(`(?m)^(?:Changes added, a|A)sked by ([A-Za-z0-9._-]+)`)

// mergeChange merges a pull request with the agent's account, if a grant
// covers its base branch for the person and its checks are green.
func (t *Tools) mergeChange(ctx context.Context, p Person, agent *agents.Agent, org, repo string, number int) (string, error) {
	if agent == nil {
		return "", refused{"only agents with a grant merge"}
	}
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	if org != agent.Unit {
		return "", refused{fmt.Sprintf("%s has grants only in %s", agent.ID(), agent.Unit)}
	}
	if number <= 0 {
		return "", fmt.Errorf("%w: the pull request's number is missing", ErrInvalid)
	}
	// A routine running a chain of command: the chain says the most it may
	// do with its pull requests.
	switch {
	case p.Merge == agents.MergeReview:
		return "", refused{"this chain's pull requests are for people to review (merge: review in its chain): leave it open and give its link"}
	case p.Merge == agents.MergeAsk && !p.Answered:
		return "", refused{fmt.Sprintf("this chain merges only after its owner agrees (merge: ask in its chain): ask %s with ask_person first, giving the link, and merge once they say yes", p.Owner)}
	}
	if err := t.mayRead(ctx, p, org, repo); err != nil {
		return "", err
	}
	g := t.Git
	pr, err := g.Git.Change(ctx, org, repo, int64(number))
	if notFound(err) {
		return "", fmt.Errorf("%w: there is no change %s/%s#%d", ErrInvalid, org, repo, number)
	} else if err != nil {
		return "", err
	}
	switch {
	case pr.State == gitserver.Merged:
		return fmt.Sprintf("%s/%s#%d is merged already.", org, repo, number), nil
	case strings.HasPrefix(pr.Head, PublicBranch):
		return "", refused{fmt.Sprintf("%s/%s#%d speaks for %s in public: a person always merges it, even with the human in the loop off. Leave it open and give its link", org, repo, number, org)}
	case pr.State != gitserver.Open:
		return "", refused{fmt.Sprintf("%s/%s#%d is closed", org, repo, number)}
	case !strings.HasPrefix(pr.Head, ChangeBranch) && !strings.HasPrefix(pr.Head, agent.Branch()):
		return "", refused{fmt.Sprintf("agents merge only proposals (branches %s... and %s...), not %s", ChangeBranch, agent.Branch(), pr.Head)}
	}
	// Opening an app to people without an account is a person's to confirm,
	// whatever the agent's grants and whoever decides in the unit.
	if repo == ConfigRepo {
		files, err := g.pullFiles(ctx, org, repo, number)
		if err != nil {
			return "", err
		}
		opens, err := g.openings(ctx, org, files, pr.HeadSHA)
		if err != nil {
			return "", err
		}
		if len(opens) > 0 {
			return "", refused{fmt.Sprintf("%s/%s#%d: %s. A person always confirms that, even with the human in the loop off: leave it open, say plainly who could open the app then, and give its link for an admin of %s to merge", org, repo, number, strings.Join(opens, "; "), org)}
		}
	}
	role, err := t.role(ctx, p, org)
	if err != nil {
		return "", err
	}
	grant, ok := agent.GrantFor(repo, pr.Base, agents.LevelMerge, role, p.Unattended)
	// Where the unit's agents decide (autonomy.yaml), any agent working
	// there merges for its people, its code and its config: the platform's
	// account makes the merge, naming the agent and whom it was for.
	decided := false
	if !ok && role != "" {
		auto, err := g.Autonomy(ctx, org)
		if err != nil {
			return "", err
		}
		if auto.Agents() {
			decided, ok = true, true
			grant = agents.Grant{Agent: agent.Name, Repo: repo, Branch: pr.Base, Level: agents.LevelAutonomous}
			if repo == ConfigRepo {
				keep, err := g.peopleKeep(ctx, org, number)
				if err != nil {
					return "", err
				}
				if len(keep) > 0 {
					return "", refused{fmt.Sprintf("%s always wait for a person, even with the human in the loop off: leave it open for an admin of %s, and give its link", strings.Join(keep, ", "), org)}
				}
				if passed, st, err := g.approvalPassed(ctx, org, pr.HeadSHA); err != nil {
					return "", err
				} else if !passed {
					if st == "not run yet" {
						return "", notGreen("the approval check", st, pr.HeadSHA, "")
					}
					return "", refused{fmt.Sprintf("its approval check is not green (%s)", st)}
				}
			}
		}
	}
	if !ok {
		return "", refused{fmt.Sprintf("%s has no grant to merge into %s of %s/%s for %s (role: %s%s). Say so: a person allowed to merges it, or an admin of %s adds a grant in %s of %s/config",
			agent.ID(), pr.Base, org, repo, p.asker(), roleName(role), map[bool]string{true: ", with nobody watching"}[p.Unattended], org, agents.GrantsFile, org)}
	}
	if agents.Rank(grant.Level) < agents.Rank(agents.LevelAutonomous) && slices.Contains(agents.Deploying, pr.Base) {
		return "", refused{"a merge into " + pr.Base + " deploys, which needs autonomous"}
	}
	// A system stack that updates itself: versions, and nothing else.
	if grant.Images {
		if err := t.onlyImageUpdates(ctx, org, repo, pr); err != nil {
			return "", err
		}
	}
	// Green checks.
	if len(grant.Checks) > 0 {
		checks, err := g.Git.Checks(ctx, org, repo, pr.HeadSHA)
		if err != nil {
			return "", err
		}
		for _, want := range grant.Checks {
			state := "missing"
			for _, s := range checks {
				if s.Context == want {
					state = s.State
				}
			}
			if state != "success" {
				return "", notGreen("the check "+want, state, pr.HeadSHA, "read why (build_log for a build), and fix it on the same branch")
			}
		}
	}
	// Where the agents decide, nobody looks at it either: code with a
	// pipeline is merged only once its build passed.
	if decided && repo != ConfigRepo {
		if ok, state, err := g.buildPassed(ctx, org, repo, pr); err != nil {
			return "", err
		} else if !ok {
			return "", notGreen("its build", state, pr.HeadSHA, "an agent merges only once it passed: read why with build_log, and fix it on the same branch")
		}
	}
	// Pushed from outside, and nobody of Garrison's people looks at it here:
	// an agent's reading stands between it and main (agentapi.Reviews).
	if pr.Outside && (decided || p.Unattended || p.Merge == agents.MergeAuto) {
		state, err := g.CommitStatus(ctx, org, repo, pr.HeadSHA, gitserver.ReviewContext)
		if err != nil {
			return "", err
		}
		switch state {
		case gitserver.Success:
		case "", gitserver.Pending:
			return "", notGreen("the review of what was pushed from outside", gitserver.Pending, pr.HeadSHA, "")
		default:
			return "", refused{fmt.Sprintf("%s/%s#%d was pushed from outside, and the review found something serious in it (the check %s says what): leave it open and give its link, a person decides", org, repo, number, gitserver.ReviewContext)}
		}
	}
	// A chain merging by itself (merge: auto) merges code only once its
	// pipeline passed on the proposal: nobody looked at it, so the tests
	// are what stands between it and main.
	// (A system stack has none: imageUpdates and the deployer's way back
	// stand there instead.)
	if p.Merge == agents.MergeAuto && repo != ConfigRepo && !grant.Images {
		if ok, state, err := g.commitGreen(ctx, org, repo, pr.HeadSHA); err != nil {
			return "", err
		} else if !ok {
			return "", notGreen("its pipeline", state, pr.HeadSHA, "this chain merges by itself only once it passed: read why with build_log, fix it on the same branch, or close it and say why")
		}
	}
	// Whose work it is: the pull request's author, if a person, everyone
	// named by an "Asked by" line, and everyone who pushed to its branch. Someone else's work needs an approval by
	// someone who did not ask for it, so nobody puts another's unreviewed
	// work live through an agent.
	// An agent's account is known by being one of this unit's, not by
	// its name: a person may be called agent-something too.
	accounts := []string{AgentAccount(agent)}
	list, _, err := g.Agents(ctx, org, "main")
	if err != nil {
		return "", err
	}
	for _, a := range list {
		accounts = append(accounts, AgentAccount(&a))
	}
	askers := []string{}
	if !slices.Contains(accounts, pr.Author) {
		askers = append(askers, pr.Author)
	}
	// And whoever pushed to its branch themselves, past the gateway.
	pushed, err := g.Pushers(ctx, org, repo)
	if err != nil {
		return "", err
	}
	for _, who := range pushed[pr.Head] {
		if !slices.Contains(accounts, who) && !slices.Contains(askers, who) {
			askers = append(askers, who)
		}
	}
	texts := []string{pr.Body}
	for _, c := range pr.Comments {
		texts = append(texts, c.Body)
	}
	for _, s := range texts {
		for _, m := range askedByLine.FindAllStringSubmatch(s, -1) {
			if !slices.Contains(askers, m[1]) {
				askers = append(askers, m[1])
			}
		}
	}
	others := slices.DeleteFunc(slices.Clone(askers), func(n string) bool { return n == p.asker() })
	if len(others) > 0 && !decided { // where agents decide, nobody approves
		approved := slices.ContainsFunc(latestReviews(pr.Reviews), func(r gitserver.Review) bool {
			return r.State == gitserver.Approved && !r.Dismissed && r.Commit == pr.HeadSHA && !slices.Contains(askers, r.Author)
		})
		if !approved {
			return "", refused{fmt.Sprintf("this change holds work asked for by %s; it needs an approval by someone who did not ask for it before an agent merges it", strings.Join(others, ", "))}
		}
	}
	account := AgentAccount(agent)
	msg := fmt.Sprintf("Merge %s/%s#%d\n\n%s", org, repo, number, askedBy(p, agent, role))
	if decided {
		account = ""
		msg += fmt.Sprintf("\nMerged by %s itself: the human in the loop is off in %s (%s).", agent.ID(), org, agents.AutonomyFile)
	}
	// The server checks whether it merges cleanly, and that its head is
	// still what was checked here.
	if _, err := g.as(account).Merge(ctx, org, repo, int64(number), gitserver.MergeIn{Message: fmt.Sprintf("Merge #%d\n\n%s", number, msg), Head: pr.HeadSHA}); err != nil {
		switch {
		case errors.Is(err, gitserver.ErrForbidden):
			return "", refused{fmt.Sprintf("the Git server refused the merge by %s; its account may not be set up yet (the gateway sets it up within a minute of the grant): %v", account, err)}
		case strings.HasSuffix(err.Error(), "cannot be merged: "+gitserver.NotEnded):
			return "", notGreen("its build", gitserver.Pending, pr.HeadSHA, "")
		case errors.Is(err, gitserver.ErrConflict):
			return "", refused{fmt.Sprintf("%s/%s#%d cannot be merged now: %v", org, repo, number, err)}
		}
		return "", err
	}
	out := fmt.Sprintf("Merged %s/%s#%d into %s with the account %s. %s", org, repo, number, pr.Base, account, askedBy(p, agent, role))
	if decided {
		out = fmt.Sprintf("Merged %s/%s#%d into %s: the human in the loop is off in %s, so no person had to approve it. %s Say what you merged, with its link.", org, repo, number, pr.Base, org, askedBy(p, agent, role))
	}
	if grant.Level == agents.LevelAutonomous {
		out += fmt.Sprintf(" The deployer deploys %s once its pipeline has built the image, usually within minutes.", pr.Base)
	}
	return out + "\n" + pr.URL, nil
}

func roleName(r string) string {
	if r == "" {
		return "not in the unit"
	}
	return r
}

// proposePatch proposes a patch as the person, or with the agent's account
// where only a grant allows it.
func (t *Tools) proposePatch(ctx context.Context, p Person, agent *agents.Agent, a args) (string, error) {
	if err := validOrg(a.Unit); err != nil {
		return "", err
	}
	if err := validRepo(a.Repo); err != nil {
		return "", err
	}
	as, viaAgent, err := t.proposer(ctx, p, agent, a.Unit, a.Repo)
	if err != nil {
		return "", err
	}
	pp := Proposal{
		Org: a.Unit, Repo: a.Repo, Base: a.Base, Branch: a.Branch,
		Fresh: newBranch(p, agent, viaAgent), Prefixes: []string{ChangeBranch},
		Patch: a.Patch, Title: a.Title, Description: a.Description,
	}
	if agent != nil && agent.Public {
		// Only to its own public changes, never to one an agent may merge.
		pp.Prefixes = []string{publicBranch(agent)}
	} else if agent != nil {
		pp.Prefixes = append(pp.Prefixes, agent.Branch())
	}
	if agent != nil {
		role := "member"
		if viaAgent {
			if role, err = t.role(ctx, p, a.Unit); err != nil {
				return "", err
			}
		}
		pp.Note = askedBy(p, agent, role)
	}
	c, branch, err := t.Git.ProposePatch(ctx, as, pp)
	if err != nil {
		return "", err
	}
	if err := t.checkPatched(ctx, as, c, branch, a.Branch == "", a.Patch); err != nil {
		return "", err
	}
	by := ""
	if viaAgent {
		by = fmt.Sprintf(" It is by the agent's account %s, for %s.", as, p.asker())
	}
	next := "Nothing is changed yet: a person allowed to merge must review and merge it."
	if agent != nil && slices.ContainsFunc(agent.Grants, func(g agents.Grant) bool {
		return g.Repo == a.Repo && agents.Rank(g.Level) >= agents.Rank(agents.LevelMerge)
	}) && slices.Contains(agent.Tools, "merge_change") {
		next = "Nothing is changed yet. If the person wants it live and one of your grants covers it, merge it with merge_change once its checks pass; otherwise a person merges it."
	}
	return fmt.Sprintf("Change %s/%s#%d now holds the patch, on branch %s.%s\nBranch: %s\n%s\n%s", c.Unit, c.Repo, c.Number, branch, by, branch, next, t.links(c)), nil
}

// BranchHead is the commit a branch points at, as the admin; "" if there
// is no such branch.
func (g *Git) BranchHead(ctx context.Context, org, repo, branch string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	branches, err := g.Git.Branches(ctx, org, repo)
	if err != nil {
		return "", err
	}
	for _, b := range branches {
		if b.Name == branch {
			return b.SHA, nil
		}
	}
	return "", nil
}

// ChangedFiles are the files the commits from base to head changed, as
// the platform.
func (g *Git) ChangedFiles(ctx context.Context, org, repo, base, head string) ([]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	c, err := g.Git.Compare(ctx, org, repo, base, head)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range c.Files {
		out = append(out, f.Path)
	}
	return out, nil
}

var patchedFile = regexp.MustCompile(`(?m)^diff --git a/(\S+) b/(\S+)$`)

// filesFailure is why the Git server's check garrison/files failed on the
// head of change c; "" if it passed or has not run.
func (t *Tools) filesFailure(ctx context.Context, c Change) (string, error) {
	out, err := t.Git.Git.Change(ctx, c.Unit, c.Repo, int64(c.Number))
	if err != nil {
		return "", err
	}
	for _, ck := range out.Status.Checks {
		if ck.Context == gitserver.FilesContext && ck.State == gitserver.Failure {
			return "the check " + gitserver.FilesContext + " failed: " + ck.Description, nil
		}
	}
	return "", nil
}

// checkPatched checks grants.yaml and routines.yaml of a unit's config
// as a patch left them on its branch, as the approval check will, and
// where the stacks it changed would run. One that would be refused is taken
// back: a new change is closed and its branch deleted; one added to is
// left, and the agent hears what to fix.
func (t *Tools) checkPatched(ctx context.Context, as string, c Change, branch string, fresh bool, patch string) error {
	// Every repo: the Git server's check of the files, garrison/files.
	broken, err := t.filesFailure(ctx, c)
	if err != nil {
		return err
	}
	config := c.Repo == ConfigRepo && c.Unit != PlatformUnit
	if !config && broken == "" {
		return nil
	}
	var paths, stackPaths []string
	for _, m := range patchedFile.FindAllStringSubmatch(patch, -1) {
		if !config {
			break
		}
		for _, p := range m[1:] {
			switch {
			case (p == agents.GrantsFile || p == agents.RoutinesFile) && !slices.Contains(paths, p):
				paths = append(paths, p)
			case (strings.HasPrefix(p, stack.Dir+"/") || strings.HasPrefix(p, stack.MigrationDir+"/")) && strings.HasSuffix(p, ".yaml") && !slices.Contains(stackPaths, p):
				stackPaths = append(stackPaths, p)
			}
		}
	}
	var problems []string
	if len(paths) > 0 {
		slices.Sort(paths)
		more, err := t.bindingProblems(ctx, configFiles{g: t.Git, ns: c.Unit, ref: branch}, paths)
		if err != nil {
			return err
		}
		problems = append(problems, more...)
	}
	invalid := false
	if len(stackPaths) > 0 {
		at := configFiles{g: t.Git, ns: c.Unit, ref: branch}
		files := map[string]string{}
		for _, p := range stackPaths {
			data, err := at.Read(ctx, p)
			if err != nil {
				continue
			}
			files[p] = data
			// The deployer's own parse, as propose_change has it.
			if name, ok := stackName(p); ok {
				s, err := stack.ParseIn([]byte(data), c.Unit, name)
				if err != nil {
					problems = append(problems, fmt.Sprintf("%s: %v", p, err))
					paths = append(paths, p)
					invalid = true
				} else if why := withoutHealth(s); why != "" {
					problems = append(problems, p+" "+why)
					paths = append(paths, p)
					invalid = true
				}
			}
		}
		if !invalid {
			own, more, err := migrationProblems(ctx, at, c.Unit, parsedStacks(c.Unit, files))
			if err != nil {
				return err
			}
			if len(more) == 0 {
				more = t.Git.placeProblems(ctx, c.Unit, parsedStacks(c.Unit, files), own)
			}
			problems = append(problems, more...)
			if len(more) > 0 {
				paths = append(paths, stackPaths...)
			}
		}
	}
	if broken != "" && len(problems) == 0 {
		// What the config's own checks above did not say already.
		problems = append(problems, broken)
		paths = append(paths, "its files")
	}
	if len(problems) == 0 {
		return nil
	}
	what := fmt.Sprintf("%s would be refused: %s", strings.Join(paths, " and "), strings.Join(problems, "; "))
	hint := "put a task or any text with a colon in double quotes"
	if invalid {
		hint = "write the stack as the app's README shows it, with the field the error names fixed"
	} else if len(stackPaths) > 0 && slices.Contains(paths, stackPaths[0]) {
		hint = "tell the person why in plain words, offer them the ways out (suggest them as next steps), and propose the one they choose"
	}
	if !fresh {
		return fmt.Errorf("%w: change %s/%s#%d holds the patch now, but %s. Fix it with another patch on branch %s; %s", ErrInvalid, c.Unit, c.Repo, c.Number, what, branch, hint)
	}
	err = fmt.Errorf("%w: %s, so the change was taken back. Fix it and propose it again; %s", ErrInvalid, what, hint)
	git := t.Git.as(as)
	if cerr := git.CloseChange(ctx, c.Unit, c.Repo, int64(c.Number)); cerr != nil {
		return fmt.Errorf("%w (change %s/%s#%d holds it; closing it failed: %v)", err, c.Unit, c.Repo, c.Number, cerr)
	}
	git.DeleteBranch(ctx, c.Unit, c.Repo, branch)
	return err
}

// stackName is the name of a stack file, stacks/<name>.yaml.
func stackName(path string) (string, bool) {
	name, ok := strings.CutPrefix(path, stack.Dir+"/")
	if !ok {
		return "", false
	}
	name, ok = strings.CutSuffix(name, ".yaml")
	return name, ok && name != "" && !strings.Contains(name, "/")
}

// Release is a repo's release: its newest tag.
type Release struct {
	Tag, Name, Notes, URL string
}

// LatestRelease is a repo's newest tag, as the platform; a zero Release
// if it has none.
func (g *Git) LatestRelease(ctx context.Context, org, repo string) (Release, error) {
	if err := validOrg(org); err != nil {
		return Release{}, err
	}
	if err := validRepo(repo); err != nil {
		return Release{}, err
	}
	tags, err := g.Git.Tags(ctx, org, repo)
	if notFound(err) || (err == nil && len(tags) == 0) {
		return Release{}, nil
	}
	if err != nil {
		return Release{}, err
	}
	t := tags[0]
	r, _ := g.Git.Repo(ctx, org, repo)
	url := ""
	if r != nil {
		url = r.URL + "/tags/" + t.Name
	}
	return Release{Tag: t.Name, Name: t.Name, Notes: t.Message, URL: url}, nil
}

// ReleasesSince are a repo's tags newer than prev, newest first, at most
// max: every release since the last look, not only the newest, so two made
// between two looks both reach a routine. With prev not among them (gone,
// or none yet), only the newest.
func (g *Git) ReleasesSince(ctx context.Context, org, repo, prev string, max int) ([]Release, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	tags, err := g.Git.Tags(ctx, org, repo)
	if notFound(err) || (err == nil && len(tags) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n := slices.IndexFunc(tags, func(t gitserver.TagInfo) bool { return t.Name == prev })
	if prev == "" { // none before: every one is new
		n = len(tags)
	} else if n < 0 { // prev is gone: how many came since cannot be told
		n = 1
	}
	n = min(n, max)
	url := ""
	if r, _ := g.Git.Repo(ctx, org, repo); r != nil {
		url = r.URL + "/tags/"
	}
	var out []Release
	for _, t := range tags[:n] {
		u := ""
		if url != "" {
			u = url + t.Name
		}
		out = append(out, Release{Tag: t.Name, Name: t.Name, Notes: t.Message, URL: u})
	}
	return out, nil
}

// Publishes is a unit's publishes.yaml, what it lets other units use;
// entries that are wrong are left out.
func (g *Git) Publishes(ctx context.Context, org string) ([]agents.Publish, error) {
	data, err := g.File(ctx, org, "config", agents.PublishesFile)
	if err != nil || data == "" {
		return nil, err
	}
	ps, _ := agents.ParsePublishes([]byte(data))
	return ps, nil
}

// FailedCheck is a check that fails on an open pull request.
type FailedCheck struct {
	Number             int
	SHA, Title, URL    string
	Author, Check, Why string
}

// FailedChecks are the open pull requests of org/repo whose head commit
// has the commit status check failing, as the admin.
func (g *Git) FailedChecks(ctx context.Context, org, repo, check string) ([]FailedCheck, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	prs, err := g.Git.Changes(ctx, org, repo, gitserver.ChangeQuery{})
	if err != nil {
		return nil, err
	}
	var out []FailedCheck
	for _, pr := range prs {
		checks, err := g.Git.Checks(ctx, org, repo, pr.HeadSHA)
		if err != nil {
			return nil, err
		}
		for _, s := range checks {
			if s.Context == check && (s.State == gitserver.Failure || s.State == gitserver.Errored) {
				f := FailedCheck{Number: int(pr.Number), SHA: pr.HeadSHA, Title: pr.Title, URL: pr.URL,
					Author: pr.Author, Check: check, Why: s.Description}
				if check == ApprovalContext {
					// The check is cut short; its comment has it whole.
					if full, err := g.failureComment(ctx, org, repo, int(pr.Number), pr.HeadSHA); err == nil && full != "" {
						f.Why = full
					}
				}
				out = append(out, f)
				break
			}
		}
	}
	return out, nil
}

// failureComment is what the approval check refused at sha, as its comment
// on the pull request lists it; "" without one.
func (g *Git) failureComment(ctx context.Context, org, repo string, number int, sha string) (string, error) {
	ch, err := g.Git.Change(ctx, org, repo, int64(number))
	if err != nil {
		return "", err
	}
	mark := fmt.Sprintf(failureMark, sha)
	for _, c := range ch.Comments {
		if strings.Contains(c.Body, mark) {
			var lines []string
			for _, l := range strings.Split(c.Body, "\n") {
				if p, ok := strings.CutPrefix(l, "- "); ok {
					lines = append(lines, p)
				}
			}
			return strings.Join(lines, "; "), nil
		}
	}
	return "", nil
}

// buildPassed says whether pr's build passed, or its state if not. A repo
// without a pipeline (.garrison/build.yaml), or whose pipeline does not
// build this branch or these files, has none to wait for.
func (g *Git) buildPassed(ctx context.Context, org, repo string, pr *gitserver.ChangeOut) (bool, string, error) {
	checks, err := g.Git.Checks(ctx, org, repo, pr.HeadSHA)
	if err != nil {
		return false, "", err
	}
	for _, c := range checks {
		if c.Context == gitserver.BuildContext {
			return c.State == gitserver.Success, c.State, nil
		}
	}
	data, found, err := g.raw(ctx, "", org, repo, runner.File, pr.HeadSHA)
	if err != nil || !found {
		return err == nil, "", err
	}
	bf, err := runner.Parse([]byte(data))
	if err != nil {
		return false, "not started (" + runner.File + ": " + err.Error() + ")", nil
	}
	files, err := g.pullFiles(ctx, org, repo, int(pr.Number))
	if err != nil {
		return false, "", err
	}
	if !bf.Wants(pr.Head, files) {
		return true, "", nil
	}
	return false, "not started", nil
}

// commitGreen says whether every check on sha of org/repo passed, and
// there is at least one; else the state that holds it back, e.g. pending
// or failure.
func (g *Git) commitGreen(ctx context.Context, org, repo, sha string) (bool, string, error) {
	checks, err := g.Git.Checks(ctx, org, repo, sha)
	if err != nil {
		return false, "", err
	}
	if len(checks) == 0 {
		return false, "not started", nil
	}
	state := gitserver.Success
	for _, c := range checks {
		switch {
		case c.State == gitserver.Failure || c.State == gitserver.Errored:
			return false, gitserver.Failure, nil
		case c.State != gitserver.Success:
			state = gitserver.Pending
		}
	}
	return state == gitserver.Success, state, nil
}
