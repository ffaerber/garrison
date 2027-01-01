package gitops

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/certs"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/hostnames"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/storage"
)

// App is one deployed environment of an app: a stack of a unit other
// than garrison, stacks/<name>.yaml in its config repo, deployed from the
// branch of its source repo named after the environment, or as config says.
type App struct {
	Unit        string `json:"unit"`
	Repo        string `json:"repo"` // the stack's name: config/stacks/<repo>.yaml
	Environment string `json:"environment"`
	Stack       string `json:"stack"`  // Swarm stack name: the environment's hostname
	Commit      string `json:"commit"` // of the source repo's branch; of config without a source
	Source      string `json:"source,omitempty"`
	// Commits are the other repos' commits its images name
	// ({{commit:<repo>}}), by repo.
	Commits map[string]string `json:"commits,omitempty"`
	Spec    string            `json:"spec,omitempty"` // a hash of the stack file, which redeploys when it changes
	// Private: the environment is behind the sign-in, at Hosts, its
	// hostnames: the entry point's and those of its public services.
	Private bool `json:"private,omitempty"`
	// UnitOnly: only the unit's people open it (private: unit).
	UnitOnly bool     `json:"unit_only,omitempty"`
	Hosts    []string `json:"hosts,omitempty"`
	// Held: a restore failed partway and could not be undone, so its data
	// are of mixed times; it is not deployed, which would start it, until
	// a restore of it is done. Why, for the feed.
	Held string `json:"held,omitempty"`
	// Starting: its last deploy is not known to run yet (appruns.go).
	Starting *Starting `json:"starting,omitempty"`
}

func appKey(ns, repo, env string) string { return ns + "/" + repo + "@" + env }

// ingressKey is the ingress key of the environment deployed as stack (see
// render.IngressHeader): derived from the admin password, so it is the same
// on every deploy and nothing has to keep it. One key tells nothing about
// another's.
func (c *Config) ingressKey(stack string) string {
	if c.password == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(c.password))
	m.Write([]byte("garrison ingress v1 " + stack))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// options are how an environment of s is rendered at commit. The main
// environment gets the unit's stored secrets that s names, decrypted
// from config's checkout in cfgDir; other environments, which run code not
// yet merged, get generated values.
func (c *Config) options(ctx context.Context, s *stack.Stack, env, commit string, commits map[string]string, cfgDir string) (render.Options, error) {
	o := render.Options{Environment: env, Domain: c.Domain, Commit: commit, Commits: commits, IngressKey: c.ingressKey(render.StackName(s, env)),
		Members: unitPeople(cfgDir), CertResolver: c.CertResolver}
	if c.CertResolver == "" {
		o.TLS = c.unitCert(s.Unit)
	}
	o.PoolKinds, o.PoolTrouble = c.poolKinds(ctx)
	if env != stack.MainEnvironment {
		return o, nil
	}
	o.Devices = c.homeDevices().Of(s.Unit, s.Name)
	o.Domains = c.liveDomains(s.Unit)
	stored := storedSecrets(cfgDir, s)
	if len(stored) == 0 {
		return o, nil
	}
	if c.Keys == nil {
		return o, errNoKeys
	}
	o.Secrets = map[string]render.Stored{}
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		value, err := c.Keys.Decrypt(ctx, s.Unit, stored[name])
		if err != nil {
			return o, fmt.Errorf("the secret %s: %w", name, err)
		}
		sum := sha256.Sum256(stored[name])
		o.Secrets[name] = render.Stored{Value: value, Version: hex.EncodeToString(sum[:6])}
	}
	return o, nil
}

