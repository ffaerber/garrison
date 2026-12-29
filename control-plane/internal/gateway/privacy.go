package gateway

// Private repos. Everyone signed in reads every public repo; a private repo
// only its unit's people read. Rights stay per unit: there are no
// people of single repos. An agent that works on a private repo is private
// too: only the unit's people see it, it answers only where only they
// read (a private chat, or the unit's team channel), and its account
// acts only for people who may read the repo.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
)

// privacyTTL is how long a repo's privacy is remembered: it is asked on
// every request to a private-looking agent.
const privacyTTL = 30 * time.Second

type privacy struct {
	mu   sync.Mutex
	seen map[string]privacyEntry
}

type privacyEntry struct {
	private bool
	at      time.Time
}

// RepoPrivate tells whether a repo is private, as the admin sees it. A repo
// that does not exist counts as private: it may be made so.
func (g *Git) RepoPrivate(ctx context.Context, org, repo string) (bool, error) {
	key := org + "/" + repo
	g.privacy.mu.Lock()
	if e, ok := g.privacy.seen[key]; ok && time.Since(e.at) < privacyTTL {
		g.privacy.mu.Unlock()
		return e.private, nil
	}
	g.privacy.mu.Unlock()
	if err := validOrg(org); err != nil {
		return true, err
	}
	if err := validRepo(repo); err != nil {
		return true, err
	}
	r, err := g.Git.Repo(ctx, org, repo)
	private := true
	switch {
	case notFound(err):
	case err != nil:
		return true, err
	default:
		private = r.Private
	}
	g.privacy.mu.Lock()
	if g.privacy.seen == nil {
		g.privacy.seen = map[string]privacyEntry{}
	}
	g.privacy.seen[key] = privacyEntry{private, time.Now()}
	g.privacy.mu.Unlock()
	return private, nil
}

// AgentPrivate tells whether an agent is for its unit's people only:
// it says so (visible: members), or a repo it works on is private.
func (g *Git) AgentPrivate(ctx context.Context, a *agents.Agent) (bool, error) {
	if a.Visible == agents.VisibleMembers {
		return true, nil
	}
	for _, r := range a.WorksOn() {
		private, err := g.RepoPrivate(ctx, a.Unit, r)
		if err != nil || private {
			return true, err
		}
	}
	return false, nil
}

// grantProblems are the grants of a unit's agents that would let
// people outside it act on a private repo: for everyone on a private repo;
// and private agents that would reach more of the internet than the
// package registries.
func (g *Git) grantProblems(ctx context.Context, ns string, list []agents.Agent) ([]string, error) {
	var out []string
	for _, a := range list {
		for i, gr := range a.Grants {
			if gr.For != agents.ForEveryone {
				continue
			}
			private, err := g.RepoPrivate(ctx, ns, gr.Repo)
			if err != nil {
				return nil, err
			}
			if private {
				out = append(out, fmt.Sprintf("%s: %s's grant %d: %s is private, so only %s's people may ask for changes to it; for: everyone is not possible there", agents.GrantsFile, a.Name, i+1, gr.Repo, ns))
			}
		}
		// An agent that reads private code and reaches the internet could be
		// talked into sending the code out: it gets the registries at most.
		if a.Internet.Wide() {
			private, err := g.AgentPrivate(ctx, &a)
			if err != nil {
				return nil, err
			}
			if private {
				out = append(out, fmt.Sprintf("%s: %s reaches %s, so it cannot work on private repos of %s (grants or routines here) or for its people only: an agent that reads private code may reach the package registries (internet: packages), no more", a.Name, a.Name, a.Internet, ns))
			}
		}
	}
	return out, nil
}

// mayRead refuses when the person a run is for may not read the repo: the
// agent's account never acts on a repo for someone who cannot see it.
func (t *Tools) mayRead(ctx context.Context, p Person, org, repo string) error {
	err := t.Git.CanRead(ctx, p.asker(), org, repo)
	if errors.Is(err, ErrForbidden) {
		return refused{fmt.Sprintf("%s cannot see %s/%s", p.asker(), org, repo)}
	}
	return err
}

