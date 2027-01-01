package gateway

import (
	"context"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/textcut"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/hooks"
	"garrison/control-plane/internal/stack"
	"garrison/templates"
)

// Members keeps each unit's config repo: who may change the unit,
// as members.yaml there says, and the checks on its agents. For garrison,
// which has no members.yaml, only root admins approve changes to config.
// Who may change a unit, as members.yaml says:
//
//	admins: [alice]   # approve and merge changes, including to members.yaml
//	members: [bob]    # push to the unit's repos
//
// Everyone signed in may read everything. The file is the truth: the
// unit's admins and members on the Git server are kept in line with it. It
// changes only through changes, which need the approval of an admin of the
// unit or a root admin who neither wrote the change (opened it or pushed
// to its branch) nor has their role changed by it. The server's rules
// cannot say that, so this posts a required check, garrison/approval, on
// every open change of config.
type Members struct {
	// Wake, when set, starts a sync before the interval is over.
	Wake   <-chan struct{}
	Git    *Git
	Events events.Recorder // the feed, told when a unit is set up; nil: none
	// Links, when set, are the apps' share links, which end with their
	// maker's place in the unit and with their app.
	Links events.Links
	// Keycloak, when set, gives each person of the realm their account on
	// the Git server, and each agent account one of the same name there,
	// enabled while it is unlocked.
	Keycloak *Keycloak
	// RetryWait is the pause before a config repo's files are tried again;
	// 0: a second.
	RetryWait time.Duration

	posted  map[string]string // pull request head -> status last posted
	applied map[string]string // agent account -> the repos it was last given
	current map[string]string // pull request -> its head and base when last brought up to date
}

const (
	ConfigRepo      = "config"
	MembersFile     = "members.yaml"
	ApprovalContext = "garrison/approval"
)

// Roster is the content of members.yaml.
type Roster struct {
	Admins  []string `yaml:"admins"`
	Members []string `yaml:"members"`
}

// ParseRoster reads members.yaml and checks it.
func ParseRoster(data []byte) (Roster, error) {
	var r Roster
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("members.yaml: %w", err)
	}
	seen := map[string]string{}
	for role, names := range map[string][]string{"admins": r.Admins, "members": r.Members} {
		for _, n := range names {
			if !userName.MatchString(n) {
				return r, fmt.Errorf("members.yaml: %q is not a username", n)
			}
			if other, dup := seen[n]; dup {
				return r, fmt.Errorf("members.yaml: %s is listed under both %s and %s", n, other, role)
			}
			seen[n] = role
		}
	}
	if len(r.Admins) == 0 {
		return r, errors.New("members.yaml: a unit needs at least one admin")
	}
	return r, nil
}

// Role is a person's role in a roster: admin, member or "".
func (r Roster) Role(name string) string {
	switch {
	case slices.Contains(r.Admins, name):
		return "admin"
	case slices.Contains(r.Members, name):
		return "member"
	}
	return ""
}

// Only is the roster's one person, if it has exactly one.
func (r Roster) Only() (string, bool) {
	all := slices.Concat(r.Admins, r.Members)
	if len(all) != 1 {
		return "", false
	}
	return all[0], true
}

