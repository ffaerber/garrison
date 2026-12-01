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
	"net/http"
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
func (g *Gitea) RepoPrivate(ctx context.Context, org, repo string) (bool, error) {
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
	var r struct {
		Private bool `json:"private"`
	}
	status, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s", org, repo), nil, &r)
	private := r.Private
	switch {
	case status == http.StatusNotFound:
		private = true
	case err != nil:
		return true, err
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
func (g *Gitea) AgentPrivate(ctx context.Context, a *agents.Agent) (bool, error) {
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
func (g *Gitea) grantProblems(ctx context.Context, ns string, list []agents.Agent) ([]string, error) {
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
	err := t.Gitea.CanRead(ctx, p.asker(), org, repo)
	if errors.Is(err, ErrForbidden) {
		return refused{fmt.Sprintf("%s cannot see %s/%s", p.asker(), org, repo)}
	}
	return err
}

// stackProblems checks the stacks of a unit's config repo at ref, as
// the deployer will read them: stacks/<name>.yaml, each valid, its source a
// repo of the unit. garrison has none: it holds the platform, not apps.
func (g *Gitea) stackProblems(ctx context.Context, ns, ref string) ([]string, error) {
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
			status, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s", ns, s.Source), nil, nil)
			if status == http.StatusNotFound {
				out = append(out, fmt.Sprintf("%s: there is no repo %s/%s to be its source", path, ns, s.Source))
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
	more, err = g.mirrorProblems(ctx, f, ns)
	return append(out, more...), err
}

// mirrorProblems checks mirrors.yaml of a unit's config as f has it: valid,
// each repo one of the unit's, each token one of its secrets.
func (g *Gitea) mirrorProblems(ctx context.Context, f configFiles, ns string) ([]string, error) {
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
		status, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s", ns, mr.Repo), nil, nil)
		if status == http.StatusNotFound {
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
func (g *Gitea) placeProblems(ctx context.Context, ns string, stacks map[string]*stack.Stack, own map[string]string) []string {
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
func (g *Gitea) shareProblems(ctx context.Context, path string, s *stack.Stack) ([]string, error) {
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
	main := overlay{Files: configFiles{g: t.Gitea, ns: ns, ref: "main"}, files: files}
	own, problems, err := migrationProblems(ctx, main, ns, parsedStacks(ns, files))
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		problems = t.Gitea.placeProblems(ctx, ns, parsedStacks(ns, files), own)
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
			if st.Move != nil {
				name, env = st.Move.Stack, st.Move.Environment
			} else {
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