// stackProblems checks the stacks of a unit's config repo at ref, as
// the deployer will read them: stacks/<name>.yaml, each valid, its source a
// repo of the unit. garrison has none: it holds the platform, not apps.
func (g *Git) stackProblems(ctx context.Context, ns, ref string) ([]string, error) {
	f := configFiles{g: g, ns: ns, ref: ref}
	entries, err := f.List(ctx, stack.Dir)
	if errors.Is(err, agents.ErrNotExist) {
		entries, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	parsed := map[string]*stack.Stack{}
	for _, e := range entries {
		path := stack.Dir + "/" + e.Name
		name, ok := strings.CutSuffix(e.Name, ".yaml")
		switch {
		case ns == PlatformUnit:
			out = append(out, path+": garrison holds the platform, not apps; put the app into a unit of its own")
			continue
		case e.Type != "file" || !ok:
			out = append(out, path+": "+stack.Dir+"/ holds only <name>.yaml files")
			continue
		}
		data, err := f.Read(ctx, path)
		if err != nil {
			return nil, err
		}
		s, err := stack.ParseIn([]byte(data), ns, name)
		if err != nil {
			out = append(out, path+": "+err.Error())
			continue
		}
		parsed[name] = s
		more, err := g.shareProblems(ctx, path, s)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
		if s.Source != "" {
			_, err := g.Git.Repo(ctx, ns, s.Source)
			if notFound(err) {
				out = append(out, fmt.Sprintf("%s: there is no repo %s/%s to be its source", path, ns, s.Source))
			} else if err != nil {
				return nil, err
			}
		}
		for _, repo := range s.CommitRepos() {
			_, err := g.Git.Repo(ctx, ns, repo)
			if notFound(err) {
				out = append(out, fmt.Sprintf("%s: an image names the commit of %s/%s ({{commit:%s}}), which is no repo", path, ns, repo, repo))
			} else if err != nil {
				return nil, err
			}
		}
	}
	own, more, err := migrationProblems(ctx, f, ns, parsed)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	out = append(out, g.placeProblems(ctx, ns, parsed, own)...)
	more, err = restoreProblems(ctx, f, parsed)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	more, err = moveProblems(ctx, f, parsed)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	more, err = g.transferProblems(ctx, f, ns, parsed)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	more, err = g.mirrorProblems(ctx, f, ns)
	return append(out, more...), err
}

// mirrorProblems checks mirrors.yaml of a unit's config as f has it: valid,
// each repo one of the unit's, each token one of its secrets.
func (g *Git) mirrorProblems(ctx context.Context, f configFiles, ns string) ([]string, error) {
	data, err := f.Read(ctx, stack.MirrorsFile)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := stack.ParseMirrors([]byte(data))
	if err != nil {
		return []string{stack.MirrorsFile + ": " + err.Error()}, nil
	}
	var out []string
	for i, mr := range m.Mirrors {
		_, err := g.Git.Repo(ctx, ns, mr.Repo)
		if notFound(err) {
			out = append(out, fmt.Sprintf("%s: mirrors[%d]: there is no repo %s/%s", stack.MirrorsFile, i, ns, mr.Repo))
		} else if err != nil {
			return nil, err
		}
		if _, err := f.Read(ctx, secrets.Dir+"/"+mr.Token+".yaml"); errors.Is(err, agents.ErrNotExist) {
			out = append(out, fmt.Sprintf("%s: mirrors[%d]: %s has no secret %s: an admin sets it on the dashboard's Secrets page first", stack.MirrorsFile, i, ns, mr.Token))
		} else if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// placeProblems are the stacks changed from main whose environments that
// run the deployer would refuse to place: their data on more than one machine (a
// share elsewhere). Other errors (the cluster not answering) leave it to the
// deployer, as do stacks unchanged, so that one in trouble does not hold up
// every other change.
//
// own names, for "<stack>/<env>", the machine its own data will be on
// when it is deployed: a migration moves it there first.
func (g *Git) placeProblems(ctx context.Context, ns string, stacks map[string]*stack.Stack, own map[string]string) []string {
	if g.Place == nil {
		return nil
	}
	main := configFiles{g: g, ns: ns, ref: "main"}
	var out []string
	for _, name := range sortedKeys(stacks) {
		s := stacks[name]
		if was, err := main.Read(ctx, stack.Dir+"/"+name+".yaml"); err == nil {
			if old, err := stack.ParseIn([]byte(was), ns, name); err == nil && reflect.DeepEqual(old, s) {
				continue
			}
		}
		for _, env := range sortedKeys(s.Environments) {
			// Only what runs: an environment other than main of an app with
			// its own repo runs while that repo has its branch, and preview
			// is only the pattern of the pull requests' previews.
			if env == stack.PreviewEnvironment {
				continue
			}
			if env != stack.MainEnvironment && s.Source != "" {
				if head, err := g.BranchHead(ctx, ns, s.Source, env); err == nil && head == "" {
					continue
				}
			}
			var refused *apply.ErrMachines
			if err := g.Place(ctx, s, env, own[name+"/"+env]); errors.As(err, &refused) {
				out = append(out, stack.Dir+"/"+name+".yaml: "+err.Error())
			}
		}
	}
	return out
}

// shareProblems are the other units' shares s mounts that they do not
// publish to its unit, or publish read-only while s would write
// (docs/storage.md, Shares between units).
func (g *Git) shareProblems(ctx context.Context, path string, s *stack.Stack) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, svc := range s.ServiceNames() {
		for _, vn := range slices.Sorted(maps.Keys(s.Services[svc].Volumes)) {
			v := s.Services[svc].Volumes[vn]
			owner, share := v.ShareOf(s.Unit)
			if v.Share == "" || owner == s.Unit || seen[v.Share+fmt.Sprint(v.Readonly)] {
				continue
			}
			seen[v.Share+fmt.Sprint(v.Readonly)] = true
			ps, err := g.Publishes(ctx, owner)
			if err != nil && !errors.Is(err, agents.ErrNotExist) {
				return nil, err
			}
			ok, write := agents.PublishesShare(ps, share, s.Unit)
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: mounts %s, which %s does not publish to %s: its admins add it to publishes.yaml in %s/config (share: %s, to: [%s])", path, v.Share, owner, s.Unit, owner, share, s.Unit))
			case !write && !v.Readonly:
				out = append(out, fmt.Sprintf("%s: mounts %s to write, which %s publishes read-only: set readonly: true", path, v.Share, owner))
			}
		}
	}
	return out, nil
}

// parsedStacks are the valid stacks among files of a unit's config, by
// name; the others' problems are checked elsewhere.
func parsedStacks(ns string, files map[string]string) map[string]*stack.Stack {
	out := map[string]*stack.Stack{}
	for path, content := range files {
		name, ok := strings.CutPrefix(path, stack.Dir+"/")
		if !ok {
			continue
		}
		if name, ok = strings.CutSuffix(name, ".yaml"); !ok || strings.Contains(name, "/") {
			continue
		}
		if s, err := stack.ParseIn([]byte(content), ns, name); err == nil {
			out[name] = s
		}
	}
	return out
}

// checkPlace refuses stacks of a unit's config, as files would have
// them, that the deployer would not place: their data on more than one
// machine. The agent hears it with the ways out before any pull request is
// opened, and asks the person which they want.
func (t *Tools) checkPlace(ctx context.Context, ns, repo string, files map[string]string) error {
	if repo != ConfigRepo || ns == PlatformUnit {
		return nil
	}
	main := overlay{Files: configFiles{g: t.Git, ns: ns, ref: "main"}, files: files}
	own, problems, err := migrationProblems(ctx, main, ns, parsedStacks(ns, files))
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		problems = t.Git.placeProblems(ctx, ns, parsedStacks(ns, files), own)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: the deployer would refuse it, so nothing was proposed: %s. "+
		"Tell the person why in plain words, offer them the ways out (suggest them as next steps), and propose the one they choose, not this; a stack and the migration it needs go together in one propose_patch",
		ErrInvalid, strings.Join(problems, "; "))
}

