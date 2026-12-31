// Package gitops keeps the cluster in line with a unit in the Git server:
// every repo in it that holds a kubernetes.yaml on its default branch is one stack, named after the repo.
package gitops

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/hooks"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/system"
)

// LastStack is deployed after every other stack, because deploying it
// replaces the deployer doing the deploying.
const LastStack = "control-plane"

// A repo name that can be a Swarm stack name.
var stackName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

type Config struct {
	Domain       string          // installation domain; the Git server is git.garrison.<domain>
	GitURL       string          // where to reach the Git server; https://git.garrison.<domain> if empty
	RegistryURL  string          // where to reach the registry; https://git.garrison.<domain> if empty
	User         string          // the platform's account, which the deployer acts as
	PasswordFile string          // the admin password, which the service key is made of
	CAFile       string          // certificate the installation's TLS is verified with
	Wake         <-chan struct{} // when set, Serve syncs before the interval is over
	Org          string          // unit to deploy, e.g. garrison
	WorkDir      string          // the deployer's own directory: checkouts and state
	Env          []string        // KEY=VALUE passed to every deploy
	Run          apply.Runner
	HTTP         *http.Client      // for the Git server and the registry; built from the fields above if nil
	Git          *gitserver.Client // the Git server's API; built from the fields above if nil
	Dashboards   Dashboards        // optional: keeps Grafana's dashboards as they are in Git
	Apps         bool              // also deploy apps: stack.yaml repos of every other unit
	ClaimsFile   string            // hostname claims; WorkDir/claims.json if empty
	Events       events.Recorder   // optional: the feed, which gets each deploy, removal and failure
	Keys         *secrets.Keys     // the units' keys, which decrypt stored secrets; nil: apps with them are left alone
	LLMKeysDir   string            // where the agent service reads the LLM providers' keys, which garrison's config keeps; empty: not written
	LoginsDir    string            // where the gateway's browser reads the units' site logins (secrets login-*); empty: not written
	APIKeysDir   string            // where the agent service reads the units' API keys (secrets apikey-*); empty: not written
	CADir        string            // the installation's CA (ca.crt, ca.key), which signs each unit's certificate; empty: none
	CertResolver string            // Traefik's ACME resolver, which gets each unit's certificate in place of CADir (TLS_MODE letsencrypt); empty: none
	DNS          Resolver          // looks the units' own domains up; nil: none is used
	Pipe         apply.Pipe        // streams data between machines for moves; apply.NodePipe(Run) if nil
	Source       apply.Source      // streams a machine's data out, for off-site backups; apply.NodeSource(Run) if nil
	Restic       Restic            // runs restic; the restic binary if nil
	Outside      *http.Client      // fetches releases from outside (releases.go); a client of its own if nil
	Prometheus   string            // where the pools' kinds of disk are known (storage), for placing new volumes; empty: not known

	// Scanner is the image that scans what runs for known vulnerabilities
	// (scan.go); empty: nothing is scanned. ScanOff: only when asked.
	Scanner string
	ScanOff bool
	scan    scanState

	// machine is how far an update of the machine's Talos is (machine.go).
	machine machineState

	password string
	home     string            // HOME for git, holding the .netrc
	waiting  map[string]string // app environment -> commit whose image is awaited, to log it once
	// redo is what is deployed again whatever the state says, by system
	// stack or app environment: everything recorded, from a forced sync on,
	// each until it deployed. So the sync after a start deploys everything
	// once, and later ones only what that one could not.
	redo map[string]bool
	// snapped is the deploy (commit:spec) an app environment's data was
	// snapshotted for, while that deploy has not succeeded: its next tries
	// take no further snapshot.
	snapped map[string]string

	snapsChanged  bool              // the deployer took or restored a snapshot since snapshots.json was written
	snapsListed   time.Time         // when snapshots.json was last written
	restoreTried  map[string]bool   // stack@commit of restore requests carried out or failed
	moveTried     map[string]bool   // stack@commit of move requests tried
	renamed       map[string]bool   // rename requests done, by file@commit (renames.go)
	renameErr     map[string]string // a rename's last error put in the feed
	transferTried map[string]bool   // <unit>/<request>@commit of transfer requests tried
	migrated      map[string]bool   // <unit>/<migration>@commit of migrations run
	jobFailed     map[string]string // unit/repo@env -> commit:spec whose job before the rollout failed
	copies        copyState         // the copies between machines, when each last ran
	pools         map[string]string // machine/pool -> the spec last made or refused (pools.go)
	offsite       offsite           // the off-site backups, when each last ran
	domains       domainStates      // the units' own domains (domains.go)
	certs         unitCerts         // the units' certificates
	mirrored      map[string]bool   // unit/repo with push mirrors the deployer made
	mirrorErr     map[string]string // a mirror's last error put in the feed
	upkeep        upkeepState       // the heartbeat of upkeep.yaml (upkeep.go)
	releases      releaseState      // the last look for a release (releases.go)
	joinErr       map[string]string // why a machine that joined has no pool, by its name (joinMachines)
	homeNet       *stack.Home       // the last network/home.yaml that could be read (homeDevices)
	homeErr       string            // what is wrong with the one there now, logged once
	outgoingSet   string            // what the rules on outgoing traffic were last made from (outgoing)
	kinds         map[string]string // the pools' kinds of disk, "<machine>/<pool>" (poolKinds)
	trouble       map[string]string // what is wrong with each pool, "<machine>/<pool>" (poolKinds)
	kindsAt       time.Time         // when they were read
}

