package gateway

// Agents' own accounts and grants. By default an agent acts as the person
// talking to it. A unit can give an agent rights of its own there in
// grants.yaml of its config, used only for requests of the groups each
// grant names, with an account of its own in Gitea. See docs/agents.md.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
)

// AgentAccount is the Gitea account of an agent: agent-<unit>-<name>,
// or a hash of it where that is longer than Gitea allows.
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
func (g *Gitea) Role(ctx context.Context, ns, person string) (string, error) {
	if err := validOrg(ns); err != nil {
		return "", err
	}
	if ns == PlatformUnit {
		var u struct {
			IsAdmin bool `json:"is_admin"`
		}
		status, err := g.do(ctx, "", http.MethodGet, "/users/"+person, nil, &u)
		if status == http.StatusNotFound {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if u.IsAdmin {
			return "admin", nil
		}
		return "", nil
	}
	var raw string
	status, err := g.do(ctx, "", http.MethodGet, "/repos/"+ns+"/"+ConfigRepo+"/raw/"+MembersFile+"?ref=main", nil, &raw)
	if status == http.StatusNotFound {
		return "", nil
	}
	if err != nil {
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
	return t.Gitea.Role(ctx, ns, who)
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
func (g *Gitea) CanUse(ctx context.Context, a *agents.Agent, p Person) (bool, error) {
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

func (r refused) Error() string { return "not allowed: " + r.msg }

// instance is the agent as it works in org, with the grants org gives it:
// agent itself if it works there, else its instance in org, for a person
// who asked elsewhere (e.g. in a private chat). A run without a person
// keeps to its own unit.
func (t *Tools) instance(ctx context.Context, p Person, agent *agents.Agent, org string) (*agents.Agent, error) {
	if agent == nil || agent.Unit == org || p.Unattended || validOrg(org) != nil {
		return agent, nil
	}
	list, _, err := t.Gitea.Agents(ctx, org, "main")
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
		err := t.Gitea.CanWrite(ctx, p.Name, org, repo)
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
		if auto, err := t.Gitea.Autonomy(ctx, org); err != nil {
			return "", false, err
		} else if auto.Agents() {
			return t.Gitea.User, true, nil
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
	g := t.Gitea
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", org, repo, number)
	var pr struct {
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			Ref  string `json:"ref"`
			SHA  string `json:"sha"`
			Repo struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
	}
	if status, err := g.do(ctx, "", http.MethodGet, path, nil, &pr); status == http.StatusNotFound {
		return "", fmt.Errorf("%w: there is no pull request %s/%s#%d", ErrInvalid, org, repo, number)
	} else if err != nil {
		return "", err
	}
	switch {
	case pr.Merged:
		return fmt.Sprintf("%s/%s#%d is merged already.", org, repo, number), nil
	case strings.HasPrefix(pr.Head.Ref, PublicBranch):
		return "", refused{fmt.Sprintf("%s/%s#%d speaks for %s in public: a person always merges it, even with the human in the loop off. Leave it open and give its link", org, repo, number, org)}
	case pr.State != "open":
		return "", refused{fmt.Sprintf("%s/%s#%d is closed", org, repo, number)}
	case pr.Head.Repo.FullName != org+"/"+repo:
		return "", refused{"it comes from another repo"}
	case !strings.HasPrefix(pr.Head.Ref, ChangeBranch) && !strings.HasPrefix(pr.Head.Ref, agent.Branch()):
		return "", refused{fmt.Sprintf("agents merge only proposals (branches %s... and %s...), not %s", ChangeBranch, agent.Branch(), pr.Head.Ref)}
	}
	role, err := t.role(ctx, p, org)
	if err != nil {
		return "", err
	}
	grant, ok := agent.GrantFor(repo, pr.Base.Ref, agents.LevelMerge, role, p.Unattended)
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
			grant = agents.Grant{Agent: agent.Name, Repo: repo, Branch: pr.Base.Ref, Level: agents.LevelAutonomous}
			if repo == ConfigRepo {
				keep, err := g.peopleKeep(ctx, org, number)
				if err != nil {
					return "", err
				}
				if len(keep) > 0 {
					return "", refused{fmt.Sprintf("%s always wait for a person, even with the human in the loop off: leave it open for an admin of %s, and give its link", strings.Join(keep, ", "), org)}
				}
				if passed, st, err := g.approvalPassed(ctx, org, pr.Head.SHA); err != nil {
					return "", err
				} else if !passed {
					return "", refused{fmt.Sprintf("its approval check is not green yet (%s); wait a moment and try again", st)}
				}
			}
		}
	}
	if !ok {
		return "", refused{fmt.Sprintf("%s has no grant to merge into %s of %s/%s for %s (role: %s%s). Say so: a person allowed to merges it in Gitea, or an admin of %s adds a grant in %s of %s/config",
			agent.ID(), pr.Base.Ref, org, repo, p.asker(), roleName(role), map[bool]string{true: ", with nobody watching"}[p.Unattended], org, agents.GrantsFile, org)}
	}
	if agents.Rank(grant.Level) < agents.Rank(agents.LevelAutonomous) && slices.Contains(agents.Deploying, pr.Base.Ref) {
		return "", refused{"a merge into " + pr.Base.Ref + " deploys, which needs autonomous"}
	}
	// Green checks.
	if len(grant.Checks) > 0 {
		var st struct {
			Statuses []struct {
				Context string `json:"context"`
				Status  string `json:"status"`
			} `json:"statuses"`
		}
		if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/commits/%s/status", org, repo, pr.Head.SHA), nil, &st); err != nil {
			return "", err
		}
		for _, want := range grant.Checks {
			state := "missing"
			for _, s := range st.Statuses {
				if s.Context == want {
					state = s.Status
				}
			}
			if state != "success" {
				return "", refused{fmt.Sprintf("the check %s is %s on %.12s; wait until it passes, then ask again", want, state, pr.Head.SHA)}
			}
		}
	}
	// A chain merging by itself (merge: auto) merges code only once its
	// pipeline passed on the proposal: nobody looked at it, so the tests
	// are what stands between it and main.
	if p.Merge == agents.MergeAuto && repo != ConfigRepo {
		if ok, state, err := g.commitGreen(ctx, org, repo, pr.Head.SHA); err != nil {
			return "", err
		} else if !ok {
			return "", refused{fmt.Sprintf("its pipeline is %s on %.12s: this chain merges by itself only once it passed. Wait and ask again; if it failed, read why, fix it on the same branch, or close it and say why", state, pr.Head.SHA)}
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
	if !slices.Contains(accounts, pr.User.Login) {
		askers = append(askers, pr.User.Login)
	}
	// And whoever pushed to its branch themselves, past the gateway.
	pushed, err := g.Pushers(ctx, org, repo)
	if err != nil {
		return "", err
	}
	for _, who := range pushed[pr.Head.Ref] {
		if !slices.Contains(accounts, who) && !slices.Contains(askers, who) {
			askers = append(askers, who)
		}
	}
	texts := []string{pr.Body}
	var comments []struct {
		Body string `json:"body"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", org, repo, number), nil, &comments); err != nil {
		return "", err
	}
	for _, c := range comments {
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
		var reviews []struct {
			User struct {
				Login string `json:"login"`
			} `json:"user"`
			State     string `json:"state"`
			Stale     bool   `json:"stale"`
			Dismissed bool   `json:"dismissed"`
		}
		if _, err := g.do(ctx, "", http.MethodGet, path+"/reviews", nil, &reviews); err != nil {
			return "", err
		}
		approved := slices.ContainsFunc(reviews, func(r struct {
			User struct {
				Login string `json:"login"`
			} `json:"user"`
			State     string `json:"state"`
			Stale     bool   `json:"stale"`
			Dismissed bool   `json:"dismissed"`
		}) bool {
			return r.State == "APPROVED" && !r.Stale && !r.Dismissed && !slices.Contains(askers, r.User.Login)
		})
		if !approved {
			return "", refused{fmt.Sprintf("this change holds work asked for by %s; it needs an approval in Gitea by someone who did not ask for it before an agent merges it", strings.Join(others, ", "))}
		}
	}
	account := AgentAccount(agent)
	msg := fmt.Sprintf("Merge %s/%s#%d\n\n%s", org, repo, number, askedBy(p, agent, role))
	if decided {
		account = ""
		msg += fmt.Sprintf("\nMerged by %s itself: the human in the loop is off in %s (%s).", agent.ID(), org, agents.AutonomyFile)
	}
	// Gitea checks whether it merges cleanly after each push; it says so
	// itself, rather than this trusting a check still running.
	if status, err := g.do(ctx, account, http.MethodPost, path+"/merge", map[string]any{
		"Do": "merge", "MergeTitleField": fmt.Sprintf("Merge #%d", number), "MergeMessageField": msg,
		"delete_branch_after_merge": true, "head_commit_id": pr.Head.SHA,
	}, nil); err != nil {
		switch {
		case errors.Is(err, ErrForbidden):
			return "", refused{fmt.Sprintf("Gitea refused the merge by %s; its account may not be set up yet (the gateway sets it up within a minute of the grant)", account)}
		case status == http.StatusMethodNotAllowed || status == http.StatusConflict:
			return "", refused{fmt.Sprintf("Gitea cannot merge %s/%s#%d now: it conflicts with %s, or Gitea is still checking it after the last push (then try again in a minute): %v", org, repo, number, pr.Base.Ref, err)}
		}
		return "", err
	}
	out := fmt.Sprintf("Merged %s/%s#%d into %s with the account %s. %s", org, repo, number, pr.Base.Ref, account, askedBy(p, agent, role))
	if decided {
		out = fmt.Sprintf("Merged %s/%s#%d into %s: the human in the loop is off in %s, so no person had to approve it. %s Say what you merged, with its link.", org, repo, number, pr.Base.Ref, org, askedBy(p, agent, role))
	}
	if grant.Level == agents.LevelAutonomous {
		out += fmt.Sprintf(" The deployer deploys %s once its pipeline has built the image, usually within minutes.", pr.Base.Ref)
	}
	return out + "\n" + pr.HTMLURL, nil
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
	c, branch, err := t.Gitea.ProposePatch(ctx, as, pp)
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
func (g *Gitea) BranchHead(ctx context.Context, org, repo, branch string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	status, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/branches/%s", org, repo, escapePath(branch)), nil, &b)
	if status == http.StatusNotFound {
		return "", nil
	}
	return b.Commit.ID, err
}

// ChangedFiles are the files the commits from base to head changed, as
// the admin, by Gitea's compare.
func (g *Gitea) ChangedFiles(ctx context.Context, org, repo, base, head string) ([]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	var c struct {
		Commits []struct {
			Files []struct {
				Filename string `json:"filename"`
			} `json:"files"`
		} `json:"commits"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/compare/%s...%s?files=true&verification=false", org, repo, escapePath(base), escapePath(head)), nil, &c); err != nil {
		return nil, err
	}
	var out []string
	for _, cm := range c.Commits {
		for _, f := range cm.Files {
			out = append(out, f.Filename)
		}
	}
	return out, nil
}

var patchedFile = regexp.MustCompile(`(?m)^diff --git a/(\S+) b/(\S+)$`)

// checkPatched checks grants.yaml and routines.yaml of a unit's config
// as a patch left them on its branch, as the approval check will, and
// where the stacks it changed would run. One that would be refused is taken
// back: a new change is closed and its branch deleted; one added to is
// left, and the agent hears what to fix.
func (t *Tools) checkPatched(ctx context.Context, as string, c Change, branch string, fresh bool, patch string) error {
	if c.Repo != ConfigRepo || c.Unit == PlatformUnit {
		return nil
	}
	var paths, stackPaths []string
	for _, m := range patchedFile.FindAllStringSubmatch(patch, -1) {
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
		more, err := t.bindingProblems(ctx, configFiles{g: t.Gitea, ns: c.Unit, ref: branch}, paths)
		if err != nil {
			return err
		}
		problems = append(problems, more...)
	}
	invalid := false
	if len(stackPaths) > 0 {
		at := configFiles{g: t.Gitea, ns: c.Unit, ref: branch}
		files := map[string]string{}
		for _, p := range stackPaths {
			data, err := at.Read(ctx, p)
			if err != nil {
				continue
			}
			files[p] = data
			// The deployer's own parse, as propose_change has it.
			if name, ok := stackName(p); ok {
				if _, err := stack.ParseIn([]byte(data), c.Unit, name); err != nil {
					problems = append(problems, fmt.Sprintf("%s: %v", p, err))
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
				more = t.Gitea.placeProblems(ctx, c.Unit, parsedStacks(c.Unit, files), own)
			}
			problems = append(problems, more...)
			if len(more) > 0 {
				paths = append(paths, stackPaths...)
			}
		}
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
	err := fmt.Errorf("%w: %s, so the change was taken back. Fix it and propose it again; %s", ErrInvalid, what, hint)
	repo := fmt.Sprintf("/repos/%s/%s", c.Unit, c.Repo)
	if _, cerr := t.Gitea.do(ctx, as, http.MethodPatch, fmt.Sprintf("%s/pulls/%d", repo, c.Number), map[string]string{"state": "closed"}, nil); cerr != nil {
		return fmt.Errorf("%w (change %s/%s#%d holds it; closing it failed: %v)", err, c.Unit, c.Repo, c.Number, cerr)
	}
	t.Gitea.do(ctx, as, http.MethodDelete, repo+"/branches/"+escapePath(branch), nil, nil)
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

// Release is a repo's release in Gitea.
type Release struct {
	Tag, Name, Notes, URL string
}

// LatestRelease is a repo's newest release that is neither a draft nor a
// pre-release, as the admin; a zero Release if it has none.
func (g *Gitea) LatestRelease(ctx context.Context, org, repo string) (Release, error) {
	if err := validOrg(org); err != nil {
		return Release{}, err
	}
	if err := validRepo(repo); err != nil {
		return Release{}, err
	}
	var r struct {
		Tag  string `json:"tag_name"`
		Name string `json:"name"`
		Body string `json:"body"`
		URL  string `json:"html_url"`
	}
	status, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/releases/latest", org, repo), nil, &r)
	if status == http.StatusNotFound {
		return Release{}, nil
	}
	return Release{Tag: r.Tag, Name: r.Name, Notes: r.Body, URL: r.URL}, err
}

// Publishes is a unit's publishes.yaml, what it lets other units use;
// entries that are wrong are left out.
func (g *Gitea) Publishes(ctx context.Context, org string) ([]agents.Publish, error) {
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
func (g *Gitea) FailedChecks(ctx context.Context, org, repo, check string) ([]FailedCheck, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	var prs []struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/pulls?state=open&limit=50", org, repo), nil, &prs); err != nil {
		return nil, err
	}
	var out []FailedCheck
	for _, pr := range prs {
		var st struct {
			Statuses []struct {
				Context     string `json:"context"`
				Status      string `json:"status"`
				Description string `json:"description"`
			} `json:"statuses"`
		}
		if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/commits/%s/status", org, repo, pr.Head.SHA), nil, &st); err != nil {
			return nil, err
		}
		for _, s := range st.Statuses {
			if s.Context == check && (s.Status == "failure" || s.Status == "error") {
				f := FailedCheck{Number: pr.Number, SHA: pr.Head.SHA, Title: pr.Title, URL: pr.HTMLURL,
					Author: pr.User.Login, Check: check, Why: s.Description}
				if check == ApprovalContext {
					// The status is cut short; its comment has it whole.
					if full, err := g.failureComment(ctx, org, repo, pr.Number, pr.Head.SHA); err == nil && full != "" {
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
func (g *Gitea) failureComment(ctx context.Context, org, repo string, number int, sha string) (string, error) {
	var comments []struct {
		Body string `json:"body"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", org, repo, number), nil, &comments); err != nil {
		return "", err
	}
	mark := fmt.Sprintf(failureMark, sha)
	for _, c := range comments {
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

// commitGreen says whether every check on sha of org/repo passed, and
// there is at least one: Gitea's combined state, e.g. pending or failure.
func (g *Gitea) commitGreen(ctx context.Context, org, repo, sha string) (bool, string, error) {
	var st struct {
		State    string `json:"state"`
		Statuses []struct {
			Status string `json:"status"`
		} `json:"statuses"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/commits/%s/status", org, repo, sha), nil, &st); err != nil {
		return false, "", err
	}
	if len(st.Statuses) == 0 {
		return false, "not started", nil
	}
	return st.State == "success", st.State, nil
}