// migrationProblems checks the migrations of a unit's config as f has
// them, migrations/<name>.yaml: each valid, its steps naming stacks and
// environments there. own is, for each environment a migration applies,
// the machine the moves before it take its data to.
func migrationProblems(ctx context.Context, f agents.Files, ns string, stacks map[string]*stack.Stack) (own map[string]string, out []string, err error) {
	own = map[string]string{}
	entries, err := f.List(ctx, stack.MigrationDir)
	if errors.Is(err, agents.ErrNotExist) {
		return own, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		path := stack.MigrationDir + "/" + e.Name
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".yaml") {
			out = append(out, path+": "+stack.MigrationDir+"/ holds only <name>.yaml files")
			continue
		}
		data, err := f.Read(ctx, path)
		if err != nil {
			return nil, nil, err
		}
		m, err := stack.ParseMigration([]byte(data))
		if err != nil {
			out = append(out, path+": "+err.Error())
			continue
		}
		for i, st := range m.Steps {
			name, env := "", ""
			switch {
			case st.Move != nil:
				name, env = st.Move.Stack, st.Move.Environment
			case st.Run != nil:
				name, env = st.Run.Stack, st.Run.Environment
			default:
				name, env = st.Apply.Stack, st.Apply.Environment
			}
			s, ok := stacks[name]
			if !ok {
				// Not among those given: as f has it.
				if data, err := f.Read(ctx, stack.Dir+"/"+name+".yaml"); err == nil {
					if parsed, err := stack.ParseIn([]byte(data), ns, name); err == nil {
						s, ok = parsed, true
					}
				}
			}
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: step %d: there is no stack %s", path, i+1, name))
				continue
			case !hasEnv(s, env):
				out = append(out, fmt.Sprintf("%s: step %d: %s has no environment %s", path, i+1, name, env))
				continue
			}
			if st.Run != nil {
				if err := s.CheckJob(st.Run.Job); err != nil {
					out = append(out, fmt.Sprintf("%s: step %d: %v", path, i+1, err))
				}
			}
			if st.Apply != nil {
				if to := m.MovedTo(i, name, env); to != "" {
					own[name+"/"+env] = to
				}
			}
		}
	}
	return own, out, nil
}