// Changed lists the people whose role differs between two rosters.
func Changed(before, after Roster) []string {
	var out []string
	for _, n := range slices.Concat(before.Admins, before.Members, after.Admins, after.Members) {
		if before.Role(n) != after.Role(n) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// Approval decides a pull request on members.yaml: it may be merged once an
// admin of the unit (by the roster on main) or a root admin approves it
// who neither wrote it nor has their role changed by it. authors wrote it:
// who opened it, first, and everyone who pushed to its branch, as an admin
// could otherwise add to someone else's pull request and approve the result.
func Approval(base, head Roster, authors []string, approvers, rootAdmins []string) (bool, string) {
	changed := Changed(base, head)
	// A unit of one person has nobody else to approve: its person's own
	// change goes in, as long as they stay its admin.
	if only, ok := base.Only(); ok && head.Role(only) == "admin" && !slices.ContainsFunc(authors, func(a string) bool { return a != only }) {
		return true, only + " is the only person of the unit and proposed it"
	}
	var refused []string
	for _, a := range approvers {
		switch {
		case len(authors) > 0 && a == authors[0]:
			refused = append(refused, a+" wrote it")
		case slices.Contains(authors, a):
			refused = append(refused, a+" pushed to it")
		case slices.Contains(changed, a):
			refused = append(refused, a+"'s own role changes")
		case base.Role(a) != "admin" && !slices.Contains(rootAdmins, a):
			refused = append(refused, a+" is not an admin")
		default:
			return true, "approved by " + a
		}
	}
	why := "needs the approval of an admin who did not write it and whose role it does not change"
	if len(changed) > 0 {
		why += " (changes: " + strings.Join(changed, ", ") + ")"
	}
	if len(refused) > 0 {
		why += "; not counted: " + strings.Join(refused, ", ")
	}
	return false, why
}

// SoleRoot tells whether a change of garrison's config was written by its
// only root admin alone: then nobody else could approve it, as in a unit of
// one person, and it goes in. roots are the people (see people): right
// after the setup, its first root admin is the only one.
func SoleRoot(authors, roots []string) (string, bool) {
	if len(roots) != 1 || len(authors) == 0 {
		return "", false
	}
	for _, a := range authors {
		if a != roots[0] {
			return "", false
		}
	}
	return roots[0], true
}

// people are the root admins but for the platform's own account, which
// every installation has and nobody works as.
func people(roots []string, platform string) []string {
	return slices.DeleteFunc(slices.Clone(roots), func(r string) bool { return r == platform })
}

// rootsOf are the root admins among the accounts, unlocked, and the
// platform's own account, a root admin the Git server does not store (it
// is the platform): its approvals count as a root admin's.
func rootsOf(users []gitserver.Account, platform string) []string {
	var roots []string
	for _, u := range users {
		if u.Root && !u.Locked {
			roots = append(roots, u.Name)
		}
	}
	if platform != "" && !slices.ContainsFunc(roots, func(r string) bool { return strings.EqualFold(r, platform) }) {
		roots = append(roots, platform)
	}
	return roots
}

// Sync sets up and applies every unit's members.
func (m *Members) Sync(ctx context.Context) error {
	if m.posted == nil {
		m.posted = map[string]string{}
	}
	if err := m.people(ctx); err != nil {
		return err
	}
	units, err := m.Git.Units(ctx, "")
	if err != nil {
		return err
	}
	users, err := m.users(ctx)
	if err != nil {
		return err
	}
	roots := rootsOf(users, m.Git.User)
	var errs []error
	present := map[string]bool{}
	for _, ns := range units {
		present[ns.Name] = true
		if ns.Name == PlatformUnit {
			if err := m.platform(ctx, roots); err != nil {
				errs = append(errs, fmt.Errorf("config of garrison: %w", err))
			}
		} else if err := m.unit(ctx, ns.Name, roots); err != nil {
			errs = append(errs, fmt.Errorf("members of %s: %w", ns.Name, err))
		}
		if err := m.accounts(ctx, ns.Name, users); err != nil {
			errs = append(errs, fmt.Errorf("agent accounts of %s: %w", ns.Name, err))
		}
		if err := m.keepCurrent(ctx, ns.Name); err != nil {
			errs = append(errs, fmt.Errorf("changes of %s: %w", ns.Name, err))
		}
	}
	if err := m.endLinks(ctx, roots); err != nil {
		errs = append(errs, fmt.Errorf("share links: %w", err))
	}
	// The agents of a unit that is gone: their accounts are locked, so
	// a unit made again under its name starts without them.
	for _, u := range users {
		rest, ok := strings.CutPrefix(u.FullName, AccountPrefix)
		ns, _, ok2 := strings.Cut(rest, "/")
		if !ok || !ok2 || present[ns] || u.Locked {
			continue
		}
		if err := m.lock(ctx, u); err != nil {
			errs = append(errs, err)
			continue
		}
		log.Printf("members: locked the account %s: its unit %s is gone", u.Name, ns)
		if err := m.keycloak(ctx, u.Name, rest, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// people gives every person of the realm their account on the Git
// server, a root admin's as one, and locks the accounts of the people
// switched off there. Without Keycloak (tests) it does nothing.
func (m *Members) people(ctx context.Context) error {
	if m.Keycloak == nil {
		return nil
	}
	realm, err := m.Keycloak.People(ctx)
	if err != nil {
		return fmt.Errorf("people: %w", err)
	}
	have, err := m.users(ctx)
	if err != nil {
		return err
	}
	for _, p := range realm {
		i := slices.IndexFunc(have, func(a gitserver.Account) bool { return strings.EqualFold(a.Name, p.Username) })
		if i >= 0 && (have[i].Kind != gitserver.KindPerson || (have[i].Root == p.Root && have[i].Email == p.Email && have[i].Locked == !p.Enabled)) {
			continue
		}
		if _, err := m.Git.Git.PutAccount(ctx, p.Username, gitserver.AccountIn{Kind: gitserver.KindPerson, Email: p.Email, Root: p.Root, Locked: !p.Enabled}); err != nil {
			return fmt.Errorf("the account of %s: %w", p.Username, err)
		}
		log.Printf("members: the account of %s is set (root admin: %v, switched off: %v)", p.Username, p.Root, !p.Enabled)
	}
	return nil
}

// keycloak enables or disables the agent's account in Keycloak, if there
// is one to keep.
func (m *Members) keycloak(ctx context.Context, account, id string, enabled bool) error {
	if m.Keycloak == nil {
		return nil
	}
	if err := m.Keycloak.Keep(ctx, account, id, enabled); err != nil {
		return fmt.Errorf("keycloak account %s: %w", account, err)
	}
	return nil
}

// lock keeps an agent's account from acting: the Git server refuses its
// tokens and the gateway's acting as it.
func (m *Members) lock(ctx context.Context, a gitserver.Account) error {
	_, err := m.Git.Git.PutAccount(ctx, a.Name, gitserver.AccountIn{Kind: a.Kind, Email: a.Email, FullName: a.FullName, Root: a.Root, Reader: a.Reader, Locked: true})
	return err
}

func (m *Members) users(ctx context.Context) ([]gitserver.Account, error) {
	return m.Git.Git.Accounts(ctx)
}

// accounts keeps the accounts of a unit's agents that have grants or
// routines: made when missing, writing to the repos their grants name and
// no others, and locked, with their access taken away, when their agent is
// gone or switched off. Nobody signs in with them: the gateway acts as
// them.
func (m *Members) accounts(ctx context.Context, ns string, users []gitserver.Account) error {
	g := m.Git
	if m.applied == nil {
		m.applied = map[string]string{}
	}
	list, _, err := g.Agents(ctx, ns, "main")
	if err != nil {
		return err
	}
	want := map[string]agents.Agent{}
	for _, a := range list {
		if a.NeedsAccount() {
			want[AgentAccount(&a)] = a
		}
	}
	var mine []gitserver.Account
	for _, u := range users {
		if strings.HasPrefix(u.FullName, AccountPrefix+ns+"/") {
			mine = append(mine, u)
		}
	}
	if len(want) == 0 && len(mine) == 0 {
		return nil
	}
	repos, err := g.Git.Repos(ctx, ns)
	if err != nil {
		return err
	}
	accounts := slices.Sorted(maps.Keys(want))
	for _, name := range accounts {
		a := want[name]
		i := slices.IndexFunc(users, func(u gitserver.Account) bool { return u.Name == name })
		if i < 0 || users[i].Locked {
			if _, err := g.Git.PutAccount(ctx, name, gitserver.AccountIn{Kind: gitserver.KindAgent, Email: name + "@agents.invalid", FullName: AccountPrefix + a.ID()}); err != nil {
				return fmt.Errorf("make %s: %w", name, err)
			}
			if i < 0 {
				log.Printf("members: made the account %s of the agent %s", name, a.ID())
			} else {
				log.Printf("members: unlocked the account %s of the agent %s", name, a.ID())
			}
			delete(m.applied, name)
		}
		if err := m.collaborations(ctx, ns, name, a.GrantedRepos(), repos); err != nil {
			return err
		}
		if err := m.keycloak(ctx, name, a.ID(), true); err != nil {
			return err
		}
	}
	for _, u := range mine {
		if _, ok := want[u.Name]; ok {
			continue
		}
		if err := m.collaborations(ctx, ns, u.Name, nil, repos); err != nil {
			return err
		}
		if !u.Locked {
			if err := m.lock(ctx, u); err != nil {
				return err
			}
			log.Printf("members: locked the account %s: its agent is gone, switched off or has no grants", u.Name)
		}
		// Without grants an agent still looks at the apps when a person asks
		// it: only one that is gone or switched off can no longer sign in.
		there := slices.ContainsFunc(list, func(a agents.Agent) bool { return AgentAccount(&a) == u.Name })
		if err := m.keycloak(ctx, u.Name, strings.TrimPrefix(u.FullName, AccountPrefix), there); err != nil {
			return err
		}
	}
	return nil
}

// collaborations gives account write access to the repos in granted and
// takes it away from every other repo of the unit. It is applied again
// only when either list changes.
func (m *Members) collaborations(ctx context.Context, ns, account string, granted []string, repos []gitserver.RepoOut) error {
	var names []string
	for _, r := range repos {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	key := ns + ":" + strings.Join(granted, ",") + "|" + strings.Join(names, ",")
	if m.applied[account] == key {
		return nil
	}
	for _, r := range repos {
		has, wants := r.Access[account] >= gitserver.Write, slices.Contains(granted, r.Name)
		if has == wants {
			continue
		}
		access := maps.Clone(r.Access)
		if access == nil {
			access = map[string]gitserver.Level{}
		}
		if wants {
			access[account] = gitserver.Write
		} else {
			delete(access, account)
		}
		if _, err := m.Git.Git.PutRepo(ctx, ns, r.Name, gitserver.RepoIn{Access: &access}); err != nil {
			return err
		}
		if wants {
			log.Printf("members: %s may now write to %s/%s", account, ns, r.Name)
		} else {
			log.Printf("members: %s may no longer write to %s/%s", account, ns, r.Name)
		}
	}
	m.applied[account] = key
	return nil
}

func (m *Members) unit(ctx context.Context, ns string, roots []string) error {
	g := m.Git
	u, err := g.Git.Unit(ctx, ns)
	if err != nil {
		return err
	}
	// config: created with the unit's first admins, its creators.
	if _, err := g.Git.Repo(ctx, ns, ConfigRepo); notFound(err) {
		owners := slices.Clone(u.Admins)
		if len(owners) == 0 {
			return errors.New("no owner to make the first admin")
		}
		data, _ := yaml.Marshal(Roster{Admins: owners, Members: []string{}})
		// templates/unit-config: members.yaml is its header.
		files := templates.Files(templates.Unit)
		files[MembersFile] += string(data)
		if err := m.createConfig(ctx, ns, "Who may change this unit, its apps, and what the agents may do here", "First admins: the unit's creators", files); err != nil {
			return err
		}
		log.Printf("members: %s/config made, admins %v", ns, owners)
		if m.Events != nil {
			m.Events.Record(ctx, events.Event{Source: events.SourceGateway, Kind: events.KindUnit, Status: events.StatusOK,
				Unit: ns, Audience: events.AudienceMembers, Actor: owners[0],
				Title:  fmt.Sprintf("The unit %s is set up: its config repo, with %s as its first admin", ns, strings.Join(owners, ", ")),
				Detail: "Its channel follows in moments. Make its repos, and propose its apps in stacks/ of its config.",
				Key:    "unit:" + ns + ":" + time.Now().UTC().Format(time.RFC3339)})
		}
	} else if err != nil {
		return err
	}
	// Apply members.yaml on main to the unit.
	raw, err := g.Git.Read(ctx, ns, ConfigRepo, MembersFile, "main")
	if err != nil {
		return err
	}
	roster, err := ParseRoster(raw)
	// One person approves nobody's change but their own: the rule asks for
	// no approval, garrison/approval for theirs (see Approval).
	required := 1
	if _, alone := roster.Only(); err == nil && alone {
		required = 0
	}
	// Where agents decide, no approval is needed: garrison/approval still
	// keeps what stays with people (agents.PeopleDecide).
	auto, aerr := m.Git.Autonomy(ctx, ns)
	if aerr != nil {
		return aerr
	}
	if auto.Agents() {
		required = 0
	}
	if err := m.protect(ctx, ns, []string{"admins"}, required, auto.Agents()); err != nil {
		return err
	}
	if err != nil {
		return err // keep the unit's people as they are
	}
	if !sameNames(u.Admins, roster.Admins) || !sameNames(u.Members, roster.Members) {
		if _, err := g.Git.PutUnit(ctx, ns, gitserver.UnitIn{Admins: roster.Admins, Members: nonNilNames(roster.Members)}); err != nil {
			return err
		}
		log.Printf("members: %s: admins %v, members %v", ns, roster.Admins, roster.Members)
	}
	m.deleteMerged(ctx, ns)
	if err := m.protectApps(ctx, ns, roster, auto.Agents()); err != nil {
		return err
	}
	return m.approvals(ctx, ns, &roster, roots)
}

func sameNames(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func nonNilNames(n []string) []string {
	if n == nil {
		return []string{}
	}
	return n
}

// deleteMerged sets whether merging a change deletes its branch, in every
// repo of the unit: it does, but not in a repo that an app deploys from a
// branch besides main, such as dev, so merging dev into main does not
// delete dev, and its environment with it. A repo it cannot set is logged
// and left for the next sync: the rest of the sync goes on.
func (m *Members) deleteMerged(ctx context.Context, ns string) {
	repos, err := m.Git.Repos(ctx, "", ns)
	if err != nil {
		log.Printf("members: %s: deleting merged branches: %v", ns, err)
		return
	}
	envs, err := m.Git.environments(ctx, ns)
	if err != nil {
		log.Printf("members: %s: deleting merged branches: %v", ns, err)
		return
	}
	keeps := map[string]bool{}
	for _, e := range envs {
		if e.Branch != "main" {
			keeps[e.Repo] = true
		}
	}
	for _, r := range repos {
		keep := keeps[r.Name]
		if r.DeleteMerged == !keep || r.Archived {
			continue
		}
		if _, err := m.Git.Git.PutRepo(ctx, ns, r.Name, gitserver.RepoIn{KeepBranches: &keep}); err != nil {
			log.Printf("members: %s/%s: deleting merged branches: %v", ns, r.Name, err)
			continue
		}
		if keep {
			log.Printf("members: %s/%s keeps a change's branch when it is merged: an app deploys its branches", ns, r.Name)
		} else {
			log.Printf("members: %s/%s now deletes a change's branch when it is merged", ns, r.Name)
		}
	}
}

// platform keeps garrison/config, which holds the agents, for every
// unit. It has no members.yaml: root admins approve and merge its
// changes.
func (m *Members) platform(ctx context.Context, roots []string) error {
	ns := PlatformUnit
	if _, err := m.Git.Git.Repo(ctx, ns, ConfigRepo); notFound(err) {
		if err := m.createConfig(ctx, ns, "Garrison's agents, for every unit; root admins approve changes", "The operator and the commander", agents.PlatformFiles()); err != nil {
			return err
		}
		log.Printf("members: %s/config made", ns)
	} else if err != nil {
		return err
	}
	// The only root admin has nobody to approve their change: the rule
	// asks for no approval then, garrison/approval for theirs (see SoleRoot).
	required := 1
	if len(people(roots, m.Git.User)) == 1 {
		required = 0
	}
	if err := m.protect(ctx, ns, []string{"root"}, required, false); err != nil {
		return err
	}
	m.deleteMerged(ctx, ns)
	return m.approvals(ctx, ns, nil, roots)
}

// createConfig makes a unit's config repo with files, in one commit.
// The repo is made empty, without a branch, so nobody can branch off it
// until the commit with every file is in. Should the files not go in, the
// repo goes again, so the next pass makes it anew instead of finding it
// there and taking it as set up.
func (m *Members) createConfig(ctx context.Context, ns, description, message string, files map[string]string) error {
	g := m.Git
	public := false
	if _, err := g.Git.PutRepo(ctx, ns, ConfigRepo, gitserver.RepoIn{Description: &description, Private: &public}); err != nil {
		return err
	}
	var ops []gitserver.FileChange
	for _, path := range sortedKeys(files) {
		ops = append(ops, gitserver.FileChange{Path: path, Content: []byte(files[path])})
	}
	var err error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(m.retryWait()):
			}
		}
		if _, err = g.Git.Commit(ctx, ns, ConfigRepo, gitserver.CommitIn{Branch: "main", Message: message, Files: ops}); err == nil {
			return nil
		}
	}
	if derr := g.Git.DeleteRepo(context.WithoutCancel(ctx), ns, ConfigRepo); derr != nil {
		return fmt.Errorf("%w; and %s/config, made without its files, stays: %v", err, ns, derr)
	}
	return fmt.Errorf("%s/config without its files, taken away again: %w", ns, err)
}

func (m *Members) retryWait() time.Duration {
	if m.RetryWait > 0 {
		return m.RetryWait
	}
	return time.Second
}

// protect keeps config's main branch changing only by approved changes.
// mergers approve and merge (roles: admins, root). Only the platform's own
// account pushes there: the app's secrets form writes the encrypted
// secrets an admin sets (secrets.Store), which have no diff to review.
func (m *Members) protect(ctx context.Context, ns string, mergers []string, approvals int, platformMerges bool) error {
	merge := slices.Clone(mergers)
	// Where agents decide, the platform's account merges what they decide.
	if platformMerges {
		merge = append(merge, m.Git.User)
	}
	return m.setRule(ctx, ns, ConfigRepo, &gitserver.Rule{
		Branch: "main", Push: []string{m.Git.User},
		Approvals: approvals, Approvers: mergers, Mergers: merge,
		Checks: []string{ApprovalContext}, Review: true, Rejections: true, DismissStale: true,
	})
}

// setRule makes the rule of a repo's main what rule says; nil removes it.
// It is written only when it differs.
func (m *Members) setRule(ctx context.Context, ns, repo string, rule *gitserver.Rule) error {
	r, err := m.Git.Git.Repo(ctx, ns, repo)
	if err != nil {
		return err
	}
	var rules []gitserver.Rule
	var have *gitserver.Rule
	for _, x := range r.Rules {
		if x.Branch == "main" {
			have = &x
			continue
		}
		rules = append(rules, x)
	}
	if sameRule(rule, have) {
		return nil
	}
	if rule != nil {
		rules = append(rules, *rule)
	}
	if rules == nil {
		rules = []gitserver.Rule{}
	}
	_, err = m.Git.Git.PutRepo(ctx, ns, repo, gitserver.RepoIn{Rules: &rules})
	return err
}

// sameRule tells whether two rules are the same; lists compare as sets.
func sameRule(a, b *gitserver.Rule) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Branch == b.Branch && a.Approvals == b.Approvals && a.Rejections == b.Rejections && a.DismissStale == b.DismissStale && a.Build == b.Build && a.Review == b.Review &&
		sameNames(a.Push, b.Push) && sameNames(a.Approvers, b.Approvers) && sameNames(a.Mergers, b.Mergers) && sameNames(a.Checks, b.Checks)
}

// protectApps keeps main of a unit's other repos, its apps': it changes
// only by changes whose build passed, in every unit, so nobody breaks what
// runs by a push. A unit of more than one person, whose agents do not
// decide, also asks for the approval of another of its people, so nobody
// deploys alone what the others have not seen. The platform's own account
// still pushes: the installer and the moves between units fill repos by it.
func (m *Members) protectApps(ctx context.Context, ns string, roster Roster, agentsDecide bool) error {
	people := map[string]bool{}
	for _, p := range slices.Concat(roster.Admins, roster.Members) {
		people[p] = true
	}
	rule := &gitserver.Rule{Branch: "main", Push: []string{m.Git.User}, Build: true, Review: true, Rejections: true, DismissStale: true}
	// Where agents decide (autonomy.yaml), main takes changes without an
	// approval, as in a unit of one person.
	if len(people) > 1 && !agentsDecide {
		rule.Approvals, rule.Approvers = 1, []string{"admins", "members"}
	}
	repos, err := m.Git.Repos(ctx, "", ns)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range repos {
		if r.Name == ConfigRepo {
			continue
		}
		if err := m.setRule(ctx, ns, r.Name, rule); err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: %w", ns, r.Name, err))
		}
	}
	return errors.Join(errs...)
}

// approvals posts garrison/approval on every open pull request of config:
// its agents must be valid, and it needs an approval by Approval. base is
// members.yaml on main; nil for garrison, which has none and whose changes
// root admins approve.
func (m *Members) approvals(ctx context.Context, ns string, base *Roster, roots []string) error {
	g := m.Git
	prs, err := g.Git.Changes(ctx, ns, ConfigRepo, gitserver.ChangeQuery{})
	if err != nil {
		return err
	}
	var pushed map[string][]string
	if len(prs) > 0 {
		if pushed, err = g.Pushers(ctx, ns, ConfigRepo); err != nil {
			return err
		}
	}
	for _, pr := range prs {
		state, desc := "pending", ""
		head, before := Roster{}, Roster{}
		var rosterErr error
		if base != nil {
			before = *base
			if raw, err := g.Git.Read(ctx, ns, ConfigRepo, MembersFile, pr.HeadSHA); err != nil {
				rosterErr = errors.New("members.yaml is missing")
			} else {
				head, rosterErr = ParseRoster(raw)
			}
		}
		list, problems, err := g.Agents(ctx, ns, pr.HeadSHA)
		if err != nil {
			return err
		}
		more, err := g.grantProblems(ctx, ns, list)
		if err != nil {
			return err
		}
		problems = append(problems, more...)
		more, err = g.modelProblems(ctx, ns, pr.HeadSHA, list)
		if err != nil {
			return err
		}
		problems = append(problems, more...)
		stacks, err := g.stackProblems(ctx, ns, pr.HeadSHA)
		if err != nil {
			return err
		}
		if ns == PlatformUnit {
			for _, check := range []func(context.Context, string) (string, error){g.copiesProblem, g.poolsProblem, g.renamesProblem, g.machineProblem, g.offsiteProblem, g.homeProblem} {
				if why, err := check(ctx, pr.HeadSHA); err != nil {
					return err
				} else if why != "" {
					problems = append(problems, why)
				}
			}
		}
		number := int(pr.Number)
		if ns == PlatformUnit && strings.HasPrefix(pr.Head, SkillBranch) {
			files, err := g.pullFiles(ctx, ns, ConfigRepo, number)
			if err != nil {
				return err
			}
			if why := skillOnly(files); why != "" {
				problems = append(problems, why)
			}
		}
		if ns == PlatformUnit && strings.HasPrefix(pr.Head, BlueprintBranch) {
			files, err := g.pullFiles(ctx, ns, ConfigRepo, number)
			if err != nil {
				return err
			}
			if why := blueprintOnly(pr.Head, files); why != "" {
				problems = append(problems, why)
			}
		}
		if ns == PlatformUnit && strings.HasPrefix(pr.Head, ChainBranch) {
			files, err := g.pullFiles(ctx, ns, ConfigRepo, number)
			if err != nil {
				return err
			}
			if why := chainOnly(pr.Head, files); why != "" {
				problems = append(problems, why)
			}
		}
		var listed []string // what a failure comments in full
		if rosterErr != nil {
			state, desc = "failure", rosterErr.Error()
		} else if len(problems) > 0 {
			state, desc = "failure", "agents: "+strings.Join(problems, "; ")
			listed = problems
		} else if len(stacks) > 0 {
			state, desc = "failure", "stacks: "+strings.Join(stacks, "; ")
			listed = stacks
		} else {
			// The approvals that count: given on the change's head, by
			// someone who could approve then.
			var approvers, all []string
			for _, r := range latestReviews(pr.Reviews) {
				if r.State != gitserver.Approved || r.Dismissed || r.Commit != pr.HeadSHA {
					continue
				}
				all = append(all, r.Author)
				if r.Counts {
					approvers = append(approvers, r.Author)
				}
			}
			// Who wrote it: who opened it, and who pushed to its branch.
			authors := []string{pr.Author}
			for _, who := range pushed[pr.Head] {
				if !slices.Contains(authors, who) {
					authors = append(authors, who)
				}
			}
			ok, why := Approval(before, head, authors, approvers, roots)
			if ns == PlatformUnit && !ok {
				// The only root admin has nobody to approve their own
				// change (nobody approves their own change): it goes in,
				// and merging is their review.
				if only, alone := SoleRoot(authors, people(roots, g.User)); alone {
					ok, why = true, only+" is the only root admin: merging it is the review"
				}
			}
			if !ok && ns != PlatformUnit {
				// Where agents decide, a change of what does not stay with
				// people needs no approval; taking the decision back from
				// the agents never does.
				if free, whyFree, err := g.agentsDecide(ctx, ns, number, pr.HeadSHA); err != nil {
					return err
				} else if free {
					ok, why = true, whyFree
				}
			}
			if ok && ns != PlatformUnit {
				// A transfer takes an app to another unit: its admins
				// take it in.
				both, whyNot, err := g.transferApproval(ctx, ns, pr.HeadSHA, authors, all, roots)
				if err != nil {
					return err
				}
				if !both {
					ok, why = false, whyNot
				}
			}
			desc = why
			if ok {
				state = "success"
			}
		}
		if len(desc) > 250 {
			desc = textcut.To(desc, 250)
		}
		key := pr.HeadSHA + " " + state + " " + desc
		if m.posted[pr.HeadSHA] == key {
			continue
		}
		if err := g.Git.SetCheck(ctx, ns, ConfigRepo, pr.HeadSHA, gitserver.CheckIn{Context: ApprovalContext, State: state, Description: desc}); err != nil {
			return err
		}
		m.posted[pr.HeadSHA] = key
		log.Printf("members: %s/config#%d: %s: %s", ns, pr.Number, state, desc)
		if len(listed) > 0 {
			if err := g.commentFailure(ctx, ns, number, pr.HeadSHA, listed); err != nil {
				log.Printf("members: %s/config#%d: comment: %v", ns, pr.Number, err)
			}
		}
	}
	return nil
}

// latestReviews keeps each reviewer's last approval or request for
// changes: a later one replaces what they said before.
func latestReviews(all []gitserver.Review) []gitserver.Review {
	last := map[string]int{}
	var out []gitserver.Review
	for _, r := range all {
		if r.State == gitserver.Commented {
			continue
		}
		if i, ok := last[r.Author]; ok {
			out[i] = r
			continue
		}
		last[r.Author] = len(out)
		out = append(out, r)
	}
	return out
}

// copiesProblem is what is wrong with garrison's storage/copies.yaml at
// ref, the copies between machines; "" if nothing, or if there is none.
func (g *Git) copiesProblem(ctx context.Context, ref string) (string, error) {
	data, err := (configFiles{g: g, ns: PlatformUnit, ref: ref}).Read(ctx, stack.CopiesFile)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := stack.ParseCopies([]byte(data)); err != nil {
		return stack.CopiesFile + ": " + err.Error(), nil
	}
	return "", nil
}

// poolsProblem is what is wrong with garrison's storage/pools.yaml at ref,
// the machines' pools; "" if nothing, or if there is none.
func (g *Git) poolsProblem(ctx context.Context, ref string) (string, error) {
	data, err := (configFiles{g: g, ns: PlatformUnit, ref: ref}).Read(ctx, stack.PoolsFile)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := stack.ParsePools([]byte(data)); err != nil {
		return stack.PoolsFile + ": " + err.Error(), nil
	}
	return "", nil
}

// renamesProblem is what is wrong with garrison's machines/renames/*.yaml
// at ref, the machines to rename: names that cannot be a machine's, or two
// requests for one name; "" if nothing. Whether the machine exists the
// deployer finds, and says in the feed.
func (g *Git) renamesProblem(ctx context.Context, ref string) (string, error) {
	f := configFiles{g: g, ns: PlatformUnit, ref: ref}
	list, err := f.List(ctx, stack.RenameDir)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var why []string
	to := map[string]string{}
	for _, e := range list {
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".yaml") {
			continue
		}
		rel := stack.RenameDir + "/" + e.Name
		data, err := f.Read(ctx, rel)
		if err != nil {
			return "", err
		}
		r, err := stack.ParseRename([]byte(data))
		if err != nil {
			why = append(why, rel+": "+err.Error())
			continue
		}
		if other, ok := to[r.To]; ok {
			why = append(why, fmt.Sprintf("%s and %s both name a machine %s", other, rel, r.To))
		}
		to[r.To] = rel
	}
	return strings.Join(why, "; "), nil
}

// homeProblem is what is wrong with garrison's network/home.yaml at ref, the
// apps that may reach devices of the home; "" if nothing, or if there is none.
func (g *Git) homeProblem(ctx context.Context, ref string) (string, error) {
	data, err := (configFiles{g: g, ns: PlatformUnit, ref: ref}).Read(ctx, stack.HomeFile)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := stack.ParseHome([]byte(data)); err != nil {
		return stack.HomeFile + ": " + err.Error(), nil
	}
	return "", nil
}

// offsiteProblem is what is wrong with garrison's storage/offsite.yaml at
// ref, the off-site backups; "" if nothing, or if there is none.
func (g *Git) offsiteProblem(ctx context.Context, ref string) (string, error) {
	f := configFiles{g: g, ns: PlatformUnit, ref: ref}
	data, err := f.Read(ctx, stack.OffsiteFile)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	o, err := stack.ParseOffsite([]byte(data))
	if err != nil {
		return stack.OffsiteFile + ": " + err.Error(), nil
	}
	for _, b := range o.Offsite {
		for _, name := range []string{b.Password, b.Env} {
			if name == "" {
				continue
			}
			if _, err := f.Read(ctx, "secrets/"+name+".yaml"); errors.Is(err, agents.ErrNotExist) {
				return fmt.Sprintf("%s: garrison has no secret %s: a root admin sets it on the dashboard's Secrets page first", stack.OffsiteFile, name), nil
			} else if err != nil {
				return "", err
			}
		}
	}
	return "", nil
}

// failureMark marks the approval check's comment on a commit, so that it
// is written once per commit, also after a restart.
const failureMark = "<!-- garrison/approval %s -->"

// commentFailure writes on a config pull request, once per commit, what
// the approval check refuses, in full: a commit status holds only 250
// characters, and a refusal names its ways out. The pull request's people
// read it there; an agent with on_check reads it too.
func (g *Git) commentFailure(ctx context.Context, ns string, number int, sha string, problems []string) error {
	c, err := g.Git.Change(ctx, ns, ConfigRepo, int64(number))
	if err != nil {
		return err
	}
	mark := fmt.Sprintf(failureMark, sha)
	for _, c := range c.Comments {
		if strings.Contains(c.Body, mark) {
			return nil
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The check %s refuses this change as of %.12s, so it cannot be merged:\n\n", ApprovalContext, sha)
	for _, p := range problems {
		b.WriteString("- " + p + "\n")
	}
	b.WriteString("\nPush a fix to this branch, or ask an agent in the unit's channel to propose one.\n\n" + mark)
	_, err = g.Git.Comment(ctx, ns, ConfigRepo, int64(number), b.String())
	return err
}

// Roster reads a unit's members.yaml on main, for the agent.
func (g *Git) Roster(ctx context.Context, as, ns string) (string, error) {
	return g.Read(ctx, as, ns, ConfigRepo, MembersFile)
}

// Run syncs now and then every interval, logging failures.
func (m *Members) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := m.Sync(ctx); err != nil {
			log.Printf("members: %v", err)
		}
		if !hooks.Sleep(ctx, interval, m.Wake) {
			return
		}
	}
}