// record adds e, from the deployer, to the feed, if there is one.
func (c *Config) record(ctx context.Context, e events.Event) {
	if c.Events != nil {
		e.Source = events.SourceDeployer
		c.Events.Record(ctx, e)
	}
}

// Dashboards syncs the dashboards/*.json of a unit's repos, given as
// repo name to checkout, to Grafana.
type Dashboards interface {
	Sync(ctx context.Context, unit string, repos map[string]string) error
}

// State is what the deployer last applied, kept in WorkDir/applied.json:
// the commit of each stack's repo.
type State struct {
	Stacks  map[string]string `json:"stacks"`
	Apps    map[string]App    `json:"apps,omitempty"` // unit/repo@environment -> deployed app
	Applied time.Time         `json:"applied"`
	// Watch are the stacks whose new commit is not known to run yet, Held
	// those that went back from one (rollback.go).
	Watch map[string]Watch `json:"watch,omitempty"`
	Held  map[string]Held  `json:"held,omitempty"`
}

// Names lists the applied stacks in name order.
func (s State) Names() []string {
	names := make([]string, 0, len(s.Stacks))
	for n := range s.Stacks {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func ReadState(workDir string) (State, error) {
	s := State{Stacks: map[string]string{}, Apps: map[string]App{}}
	data, err := os.ReadFile(filepath.Join(workDir, "applied.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if s.Stacks == nil {
		s.Stacks = map[string]string{}
	}
	if s.Apps == nil {
		s.Apps = map[string]App{}
	}
	return s, nil
}

func (c *Config) writeState(s State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(c.WorkDir, "applied.json")
	return durable.Write(file, append(data, '\n'), 0o644)
}

func (c *Config) gitURL() string {
	if c.GitURL != "" {
		return strings.TrimSuffix(c.GitURL, "/")
	}
	return "https://git.garrison." + c.Domain
}

func (c *Config) registryURL() string {
	if c.RegistryURL != "" {
		return strings.TrimSuffix(c.RegistryURL, "/")
	}
	return "https://git.garrison." + c.Domain
}

// public is true when the Git server is reached at its public name through
// Traefik on this machine, as the CLI on the host does.
func (c *Config) public() bool { return c.gitURL() == "https://git.garrison."+c.Domain }

// lock keeps two deployers, say the CLI on the host and the service, from
// applying at the same time. The kernel drops it when the process dies.
func (c *Config) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(c.WorkDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// prepare reads the password, makes the service key of it, writes the
// netrc git reads that from (so it never appears on a command line) and
// sets up the API client.
func (c *Config) prepare() error {
	if err := os.MkdirAll(filepath.Join(c.WorkDir, "repos"), 0o700); err != nil {
		return err
	}
	pw, err := os.ReadFile(c.PasswordFile)
	if err != nil {
		return err
	}
	c.password = gitserver.KeyFrom(strings.TrimSpace(string(pw)))
	u, err := url.Parse(c.gitURL())
	if err != nil {
		return err
	}
	// One home per address of the Git server: the CLI on the host and the
	// service in the cluster share WorkDir but reach it under different
	// names.
	c.home = filepath.Join(c.WorkDir, "home", u.Hostname())
	if err := os.MkdirAll(c.home, 0o700); err != nil {
		return err
	}
	netrc := fmt.Sprintf("machine %s login %s password %s\n", u.Hostname(), c.User, c.password)
	if err := os.WriteFile(filepath.Join(c.home, ".netrc"), []byte(netrc), 0o600); err != nil {
		return err
	}
	c.waiting = map[string]string{}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
		if c.public() {
			tr, err := c.publicTransport()
			if err != nil {
				return err
			}
			c.HTTP.Transport = tr
		}
	}
	if c.Git == nil {
		c.Git = &gitserver.Client{URL: c.gitURL(), ServiceKey: c.password, HTTP: c.HTTP}
	}
	return nil
}

// GitClient is the Git server's API as the deployer uses it, set up on
// the first call.
func (c *Config) GitClient() (*gitserver.Client, error) {
	if c.Git == nil {
		if err := c.prepare(); err != nil {
			return nil, err
		}
	}
	return c.Git, nil
}

// publicTransport verifies the installation's certificate and sends
// git.garrison.<domain> to Traefik on this machine.
func (c *Config) publicTransport() (*http.Transport, error) {
	pem, err := os.ReadFile(c.CAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: no certificate", c.CAFile)
	}
	var d net.Dialer
	return &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return d.DialContext(ctx, network, "127.0.0.1:443")
		},
	}, nil
}

type repo struct {
	Name          string
	DefaultBranch string
}

// repos lists the garrison unit's repos that can hold a stack, with the
// deployer last.
func (c *Config) repos(ctx context.Context) ([]repo, error) {
	out, err := c.reposOf(ctx, c.Org)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b repo) int {
		switch {
		case a.Name == LastStack:
			return 1
		case b.Name == LastStack:
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// reposOf lists a unit's repos that can hold a stack, by name.
func (c *Config) reposOf(ctx context.Context, org string) ([]repo, error) {
	rs, err := c.Git.Repos(ctx, org)
	if err != nil {
		return nil, fmt.Errorf("list repos of %s: %w", org, err)
	}
	var out []repo
	for _, r := range rs {
		if !r.Empty && !r.Archived && stackName.MatchString(r.Name) {
			out = append(out, repo{Name: r.Name, DefaultBranch: "main"})
		}
	}
	slices.SortFunc(out, func(a, b repo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (c *Config) git(ctx context.Context, args ...string) (string, error) {
	env := []string{
		"HOME=" + c.home, // git finds .netrc here
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	}
	// No auto maintenance: it forks a detached child per fetch, and the
	// checkouts are small and thrown away when they go wrong.
	base := []string{"-c", "maintenance.auto=false", "-c", "gc.auto=0"}
	if c.public() {
		base = append(base,
			"-c", "http.sslCAInfo="+c.CAFile,
			"-c", fmt.Sprintf("http.curloptResolve=git.%s:443:127.0.0.1", c.Domain))
	}
	out, err := c.Run(ctx, env, nil, "git", append(base, args...)...)
	return strings.TrimSpace(string(out)), err
}

// fetch brings a repo's checkout to the tip of its default branch and
// returns the commit.
func (c *Config) fetch(ctx context.Context, r repo) (string, error) {
	return c.checkout(ctx, c.Org, r.Name, r.DefaultBranch, filepath.Join(c.WorkDir, "repos", r.Name))
}

// Sync deploys every stack whose repo moved since it was last applied, or
// every stack if force is set, and takes down stacks whose repo is gone or no
// longer holds a kubernetes.yaml. What succeeded is recorded; what failed is
// retried on the next sync, also what a forced sync could not deploy again
// at the commit it is recorded at.
func (c *Config) Sync(ctx context.Context, force bool) (State, error) {
	s, _, err := c.sync(ctx, force)
	return s, err
}

// again marks a system stack or app environment to be deployed whatever
// the state says, until it deployed (Config.redo).
func (c *Config) again(name string) {
	if c.redo == nil {
		c.redo = map[string]bool{}
	}
	c.redo[name] = true
}

// sync is Sync. tried is false when it ended before it could deploy
// anything (the lock, the state, the Kubernetes API, the list of repos):
// then a forced sync has marked nothing, and is to be forced again.
func (c *Config) sync(ctx context.Context, force bool) (_ State, tried bool, _ error) {
	unlock, err := c.lock()
	if err != nil {
		return State{}, false, err
	}
	defer unlock()
	prev, err := ReadState(c.WorkDir)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		// A power loss broke it (internal/durable). It only says what is
		// deployed already: without it everything is deployed once more.
		log.Printf("the state in %s cannot be read, so everything is deployed again: %v", c.WorkDir, err)
		c.record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusOK, Unit: c.Org,
			Title: "the deployer lost its state, as after a power loss: everything is deployed again", Detail: err.Error(), Key: "state-lost:" + time.Now().UTC().Format(time.RFC3339)})
		prev, err = State{Stacks: map[string]string{}, Apps: map[string]App{}}, nil
	}
	if err != nil {
		return prev, false, err
	}
	// Right after a restart the Kubernetes API answers a while later than
	// the deployer: everything would fail, and the feed fill with failed
	// deploys and restores that were never tried. It waits for the next
	// sync instead, with nothing recorded.
	if err := c.apiReady(ctx); err != nil {
		return prev, false, fmt.Errorf("the Kubernetes API is not ready yet, so nothing is applied: %w", err)
	}
	repos, err := c.repos(ctx)
	if err != nil {
		return prev, false, err
	}
	// Forced: every stack recorded is deployed again, in this sync or, if
	// it cannot be now (its repo is not fetched, its deploy fails), in a
	// later one. The apps are marked by syncApps.
	if force {
		for name := range prev.Stacks {
			c.again(name)
		}
	}

	next := State{Stacks: map[string]string{}, Apps: prev.Apps, Watch: map[string]Watch{}, Held: map[string]Held{}}
	var errs []error
	present := map[string]bool{}
	checkouts := map[string]string{} // every fetched repo, stack or not, for dashboards
	appsDone := false
	for _, r := range repos {
		commit, err := c.fetch(ctx, r)
		if err == nil {
			checkouts[r.Name] = filepath.Join(c.WorkDir, "repos", r.Name)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("fetch %s/%s: %w", c.Org, r.Name, err))
			if old, ok := prev.Stacks[r.Name]; ok {
				next.Stacks[r.Name] = old
				present[r.Name] = true
				if w, ok := prev.Watch[r.Name]; ok {
					next.Watch[r.Name] = w
				}
				if h, ok := prev.Held[r.Name]; ok {
					next.Held[r.Name] = h
				}
			}
			continue
		}
		dir := filepath.Join(c.WorkDir, "repos", r.Name)
		if _, err := os.Stat(filepath.Join(dir, system.Manifest)); err != nil {
			continue // not a stack
		}
		present[r.Name] = true
		// It went back from this commit: the one before stays, also when
		// everything is deployed again.
		if h, ok := prev.Held[r.Name]; ok && h.Bad == commit {
			next.Stacks[r.Name], next.Held[r.Name] = h.Good, h
			if c.redo[r.Name] {
				if err := c.deployAt(ctx, r.Name, dir, h.Good); err != nil {
					errs = append(errs, fmt.Errorf("deploy %s: %w", r.Name, err))
					continue
				}
				delete(c.redo, r.Name)
			}
			continue
		}
		if !c.redo[r.Name] && prev.Stacks[r.Name] == commit {
			next.Stacks[r.Name] = commit
			if w, ok := prev.Watch[r.Name]; ok && w.Commit == commit {
				on, held, err := c.look(ctx, r.Name, dir, w, time.Now())
				if err != nil {
					errs = append(errs, err)
				}
				if on != nil {
					next.Watch[r.Name] = *on
				}
				if held != nil {
					next.Stacks[r.Name], next.Held[r.Name] = held.Good, *held
				}
			}
			continue
		}
		systemFailed := len(errs) > 0
		if r.Name == LastStack && c.Apps {
			// Apps first: deploying the deployer may end this process. A
			// broken app is reported but does not hold back the deployer.
			apps, appErrs := c.syncApps(ctx, force, prev.Apps)
			next.Apps = apps
			errs = append(errs, appErrs...)
			appsDone = true
		}
		if r.Name == LastStack && systemFailed {
			// Replacing the deployer now would restart it with work undone.
			next.Stacks[r.Name] = prev.Stacks[r.Name]
			continue
		}
		// Recorded before deploying the deployer, which may end this process.
		if r.Name == LastStack {
			pending := State{Stacks: map[string]string{}, Apps: next.Apps, Applied: time.Now().UTC(), Watch: next.Watch, Held: next.Held}
			for k, v := range next.Stacks {
				pending.Stacks[k] = v
			}
			pending.Stacks[r.Name] = commit
			if err := c.writeState(pending); err != nil {
				return prev, true, err
			}
		}
		if err := system.Deploy(ctx, c.Run, system.Stack{Name: r.Name, Dir: dir}, c.Env); err != nil {
			errs = append(errs, fmt.Errorf("deploy %s: %w", r.Name, err))
			c.record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Repo: r.Name, Commit: commit,
				Title: fmt.Sprintf("the system stack %s did not deploy", r.Name), Detail: err.Error(),
				Key: "deploy-failed:" + c.Org + "/" + r.Name + "@" + commit})
			if old, ok := prev.Stacks[r.Name]; ok {
				next.Stacks[r.Name] = old // still running, at the old commit
			}
			if w, ok := prev.Watch[r.Name]; ok {
				next.Watch[r.Name] = w
			}
			// Tried again even if that is this commit, as when a forced
			// deploy of an unchanged stack fails.
			c.again(r.Name)
			continue
		}
		delete(c.redo, r.Name)
		next.Stacks[r.Name] = commit
		if w, ok := watchFor(prev, r.Name, commit, time.Now()); ok {
			next.Watch[r.Name] = w
		}
		log.Printf("deployed %s at %.12s", r.Name, commit)
		c.record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusOK, Repo: r.Name, Commit: commit,
			Title: fmt.Sprintf("deployed the system stack %s", r.Name)})
	}
	for _, name := range prev.Names() {
		if present[name] {
			continue
		}
		if err := system.Remove(ctx, c.Run, name); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
			next.Stacks[name] = prev.Stacks[name]
			continue
		}
		log.Printf("removed %s: its repo is gone or holds no kubernetes.yaml", name)
		c.record(ctx, events.Event{Kind: events.KindUndeploy, Status: events.StatusOK,
			Title: fmt.Sprintf("removed the system stack %s: its repo is gone or holds no kubernetes.yaml", name)})
	}
	if c.Apps && !appsDone {
		apps, appErrs := c.syncApps(ctx, force, prev.Apps)
		next.Apps = apps
		errs = append(errs, appErrs...)
	}
	// What is gone needs no deploy any more.
	for name := range c.redo {
		_, stack := next.Stacks[name]
		_, app := next.Apps[name]
		if !stack && !app {
			delete(c.redo, name)
		}
	}
	next.Applied = time.Now().UTC()
	if err := c.writeState(next); err != nil {
		errs = append(errs, err)
	}
	if c.Apps {
		if err := c.listSnapshots(ctx); err != nil {
			log.Printf("snapshots: %v", err)
		}
	}
	// The providers' keys follow every sync, from garrison's config.
	if c.LLMKeysDir != "" && c.Keys != nil && checkouts["config"] != "" {
		if err := syncLLMKeys(ctx, c.Keys, checkouts["config"], c.LLMKeysDir, filepath.Join(c.WorkDir, llmKeysState),
			func(e events.Event) { c.record(ctx, e) }); err != nil {
			log.Printf("llm keys: %v", err)
		}
	}
	// Copies of each machine's data on another, as garrison's config says.
	if c.Apps && checkouts["config"] != "" {
		c.outgoing(ctx, next.Apps)
		c.joinMachines(ctx)
		c.renameMachines(ctx, checkouts["config"])
		c.makePools(ctx, checkouts["config"])
		c.updateMachine(ctx, checkouts["config"], time.Now())
		c.copyMachines(ctx, checkouts["config"])
		c.backUpOffsite(ctx, checkouts["config"])
	}
	// The units' site logins follow every sync too, for the gateway's browser.
	if c.LoginsDir != "" && c.Keys != nil && c.Apps {
		cfgDirs := map[string]string{}
		dirs, _ := filepath.Glob(filepath.Join(c.WorkDir, "apps", "*", "config", "@main"))
		for _, d := range dirs {
			cfgDirs[filepath.Base(filepath.Dir(filepath.Dir(d)))] = d
		}
		if checkouts["config"] != "" { // garrison's own, for its channel
			cfgDirs[c.Org] = checkouts["config"]
		}
		if err := syncLogins(ctx, c.Keys, cfgDirs, c.LoginsDir); err != nil {
			log.Printf("logins: %v", err)
		}
		if err := c.syncMirrors(ctx, c.Keys, cfgDirs); err != nil {
			log.Printf("mirrors: %v", err)
		}
		if c.APIKeysDir != "" {
			if err := syncAPIKeys(ctx, c.Keys, cfgDirs, c.APIKeysDir); err != nil {
				log.Printf("api keys: %v", err)
			}
		}
	}
	// Dashboards follow every sync; Grafana may still be starting, so a
	// failure is logged and retried on the next one without holding up deploys.
	if c.Dashboards != nil {
		if err := c.Dashboards.Sync(ctx, c.Org, checkouts); err != nil {
			log.Printf("dashboards: %v", err)
		}
	}
	return next, true, errors.Join(errs...)
}