// hasEnv tells whether s has the environment env.
func hasEnv(s *stack.Stack, env string) bool {
	_, ok := s.Environments[env]
	return ok
}

// moveProblems checks the move requests, moves/<name>.yaml: each names a
// valid stack of the unit, one of its environments, and a machine's name.
// Whether the machine exists and the environment can move, the deployer
// tells.
func moveProblems(ctx context.Context, f configFiles, stacks map[string]*stack.Stack) ([]string, error) {
	entries, err := f.List(ctx, stack.MoveDir)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		path := stack.MoveDir + "/" + e.Name
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".yaml") {
			out = append(out, path+": "+stack.MoveDir+"/ holds only <name>.yaml files")
			continue
		}
		data, err := f.Read(ctx, path)
		if err != nil {
			return nil, err
		}
		m, err := stack.ParseMove([]byte(data))
		if err != nil {
			out = append(out, path+": "+strings.ReplaceAll(err.Error(), "\n", "; "))
			continue
		}
		s, ok := stacks[m.Stack]
		if !ok {
			out = append(out, fmt.Sprintf("%s: there is no valid stack %s in %s/", path, m.Stack, stack.Dir))
			continue
		}
		if _, ok := s.Environments[m.Environment]; !ok || m.Environment == stack.PreviewEnvironment {
			out = append(out, fmt.Sprintf("%s: %s has no environment %s to move", path, m.Stack, m.Environment))
		}
	}
	return out, nil
}