// unitPeople are the admins and members of members.yaml in config's
// checkout in cfgDir, sorted, each once.
func unitPeople(cfgDir string) []string {
	data, err := os.ReadFile(filepath.Join(cfgDir, "members.yaml"))
	if err != nil {
		return nil
	}
	var m struct {
		Admins  []string `yaml:"admins"`
		Members []string `yaml:"members"`
	}
	if yaml.Unmarshal(data, &m) != nil {
		return nil
	}
	var out []string
	for _, p := range slices.Concat(m.Admins, m.Members) {
		if personName.MatchString(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// personName is what an account may be called.
var personName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// errNoKeys: the deployer on the host, without the units' keys, leaves
// apps with stored secrets to the one in Swarm.
var errNoKeys = errors.New("stored secrets are decrypted only by the deployer in Swarm")

// storedSecrets are the files, in config's checkout in cfgDir, of the
// stored secrets s names.
func storedSecrets(cfgDir string, s *stack.Stack) map[string][]byte {
	out := map[string][]byte{}
	for _, svc := range s.ServiceNames() {
		for _, name := range s.Services[svc].Secrets {
			if _, ok := out[name]; ok || !secrets.Name.MatchString(name) {
				continue
			}
			if data, err := os.ReadFile(filepath.Join(cfgDir, filepath.FromSlash(secrets.Path(name)))); err == nil {
				out[name] = data
			}
		}
	}
	return out
}

// mainSpec is the main environment's spec: the stack file's, and the stored
// secrets it gets, so that a changed secret redeploys it.
func mainSpec(spec string, stored map[string][]byte) string {
	if len(stored) == 0 {
		return spec
	}
	h := sha256.New()
	h.Write([]byte(spec))
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		h.Write([]byte("\x00" + name + "\x00"))
		h.Write(stored[name])
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (c *Config) claimsFile() string {
	if c.ClaimsFile != "" {
		return c.ClaimsFile
	}
	return filepath.Join(c.WorkDir, "claims.json")
}

// Units are the units whose apps the deployer deploys: every
// organisation but its own.
func (c *Config) Units(ctx context.Context) ([]string, error) { return c.units(ctx) }

// KeepsSecrets tells whether ns keeps secrets the deployer holds keys for:
// every unit with apps, and the platform's own, Org, whose secrets are
// the LLM providers' keys.
func (c *Config) KeepsSecrets(ctx context.Context, ns string) (bool, error) {
	if ns == c.Org {
		return true, nil
	}
	nss, err := c.units(ctx)
	return slices.Contains(nss, ns), err
}

func (c *Config) units(ctx context.Context) ([]string, error) {
	us, err := c.Git.Units(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, u := range us {
		if u.Name != c.Org && stackName.MatchString(u.Name) {
			out = append(out, u.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// MaxPreviews is how many pull requests of a repo get a preview at once:
// the newest.
const MaxPreviews = 3

// previews are the open pull requests of a repo that get a preview, by
// number, with their newest commit: the newest, from branches of the repo
// itself.
func (c *Config) previews(ctx context.Context, org, repo string) (map[int]string, error) {
	chs, err := c.Git.Changes(ctx, org, repo, gitserver.ChangeQuery{State: "open"})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(chs, func(a, b gitserver.ChangeOut) int { return int(b.Number - a.Number) })
	out := map[int]string{}
	for _, ch := range chs {
		if len(out) == MaxPreviews {
			break
		}
		if ch.HeadSHA != "" {
			out[int(ch.Number)] = ch.HeadSHA
		}
	}
	return out, nil
}

// heads are a repo's branches with their newest commits, all of them: a
// branch missing here is an environment taken down.
func (c *Config) heads(ctx context.Context, org, repo string) (map[string]string, error) {
	bs, err := c.Git.Branches(ctx, org, repo)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, b := range bs {
		out[b.Name] = b.SHA
	}
	return out, nil
}

// checkout brings a branch of a repo to its tip in dir and returns the commit.
// A checkout that cannot be brought there is made anew: a power loss leaves
// some of its files empty, which git does not mend.
func (c *Config) checkout(ctx context.Context, org, repo, branch, dir string) (string, error) {
	remote := fmt.Sprintf("%s/%s/%s.git", c.gitURL(), org, repo)
	var broken error
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		var commit string
		for _, args := range [][]string{
			{"-C", dir, "fetch", "-q", remote, branch},
			{"-C", dir, "reset", "-q", "--hard", "FETCH_HEAD"},
			{"-C", dir, "clean", "-qfdx"},
			{"-C", dir, "rev-parse", "HEAD"},
		} {
			if commit, broken = c.git(ctx, args...); broken != nil {
				break
			}
		}
		if broken == nil {
			return commit, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	// The old one is kept aside, as the Git server may only be away.
	aside := dir + ".broken"
	if err := os.RemoveAll(aside); err != nil {
		return "", err
	}
	if broken != nil {
		if err := os.Rename(dir, aside); err != nil {
			return "", err
		}
	} else if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if _, err := c.git(ctx, "clone", "-q", "--branch", branch, remote, dir); err != nil {
		if broken == nil {
			return "", err
		}
		os.RemoveAll(dir)
		return "", errors.Join(broken, os.Rename(aside, dir))
	}
	if broken != nil {
		log.Printf("%s/%s: its checkout was made anew: %v", org, repo, broken)
		os.RemoveAll(aside)
	}
	return c.git(ctx, "-C", dir, "rev-parse", "HEAD")
}

// reserved reads root's reserved hostnames from the platform repo's checkout.
func (c *Config) reserved() []string {
	data, err := os.ReadFile(filepath.Join(c.WorkDir, "repos", "platform", "reserved-hostnames.yaml"))
	if err != nil {
		return nil
	}
	var doc struct {
		Reserved []string `yaml:"reserved"`
	}
	yaml.Unmarshal(data, &doc)
	return doc.Reserved
}

// syncApps deploys every environment of every app, removes environments
// whose branch or repo is gone, and keeps hostname claims. It returns the
// apps now deployed. An app that cannot be read or deployed keeps running
// at its previous commit, if it had one, and its error is reported.
func (c *Config) syncApps(ctx context.Context, force bool, prev map[string]App) (map[string]App, []error) {
	// Forced: every environment deployed is deployed again, now or, if it
	// cannot be now, in a later sync (Config.redo).
	if force {
		for key := range prev {
			c.again(key)
		}
	}
	next := map[string]App{}
	keep := func(key string) {
		if a, ok := prev[key]; ok {
			next[key] = a
		}
	}
	keepApp := func(ns, repo string) {
		for k, a := range prev {
			if a.Unit == ns && a.Repo == repo {
				next[k] = a
			}
		}
	}
	deployedIn := func(ns string) bool {
		for _, a := range prev {
			if a.Unit == ns {
				return true
			}
		}
		return false
	}
	keepUnit := func(ns string) {
		for k, a := range prev {
			if a.Unit == ns {
				next[k] = a
			}
		}
	}

	units, err := c.units(ctx)
	if err != nil {
		// Without the list, nothing may be taken down.
		return prev, []error{fmt.Errorf("list units: %w", err)}
	}
	// Apps pull their images from the registry with the platform's pull
	// secret, which apply.Stack copies into each app's namespace.
	reg := hostnames.NewRegistry(c.reserved())
	if err := reg.Load(c.claimsFile()); err != nil {
		return prev, []error{err}
	}
	// Apps that move to another unit first: the sync below then takes the
	// old environments down and deploys the new ones.
	c.transfers(ctx, units, prev)
	var errs []error
	// Failures come back on every sync until fixed: the feed gets each once.
	fail := func(ns, repo, commit string, format string, a ...any) {
		err := fmt.Errorf(format, a...)
		log.Printf("apps: %v", err)
		errs = append(errs, err)
		sum := sha256.Sum256([]byte(err.Error()))
		c.record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: ns, Repo: repo, Commit: commit,
			Title: err.Error(), Key: "deployer-failed:" + hex.EncodeToString(sum[:12])})
	}

	declared := map[string]bool{} // ns/name of every stack in a config repo
	for _, ns := range units {
		cfgDir := filepath.Join(c.WorkDir, "apps", ns, "config", "@main")
		cfgCommit, err := c.checkout(ctx, ns, "config", "main", cfgDir)
		if err != nil {
			// A unit just made has no config for a few seconds, until the
			// gateway sets it up: with nothing deployed there is nothing to
			// report. A config gone from a unit with apps is.
			if strings.Contains(err.Error(), "Repository not found") && !deployedIn(ns) {
				log.Printf("apps: %s has no config yet", ns)
				continue
			}
			fail(ns, "", "", "fetch %s/config: %v", ns, err)
			keepUnit(ns)
			continue
		}
		own, err := c.ownDomains(ctx, ns, cfgDir, time.Now())
		if err != nil {
			fail(ns, "", cfgCommit, "%v", err)
		}
		pending, held, merrs := c.pendingMigrations(ctx, ns, cfgDir)
		for _, err := range merrs {
			fail(ns, "", cfgCommit, "%v", err)
		}
		heldApps := map[string]App{}          // what the held environments would deploy
		pubs := map[string][]agents.Publish{} // other units' publishes.yaml, read once per sync
		files, _ := filepath.Glob(filepath.Join(cfgDir, stack.Dir, "*.yaml"))
		parsed := map[string]*stack.Stack{} // the unit's stacks that could be read, by name
		for _, file := range files {
			name := strings.TrimSuffix(filepath.Base(file), ".yaml")
			declared[ns+"/"+name] = true
			data, err := os.ReadFile(file)
			var s *stack.Stack
			if err == nil {
				s, err = stack.ParseIn(data, ns, name)
			}
			if err != nil {
				fail(ns, "", cfgCommit, "%s/config/%s/%s.yaml: %v", ns, stack.Dir, name, err)
				keepApp(ns, name)
				continue
			}
			// Another unit's shares only while it publishes them here, and
			// read-only unless it lets this one write: the stack follows
			// what the owner says, and redeploys when it changes.
			var dropped []string
			s, dropped = c.withPublishes(ctx, s, pubs)
			if len(dropped) > 0 {
				log.Printf("apps: %s/%s: deployed without %s: not published to %s (publishes.yaml there)", ns, name, strings.Join(dropped, ", "), ns)
			}
			data = append(data, []byte("\x00shares:"+shareSig(s))...)
			// A new certificate of the unit redeploys its apps, which name it.
			if c.CertResolver != "" {
				data = append(data, []byte("\x00acme:"+c.CertResolver)...)
			} else if crt := c.unitCert(ns); crt != nil {
				data = append(data, []byte("\x00tls:"+certs.Sum(crt.Chain))...)
			}
			// A stack that names {{members}} redeploys when they change.
			if bytes.Contains(data, []byte("{{members}}")) {
				data = append(data, []byte("\x00"+strings.Join(unitPeople(cfgDir), ","))...)
			}
			sum := sha256.Sum256(data)
			fileSpec := hex.EncodeToString(sum[:8])
			withSecrets := mainSpec(fileSpec, storedSecrets(cfgDir, s))
			// Environments and the commit each is deployed at: the source
			// repo's branches named in the stack, and a preview of each of
			// its open pull requests; without a source, main as config says.
			from := map[string]string{}
			var previews []string
			if s.Source == "" {
				from[stack.MainEnvironment] = cfgCommit
			} else {
				heads, err := c.heads(ctx, ns, s.Source)
				if err != nil {
					fail(ns, "", cfgCommit, "%s/%s: its source %s/%s: %v", ns, name, ns, s.Source, err)
					keepApp(ns, name)
					continue
				}
				for _, env := range s.Branches() {
					if sha, ok := heads[env]; ok {
						from[env] = sha
					}
				}
				if _, ok := s.Environments[stack.PreviewEnvironment]; ok {
					prs, err := c.previews(ctx, ns, s.Source)
					if err != nil {
						fail(ns, s.Source, "", "pull requests of %s/%s: %v", ns, s.Source, err)
						keepApp(ns, name)
						continue
					}
					for n, sha := range prs {
						from[stack.PreviewName(n)] = sha
						previews = append(previews, stack.PreviewName(n))
					}
				}
			}
			// Other repos its images name: each at the environment's branch
			// there, else at main.
			others := map[string]map[string]string{}
			for _, repo := range s.CommitRepos() {
				heads, err := c.heads(ctx, ns, repo)
				if err != nil {
					break
				}
				others[repo] = heads
			}
			if len(others) < len(s.CommitRepos()) {
				fail(ns, "", cfgCommit, "%s/%s: the repos its images name (%s): not all readable", ns, name, strings.Join(s.CommitRepos(), ", "))
				keepApp(ns, name)
				continue
			}
			s.WithPreviews(previews)
			if err := reg.Claim(s); err != nil {
				fail(ns, "", cfgCommit, "%s/%s: not deployed: %v", ns, name, err)
				keepApp(ns, name)
				continue
			}
			for _, env := range s.EnvironmentNames() {
				key := appKey(ns, name, env)
				commit, ok := from[env]
				if !ok {
					continue // no branch, no environment
				}
				spec := fileSpec
				if env == stack.MainEnvironment {
					spec = withSecrets
					// A domain of the unit's own that leads here, or no longer
					// does, redeploys the apps it is for.
					if at := ownHosts(own, s); at != "" {
						sum := sha256.Sum256([]byte(spec + "\x00domains:" + at))
						spec = hex.EncodeToString(sum[:8])
					}
				}
				commits := otherCommits(others, env)
				if len(commits) > 0 {
					// Another repo's new commit redeploys, as a new stack file does.
					spec = commitsSpec(spec, commits)
				}
				app := App{Unit: ns, Repo: name, Environment: env, Stack: render.StackName(s, env), Commit: commit, Commits: commits, Source: s.Source, Spec: spec,
					Private: s.Environments[env].Private != stack.ForNobody, UnitOnly: s.Environments[env].Private == stack.ForUnit}
				for _, svc := range s.ServiceNames() {
					app.Hosts = append(app.Hosts, s.ServiceHostnames(env, svc)...)
				}
				if old, ok := prev[key]; ok && old.Held != "" {
					next[key] = old // a restore request starts it (restores)
					continue
				}
				if held[key] {
					// A migration deploys it, after the steps before.
					heldApps[key] = app
					keep(key)
					continue
				}
				if c.jobFailed[key] == commit+":"+spec && !c.redo[key] {
					// Its job failed at this commit and stack: tried again
					// at the next of either, or when someone asks.
					keep(key)
					continue
				}
				if old, ok := prev[key]; ok && !c.redo[key] && old.Spec == spec && (s.Source == "" || old.Commit == commit) {
					// State written before these were kept gets them here.
					old.Private, old.UnitOnly, old.Hosts = app.Private, app.UnitOnly, app.Hosts
					next[key] = old
					continue
				}
				// An image the pipeline builds for this commit must exist
				// first; a failed pipeline leaves the app where it was.
				if missing := c.missingImages(ctx, s, commit, commits); len(missing) > 0 {
					if c.waiting[key] != commit {
						log.Printf("apps: %s at %.12s waits for %s", key, commit, strings.Join(missing, ", "))
						c.waiting[key] = commit
						c.record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusWaiting, Unit: ns, Repo: s.Source, Commit: commit,
							Title: fmt.Sprintf("%s at %.7s waits for its image from the pipeline", key, commit), Detail: strings.Join(missing, "\n"),
							Key: "deploy:" + key + "@" + commit + ":" + spec})
					}
					keep(key)
					continue
				}
				// What it deploys with, first: an environment that is not
				// deployed needs no snapshot.
				o, err := c.options(ctx, s, env, commit, commits, cfgDir)
				if errors.Is(err, errNoKeys) {
					log.Printf("apps: %s left to the deployer in Swarm: %v", key, err)
					delete(c.redo, key) // trying again changes nothing
					keep(key)
					continue
				}
				if err != nil {
					fail(ns, s.Source, commit, "deploy %s: %v", key, err)
					keep(key)
					continue
				}
				// A redeploy may migrate or break the data: the deployer
				// snapshots it first, and does not deploy if it cannot.
				// Once per deploy, not per try: a deploy that keeps failing
				// is tried at every sync, and a snapshot before each try
				// pruned every earlier deploy's away within minutes, the
				// one from before its first try too.
				if _, ok := prev[key]; ok && !stack.IsPreview(env) && c.snapped[key] != commit+":"+spec {
					snap := apply.DeploySnapshot + apply.SnapshotStamp(time.Now()) + "-" + commit[:min(7, len(commit))]
					took, err := apply.SnapshotEnv(ctx, c.Run, "", s, env, snap)
					if err != nil {
						fail(ns, s.Source, commit, "deploy %s: no snapshot before it, so not deployed: %v", key, err)
						keep(key)
						continue
					}
					c.snapsChanged = c.snapsChanged || took
					if c.snapped == nil {
						c.snapped = map[string]string{}
					}
					c.snapped[key] = commit + ":" + spec
				}
				_, deployedBefore := prev[key]
				report := func(r apply.JobRun) { c.recordJob(ctx, ns, s.Source, commit, app.Stack, r) }
				var after *apply.AfterError
				var jobErr *apply.JobError
				err = apply.Deploy(ctx, c.Run, s, o, apply.Jobs{First: !deployedBefore, Report: report})
				if err != nil && !errors.As(err, &after) {
					if errors.As(err, &jobErr) {
						if c.jobFailed == nil {
							c.jobFailed = map[string]string{}
						}
						c.jobFailed[key] = commit + ":" + spec
						delete(c.redo, key)
					}
					fail(ns, s.Source, commit, "deploy %s: %v", key, err)
					keep(key)
					continue
				}
				if after != nil {
					// The new version runs; what failed came after it.
					fail(ns, s.Source, commit, "deploy %s: %v", key, after)
				}
				delete(c.jobFailed, key)
				delete(c.redo, key)
				delete(c.snapped, key)
				log.Printf("apps: deployed %s at %.12s as %s", key, commit, app.Stack)
				how := "deployed"
				if old, ok := prev[key]; ok {
					how = "redeployed"
					if old.Spec != spec {
						how += " with a changed stack file or secret"
					}
				}
				// The feed hears of it once it runs, or does not (lookApps).
				app.Starting = &Starting{Since: time.Now().UTC(), How: how}
				next[key] = app
			}
			parsed[name] = s
		}
		for _, err := range c.migrate(ctx, ns, cfgDir, pending, parsed, next, heldApps) {
			fail(ns, "", cfgCommit, "%v", err)
		}
		for _, err := range c.moves(ctx, ns, cfgDir, parsed, next) {
			fail(ns, "", cfgCommit, "%v", err)
		}
		for _, err := range c.restores(ctx, ns, cfgDir, parsed, next) {
			fail(ns, "", cfgCommit, "%v", err)
		}
	}

	// Environments no longer wanted are taken down; an app with none left
	// gives up its hostnames.
	for key, a := range prev {
		if _, ok := next[key]; ok {
			continue
		}
		if err := apply.Remove(ctx, c.Run, a.Stack); err != nil {
			fail(a.Unit, a.Source, "", "remove %s: %v", key, err)
			next[key] = a
			continue
		}
		log.Printf("apps: removed %s (%s)", key, a.Stack)
		c.record(ctx, events.Event{Kind: events.KindUndeploy, Status: events.StatusOK, Unit: a.Unit, Repo: a.Source,
			Title: fmt.Sprintf("took %s down (%s): its branch, environment or stack is gone", key, a.Stack)})
	}
	for _, a := range prev {
		still := false
		for _, n := range next {
			still = still || (n.Unit == a.Unit && n.Repo == a.Repo)
		}
		if !still && !declared[a.Unit+"/"+a.Repo] {
			reg.Release(a.Unit, a.Repo)
		}
	}
	if err := reg.Save(c.claimsFile()); err != nil {
		errs = append(errs, err)
	}
	c.lookApps(ctx, next, time.Now())
	return next, errs
}

// AppsOf lists the deployed apps of a unit, for the gateway.
func (s State) AppsOf(unit string) []App {
	var out []App
	for _, a := range s.Apps {
		if a.Unit == unit {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b App) int { return strings.Compare(a.Stack, b.Stack) })
	return out
}

// missingImages lists the images of a stack, from the installation's
// registry, that do not exist there yet.
func (c *Config) missingImages(ctx context.Context, s *stack.Stack, commit string, commits map[string]string) []string {
	prefix := render.Registry(c.Domain) + "/"
	r := &registry{c: c}
	var missing []string
	for _, name := range s.ServiceNames() {
		image := render.ImageWith(s.Services[name].Image, c.Domain, commit, commits)
		if strings.Contains(image, "{{") {
			missing = append(missing, image+" (the repo it names has no main)")
			continue
		}
		ref, ok := strings.CutPrefix(image, prefix)
		if !ok {
			continue
		}
		path, tag, ok := strings.Cut(ref, ":")
		owner, pkg, ok2 := strings.Cut(path, "/")
		if !ok || !ok2 {
			missing = append(missing, image+" (needs <registry>/<unit>/<name>:<tag>)")
			continue
		}
		if !r.has(ctx, owner+"/"+pkg, tag) {
			missing = append(missing, image)
		}
	}
	return missing
}

// recordJob puts a job's run in the feed: which, of which environment,
// before or after its rollout, how long, and the end of its log.
func (c *Config) recordJob(ctx context.Context, ns, repo, commit, env string, r apply.JobRun) {
	when := r.When
	if when == stack.JobBefore || when == stack.JobAfter {
		when += " the rollout"
	}
	ev := events.Event{Kind: events.KindJob, Status: events.StatusOK, Unit: ns, Repo: repo, Commit: commit,
		Title:  fmt.Sprintf("job %s of %s ran %s at %.7s, in %s", r.Name, env, when, commit, r.Took.Round(time.Second)),
		Detail: r.Log, Key: fmt.Sprintf("job:%s/%s@%s:%s:%d", env, r.Name, commit, r.When, time.Now().UnixNano())}
	if r.Err != nil {
		ev.Status = events.StatusFailed
		ev.Title = fmt.Sprintf("job %s of %s failed %s at %.7s: %v", r.Name, env, when, commit, r.Err)
		if r.When == stack.JobBefore {
			ev.Title += "; the version before keeps running"
		}
	}
	c.record(ctx, ev)
}

// otherCommits are the commits of other repos for the environment env, by
// repo, from their branches' heads: the branch env where the repo has it,
// else main; a preview takes main. A repo with neither is left out, and its
// image waits (missingImages).
func otherCommits(heads map[string]map[string]string, env string) map[string]string {
	if len(heads) == 0 {
		return nil
	}
	out := map[string]string{}
	for repo, h := range heads {
		if sha, ok := h[env]; ok {
			out[repo] = sha
		} else if sha, ok := h[stack.MainEnvironment]; ok {
			out[repo] = sha
		}
	}
	return out
}

// commitsSpec is spec with the other repos' commits in it.
func commitsSpec(spec string, commits map[string]string) string {
	h := sha256.New()
	h.Write([]byte(spec))
	for _, repo := range slices.Sorted(maps.Keys(commits)) {
		fmt.Fprintf(h, "\x00%s=%s", repo, commits[repo])
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// poolKinds is the kind of disk of each pool, "<machine>/<pool>": nvme,
// ssd, hdd or file, as the zfs pods report them to Prometheus; read at
// most once a minute, nil while not known (apply places new volumes on the
// installer's pool then, and refuses a class).
func (c *Config) poolKinds(ctx context.Context) (kinds, trouble map[string]string) {
	if c.Prometheus == "" {
		return nil, nil
	}
	if c.kinds != nil && time.Since(c.kindsAt) < time.Minute {
		return c.kinds, c.trouble
	}
	r, err := storage.Read(ctx, nil, c.Prometheus)
	if err != nil {
		log.Printf("pool kinds: %v", err)
		return c.kinds, c.trouble
	}
	c.tellSpares(ctx, r.Spares)
	kinds, trouble = map[string]string{}, map[string]string{}
	for _, p := range r.Pools {
		if p.Class != "" {
			kinds[p.Machine+"/"+p.Name] = p.Class
		}
		if t := p.Trouble(); len(t) > 0 {
			trouble[p.Machine+"/"+p.Name] = strings.Join(t, "; ")
		}
	}
	c.kinds, c.trouble, c.kindsAt = kinds, trouble, time.Now()
	return kinds, trouble
}