// Serve applies the unit now and then follows it, checking every interval.
func (c *Config) Serve(ctx context.Context, interval time.Duration) error {
	if err := c.prepare(); err != nil {
		return err
	}
	// Everything is deployed once on start, whatever the state says. Once,
	// also when something fails: a sync that failed used to be forced
	// again, so one app that stayed broken had every other app redeployed
	// at every sync, each with a snapshot before it, until the snapshots
	// of real deploys were pruned away. What the forced sync could not
	// deploy stays marked (Config.redo) and is tried again alone.
	force := true
	for {
		_, tried, err := c.sync(ctx, force)
		if err != nil {
			log.Printf("sync: %v", err)
		}
		if tried {
			force = false
		}
		c.upkeepDue(ctx, time.Now())
		c.releasesDue(ctx, time.Now())
		c.scanDue(ctx, time.Now())
		c.offersDue(ctx, time.Now())
		if !hooks.Sleep(ctx, interval, c.Wake) {
			return nil
		}
	}
}

// Once deploys the unit a single time and returns the result.
func (c *Config) Once(ctx context.Context) (State, error) {
	if err := c.prepare(); err != nil {
		return State{}, err
	}
	return c.Sync(ctx, true)
}

// apiReady tells whether the Kubernetes API answers and says it is ready.
func (c *Config) apiReady(ctx context.Context) error {
	if c.Run == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "--raw", "/readyz")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "ok" {
		return fmt.Errorf("/readyz: %.200s", out)
	}
	return nil
}