// restoreProblems checks the restore requests, restores/<name>.yaml: each
// names a valid stack of the unit and one of its environments. Whether
// the snapshot exists, the deployer tells.
func restoreProblems(ctx context.Context, f configFiles, stacks map[string]*stack.Stack) ([]string, error) {
	entries, err := f.List(ctx, stack.RestoreDir)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		path := stack.RestoreDir + "/" + e.Name
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".yaml") {
			out = append(out, path+": "+stack.RestoreDir+"/ holds only <name>.yaml files")
			continue
		}
		data, err := f.Read(ctx, path)
		if err != nil {
			return nil, err
		}
		r, err := stack.ParseRestore([]byte(data))
		if err != nil {
			out = append(out, path+": "+strings.ReplaceAll(err.Error(), "\n", "; "))
			continue
		}
		s, ok := stacks[r.Stack]
		if !ok {
			out = append(out, fmt.Sprintf("%s: there is no valid stack %s in %s/", path, r.Stack, stack.Dir))
			continue
		}
		// Previews keep no snapshots.
		if _, ok := s.Environments[r.Environment]; !ok || r.Environment == stack.PreviewEnvironment {
			out = append(out, fmt.Sprintf("%s: %s has no environment %s whose data can be restored", path, r.Stack, r.Environment))
		}
	}
	return out, nil
}

// transfers are the transfer requests of a unit's config as f has it,
// transfers/<name>.yaml, by path; problems lists the files that cannot be
// read as one.
func transfers(ctx context.Context, f configFiles, ns string) (map[string]*stack.Transfer, []string, error) {
	entries, err := f.List(ctx, stack.TransferDir)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	out := map[string]*stack.Transfer{}
	var problems []string
	for _, e := range entries {
		path := stack.TransferDir + "/" + e.Name
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".yaml") {
			problems = append(problems, path+": "+stack.TransferDir+"/ holds only <name>.yaml files")
			continue
		}
		data, err := f.Read(ctx, path)
		if err != nil {
			return nil, nil, err
		}
		t, err := stack.ParseTransfer([]byte(data), ns)
		if err != nil {
			problems = append(problems, path+": "+strings.ReplaceAll(err.Error(), "\n", "; "))
			continue
		}
		out[path] = t
	}
	return out, problems, nil
}

// transferProblems checks the transfer requests of a unit's config: each
// names what the unit has (the repo, a valid stack whose source it is, the
// routines and secrets), a unit that exists and has none of these names
// yet, and a stack that mounts no shares, which stay with their unit.
func (g *Git) transferProblems(ctx context.Context, f configFiles, ns string, stacks map[string]*stack.Stack) ([]string, error) {
	list, out, err := transfers(ctx, f, ns)
	if err != nil || len(list) == 0 {
		return out, err
	}
	found := func(err error) (bool, error) {
		if notFound(err) {
			return false, nil
		}
		return err == nil, err
	}
	unitExists := func(unit string) (bool, error) { _, err := g.Git.Unit(ctx, unit); return found(err) }
	repoExists := func(unit, repo string) (bool, error) { _, err := g.Git.Repo(ctx, unit, repo); return found(err) }
	fileExists := func(unit, repo, path string) (bool, error) {
		_, err := g.Git.Read(ctx, unit, repo, path, "")
		return found(err)
	}
	var routines []string
	if data, err := f.Read(ctx, agents.RoutinesFile); err == nil {
		routines = stack.RoutineNames([]byte(data))
	} else if !errors.Is(err, agents.ErrNotExist) {
		return nil, err
	}
	for _, path := range slices.Sorted(maps.Keys(list)) {
		t := list[path]
		if ok, err := unitExists(t.To); err != nil {
			return nil, err
		} else if !ok {
			out = append(out, fmt.Sprintf("%s: there is no unit %s: make it first (create_unit), then transfer", path, t.To))
			continue
		}
		if t.Stack != "" {
			s, ok := stacks[t.Stack]
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: there is no valid stack %s in %s/", path, t.Stack, stack.Dir))
			case s.Source != "" && s.Source != t.Repo:
				out = append(out, fmt.Sprintf("%s: the stack %s deploys the repo %s: name it as repo, so that they go together", path, t.Stack, s.Source))
			default:
				if shares, _ := stackShares(s); len(shares) > 0 {
					out = append(out, fmt.Sprintf("%s: %s mounts the shares %s, which stay with %s: take them out of the stack first", path, t.Stack, strings.Join(shares, ", "), ns))
				}
			}
			if ok, err := fileExists(t.To, ConfigRepo, stack.Dir+"/"+t.Named(t.Stack)+".yaml"); err != nil {
				return nil, err
			} else if ok {
				out = append(out, fmt.Sprintf("%s: %s has a stack %s already", path, t.To, t.Named(t.Stack)))
			}
		}
		if t.Repo != "" {
			if ok, err := repoExists(ns, t.Repo); err != nil {
				return nil, err
			} else if !ok {
				out = append(out, fmt.Sprintf("%s: there is no repo %s/%s", path, ns, t.Repo))
			}
			if ok, err := repoExists(t.To, t.Named(t.Repo)); err != nil {
				return nil, err
			} else if ok {
				out = append(out, fmt.Sprintf("%s: %s has a repo %s already", path, t.To, t.Named(t.Repo)))
			}
		}
		for _, r := range t.Routines {
			if !slices.Contains(routines, r) {
				out = append(out, fmt.Sprintf("%s: %s has no routine %s", path, agents.RoutinesFile, r))
			}
		}
		for _, name := range t.Secrets {
			if _, err := f.Read(ctx, "secrets/"+name+".yaml"); errors.Is(err, agents.ErrNotExist) {
				out = append(out, fmt.Sprintf("%s: %s has no secret %s", path, ns, name))
			} else if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// stackShares are the shares a stack mounts.
func stackShares(s *stack.Stack) ([]string, bool) {
	var out []string
	for _, name := range s.ServiceNames() {
		for _, v := range s.Services[name].Volumes {
			if v.Share != "" && !slices.Contains(out, v.Share) {
				out = append(out, v.Share)
			}
		}
	}
	return out, len(out) > 0
}

// transferApproval tells whether each unit the transfers of a config pull
// request (at ref) go to has approved them: an approval, counted by the
// server or not (they are not this unit's people), by an admin of that unit, by its
// members.yaml on main, or a root admin, who did not write it. why says
// which unit still has to.
func (g *Git) transferApproval(ctx context.Context, ns, ref string, authors, approvers, roots []string) (bool, string, error) {
	list, _, err := transfers(ctx, configFiles{g: g, ns: ns, ref: ref}, ns)
	if err != nil || len(list) == 0 {
		return true, "", err
	}
	var missing []string
	for _, to := range slices.Sorted(maps.Keys(transferUnits(list))) {
		var roster Roster
		if raw, found, err := g.raw(ctx, "", to, ConfigRepo, MembersFile, ""); err == nil && found {
			roster, _ = ParseRoster([]byte(raw))
		}
		ok := slices.ContainsFunc(approvers, func(a string) bool {
			return !slices.Contains(authors, a) && (roster.Role(a) == "admin" || slices.Contains(roots, a))
		})
		if !ok {
			missing = append(missing, to)
		}
	}
	if len(missing) > 0 {
		return false, fmt.Sprintf("a transfer needs an approval by an admin of %s too, who takes it in (a root admin counts for both)", strings.Join(missing, " and ")), nil
	}
	return true, "", nil
}

// transferUnits are the units a set of transfers go to.
func transferUnits(list map[string]*stack.Transfer) map[string]bool {
	out := map[string]bool{}
	for _, t := range list {
		out[t.To] = true
	}
	return out
}
