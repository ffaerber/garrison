// Command garrison applies Git to the cluster. For now it offers the
// offline parts: validating stack files, checking hostname claims and
// rendering a stack for Swarm.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	_ "time/tzdata" // schedules in Garrison's time zone, whatever the image holds

	"gopkg.in/yaml.v3"

	"github.com/coreos/go-oidc/v3/oidc"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/certs"
	"garrison/control-plane/internal/dashboards"
	"garrison/control-plane/internal/door"
	"garrison/control-plane/internal/evalcheck"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/filecheck"
	"garrison/control-plane/internal/gate"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitops"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/health"
	"garrison/control-plane/internal/home"
	"garrison/control-plane/internal/hooks"
	"garrison/control-plane/internal/hostnames"
	"garrison/control-plane/internal/kube"
	"garrison/control-plane/internal/machineos"
	"garrison/control-plane/internal/models"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/runner"
	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/storage"
	"garrison/control-plane/internal/system"
	"garrison/control-plane/internal/vms"
)

const usage = `usage:
  garrison validate STACK.yaml...
  garrison validate --in UNIT NAME.yaml...   (as config/stacks/NAME.yaml of UNIT)
  garrison validate [--repo UNIT/REPO] DIR   (a repo's files, as the Git server checks a push)
  garrison claims [-reserved FILE] STACK.yaml...
  garrison render -domain DOMAIN [-env ENV] [-data-root DIR] STACK.yaml
  garrison apply  -domain DOMAIN [-env ENV] [-data-root DIR] [-state FILE] [-reserved FILE] STACK.yaml
  garrison deploy [-once] [-interval DURATION] [-config FILE] [-work DIR]
                   [-git URL] [-registry URL] [-password-file FILE]
  garrison applied [-work DIR]
  garrison machine-update -file FILE -node NAME -address IP -image IMAGE   (the job that updates Talos, internal/machineos)
  garrison machine-rename -from NAME -to NAME -address IP -endpoint IP   (the pod that renames a machine of Talos; NODE_NAME says which it is on)
  garrison system [-render] [-wait DURATION] DIR...   (a system stack, kubernetes.yaml; ${VAR} from the environment)
  garrison build-rules   (sets what builds may reach, for the installer; later the deployer does)
  garrison gateway [-listen ADDR] [-git URL] [-prometheus URL] ...
  garrison agents [-listen ADDR] [-git URL] [-gateway URL] ...
  garrison home [-listen ADDR] [-git URL] [-events-db URL] ...
  garrison api [-listen ADDR] ...   (the dashboard's API at api.garrison.<domain>; home's flags)
  garrison git [-listen ADDR] [-data DIR] [-url URL] [-password-file FILE]   (the Git server, docs/git.md)
  garrison runner [-git URL] [-units platform|others] [-namespace NAME] ...   (the builds, .garrison/build.yaml)
  garrison registry-keys [-out DIR] [-password-file FILE]   (the registry's view of the Git server's token key)
  garrison git-key [-password-file FILE]                    (prints the Git server's service key, for the installer)
  garrison gate [-listen ADDR] [-upstream URL] [-user-header NAME]   (GARRISON_INGRESS_KEY, GARRISON_WRITERS)
  garrison door [-listen ADDR] [-sso URL] [-events-db URL] ...   (the sign-in check of the units' private apps, docs/sharing.md)
  garrison eval -llm URL -model MODEL [-agent NAME] [-case REGEXP] [-runs N]   (the agents' evals, on this machine's Docker)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "validate":
		err = validate(args)
	case "eval":
		err = evalCmd(args)
	case "claims":
		err = claims(args)
	case "render":
		err = renderCmd(args)
	case "apply":
		err = applyCmd(args)
	case "deploy":
		err = deployCmd(args)
	case "machine-update":
		err = machineUpdateCmd(args)
	case "machine-rename":
		err = machineRenameCmd(args)
	case "applied":
		err = appliedCmd(args)
	case "system":
		err = systemCmd(args)
	case "build-rules":
		err = apply.BuildRules(context.Background(), apply.Exec, "garrison-builds")
	case "gateway":
		err = gatewayCmd(args)
	case "agents":
		err = agentsCmd(args)
	case "gate":
		err = gateCmd(args)
	case "door":
		err = doorCmd(args)
	case "git":
		err = gitCmd(args)
	case "runner":
		err = runnerCmd(args)
	case "registry-keys":
		err = registryKeysCmd(args)
	case "git-key":
		err = gitKeyCmd(args)
	case "api":
		err = apiCmd(args)
	case "home":
		err = homeCmd(args)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func load(file string) (*stack.Stack, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	s, err := stack.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return s, nil
}

// validate checks stack files: standalone ones, or with --in UNIT
// ones as stacks/<name>.yaml of that unit's config repo. Given a folder,
// it checks the folder as the Git server checks a push (garrison/files):
// as the repo UNIT/REPO of --repo, an app's unless named.
func validate(files []string) error {
	repo := "unit/app"
	if len(files) >= 2 && files[0] == "--repo" {
		repo, files = files[1], files[2:]
	}
	if len(files) == 1 {
		if st, err := os.Stat(files[0]); err == nil && st.IsDir() {
			return validateDir(repo, files[0])
		}
	}
	ns := ""
	if len(files) >= 2 && files[0] == "--in" {
		ns, files = files[1], files[2:]
	}
	if len(files) == 0 {
		return fmt.Errorf("validate needs at least one stack file")
	}
	for _, f := range files {
		var err error
		if ns == "" {
			_, err = load(f)
		} else {
			var data []byte
			if data, err = os.ReadFile(f); err == nil {
				_, err = stack.ParseIn(data, ns, strings.TrimSuffix(filepath.Base(f), ".yaml"))
			}
			if err != nil {
				err = fmt.Errorf("%s: %w", f, err)
			}
		}
		if err != nil {
			return err
		}
		fmt.Println(f, "ok")
	}
	return nil
}

// validateDir checks every file of dir as the repo unitRepo (UNIT/REPO),
// leaving out git's own and installed packages.
func validateDir(unitRepo, dir string) error {
	unit, repo, ok := strings.Cut(unitRepo, "/")
	if !ok || unit == "" || repo == "" {
		return fmt.Errorf("--repo is UNIT/REPO, e.g. bakery/config or bakery/shop-api")
	}
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = data
		return err
	})
	if err != nil {
		return err
	}
	problems := filecheck.Check(unit, repo, files)
	for _, p := range problems {
		fmt.Println(p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s) in %s", len(problems), dir)
	}
	fmt.Println(dir, "ok")
	return nil
}

func claims(args []string) error {
	fs := flag.NewFlagSet("claims", flag.ExitOnError)
	reservedFile := fs.String("reserved", "", "YAML file with a `reserved` list of hostnames")
	fs.Parse(args)
	if fs.NArg() == 0 {
		return fmt.Errorf("claims needs at least one stack file")
	}

	reserved, err := loadReserved(*reservedFile)
	if err != nil {
		return err
	}
	reg := hostnames.NewRegistry(reserved)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "HOSTNAME\tUNIT\tSTACK\tENVIRONMENT\tSERVICE")
	for _, f := range fs.Args() {
		s, err := load(f)
		if err != nil {
			return err
		}
		if err := reg.Claim(s); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		for _, c := range hostnames.Of(s) {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Hostname, c.Unit, c.Stack, c.Environment, c.Service)
		}
	}
	return w.Flush()
}

func loadReserved(file string) ([]string, error) {
	if file == "" {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Reserved []string `yaml:"reserved"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return doc.Reserved, nil
}

// applyCmd claims the stack's hostnames, then deploys one environment to the
// local Swarm. The claims are saved only after a successful deploy.
func applyCmd(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ExitOnError)
	var o render.Options
	fs.StringVar(&o.Environment, "env", stack.MainEnvironment, "environment to deploy")
	fs.StringVar(&o.Domain, "domain", "", "installation domain, e.g. example.com")
	fs.StringVar(&o.DataRoot, "data-root", "", "dataset mount that holds all units (default "+render.DefaultDataRoot+")")
	state := fs.String("state", "/var/lib/garrison/control-plane/claims.json", "file that records held hostnames; shared with the deployer")
	reservedFile := fs.String("reserved", "", "YAML file with a `reserved` list of hostnames")
	caDir := fs.String("ca", etcDir+"/ca", "the installation's CA, which signs the unit's certificate for *.<unit>.<domain>; without one, Traefik's default certificate")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("apply needs exactly one stack file")
	}
	s, err := load(fs.Arg(0))
	if err != nil {
		return err
	}
	reserved, err := loadReserved(*reservedFile)
	if err != nil {
		return err
	}
	reg := hostnames.NewRegistry(reserved)
	if err := reg.Load(*state); err != nil {
		return err
	}
	if err := reg.Claim(s); err != nil {
		return err
	}
	// The unit's certificate, as the deployer signs it.
	if ca, err := certs.Load(*caDir); err == nil {
		chain, key, err := ca.Unit(s.Unit, o.Domain, time.Now())
		if err != nil {
			return err
		}
		o.TLS = &render.Cert{Chain: chain, Key: key}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := apply.Stack(context.Background(), apply.NodeExec(apply.Exec), s, o); err != nil {
		return err
	}
	if err := reg.Save(*state); err != nil {
		return err
	}
	fmt.Printf("deployed %s/%s (%s) as https://%s.%s\n", s.Unit, s.Name, o.Environment, s.Hostname(o.Environment), o.Domain)
	return nil
}

const (
	etcDir  = "/etc/garrison"
	workDir = "/var/lib/garrison/deployer"
)

// readEnvFile reads KEY=VALUE lines, as the installer writes install.env.
func readEnvFile(file string) ([]string, map[string]string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	var env []string
	vars := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, nil, fmt.Errorf("%s: not KEY=VALUE: %q", file, line)
		}
		env = append(env, line)
		vars[k] = v
	}
	return env, vars, nil
}

// deployCmd follows the `garrison` unit in the Git server and deploys every
// repo in it that holds a kubernetes.yaml, and every other unit's apps.
// With -once it deploys them all a single time.
func deployCmd(args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ExitOnError)
	once := fs.Bool("once", false, "deploy every stack once and exit")
	interval := fs.Duration("interval", 15*time.Second, "how often to check the repos")
	config := fs.String("config", etcDir+"/install.env", "installation settings")
	work := fs.String("work", workDir, "the deployer's checkout and state")
	gitURL := fs.String("git", "", "the Git server's URL (default https://git.garrison.<domain>, through Traefik on this machine)")
	registryURL := fs.String("registry", "", "the registry's URL, e.g. http://registry:5000 (default https://git.garrison.<domain>)")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service key derives")
	grafana := fs.String("grafana", "", "Grafana's URL; when set, dashboards/*.json in the repos are kept in Grafana")
	grafanaUser := fs.String("grafana-user", "installer", "Grafana's local admin, whose password is the admin password")
	apps := fs.Bool("apps", true, "also deploy the apps of every other unit (repos with a stack.yaml)")
	listen := fs.String("listen", "", "address to serve the deployer's API on (/metrics, /apps, snapshots, secrets); empty: none")
	keysDir := fs.String("keys", "", "the units' age keys, which decrypt their stored secrets (e.g. "+etcDir+"/sops); empty: apps with stored secrets are left alone")
	logins := fs.String("logins", "", "where to write the units' site logins (secrets login-<name>), for the gateway's browser (e.g. "+etcDir+"/logins); empty: not written")
	llmKeys := fs.String("llm-keys", "", "where to write the LLM providers' keys that garrison's config keeps, for the agent service (e.g. "+etcDir+"/llm-keys); empty: not written")
	caDir := fs.String("ca", "", "the installation's CA, ca.crt and ca.key (e.g. "+etcDir+"/ca), which signs each unit's certificate for *.<unit>.<domain>; empty: apps get Traefik's default certificate")
	promURL := fs.String("prometheus", "", "Prometheus's URL, which knows each pool's kind of disk, for placing new volumes by class (e.g. http://prometheus:9090); empty: they go on the installer's pool")
	apiKeys := fs.String("apikeys", "", "where to write the units' API keys (secrets apikey-<name>), for the agent service's proxy (e.g. "+etcDir+"/apikeys); empty: not written")
	scanner := fs.String("scanner", "", "the image (Grype) that looks through the running images for known vulnerabilities once a day, unless "+etcDir+"/install.env says SCAN_IMAGES=off; empty: never")
	feed := eventsFlags(fs)
	fs.Parse(args)

	env, vars, err := readEnvFile(*config)
	if err != nil {
		return err
	}
	if vars["DOMAIN"] == "" || vars["ADMIN_USER"] == "" {
		return fmt.Errorf("%s must set DOMAIN and ADMIN_USER", *config)
	}
	c := &gitops.Config{
		Domain:       vars["DOMAIN"],
		GitURL:       *gitURL,
		RegistryURL:  *registryURL,
		User:         vars["ADMIN_USER"],
		PasswordFile: *passwordFile,
		CAFile:       etcDir + "/trust.crt",
		Org:          agents.PlatformUnit,
		Apps:         *apps,
		Prometheus:   *promURL,
		WorkDir:      *work,
		Scanner:      *scanner,
		ScanOff:      vars["SCAN_IMAGES"] == "off",
		Env:          env,
		// ZFS, rsync and mount on the machine of the data, through its zfs pod.
		Run: apply.NodeExec(apply.Exec),
	}
	if vars["TLS_MODE"] == "letsencrypt" {
		c.CertResolver = render.ACMEResolver
	}
	// Who is asked where the units' own domains lead.
	servers := strings.FieldsFunc(vars["DOMAINS_DNS"], func(r rune) bool { return r == ',' || r == ' ' })
	if len(servers) == 0 {
		servers = []string{"1.1.1.1:53", "9.9.9.9:53"}
	}
	c.DNS = gitops.DNSAt(servers)
	var keys *secrets.Keys
	if *keysDir != "" {
		keys = &secrets.Keys{Dir: *keysDir, Run: secrets.Runner(apply.Exec)}
		c.Keys = keys
		c.LLMKeysDir = *llmKeys
		c.LoginsDir = *logins
		c.APIKeysDir = *apiKeys
		c.CADir = *caDir
	}
	store, err := feed.store()
	if err != nil {
		return err
	}
	var onEvent func(gitserver.Event)
	if store != nil {
		c.Events = store
		// The Git server's events go to the feed too. The platform's
		// account, this one, works for the agents: the feed names them
		// instead.
		onEvent = func(e gitserver.Event) {
			for _, fe := range events.FromGitFor(c.User, e) {
				store.Record(context.Background(), fe)
			}
		}
	}
	if *grafana != "" {
		pw, err := os.ReadFile(*passwordFile)
		if err != nil {
			return err
		}
		c.Dashboards = &dashboards.Grafana{URL: *grafana, User: *grafanaUser, Password: strings.TrimSpace(string(pw))}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *once {
		s, err := c.Once(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("applied %d stacks\n", len(s.Stacks))
		return nil
	}
	pw, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	git, err := c.GitClient()
	if err != nil {
		return err
	}
	// The Git server's events wake the syncs; the interval stays for while
	// they cannot be read.
	wake := &hooks.Wake{}
	c.Wake = wake.Subscribe()
	go hooks.Follow(ctx, git, wake, 2*time.Second, onEvent)
	if *listen != "" {
		cluster := &health.Kubernetes{Run: apply.Exec, More: func() string { return c.UpkeepMetrics() + c.CopyMetrics() }}
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", cluster.Handler())
		// The app's Apps page: every address and what runs behind it.
		mux.Handle("GET /apps", cluster.AppsHandler())
		// The units' own domains, and whether their records lead here.
		mux.Handle("GET /domains", c.DomainsHandler())
		// The gateway asks for a snapshot here, for a person of the unit.
		mux.Handle("POST /snapshots/{unit}/{stack}", c.SnapshotHandler(gateway.ServiceKey(strings.TrimSpace(string(pw))), gateway.ServiceHeader))
		// The machine's system, and the versions it may go to (Storage page).
		mux.Handle("GET /machine", c.MachineHandler())
		// A scan of the running images now, not at its time.
		mux.Handle("POST /scan", c.ScanHandler(ctx, gateway.ServiceKey(strings.TrimSpace(string(pw))), gateway.ServiceHeader))
		if keys != nil {
			// The app asks for a unit's public keys here, to encrypt the
			// secrets people set.
			mux.Handle("GET /secrets/{unit}/recipients", keys.Handler(c.KeepsSecrets))
		}
		if err := listenOn(ctx, *listen, mux); err != nil {
			return err
		}
	}
	log.Printf("following the %s unit every %s", c.Org, *interval)
	return c.Serve(ctx, *interval)
}

// appliedCmd prints each applied stack and the commit of its repo.
// systemCmd applies system stacks, each a directory with kubernetes.yaml
// named like its repo, as the deployer does, and waits for their rollout.
// The installer uses it for the stacks it deploys before the deployer runs.
func systemCmd(args []string) error {
	fs := flag.NewFlagSet("system", flag.ExitOnError)
	only := fs.Bool("render", false, "print the stacks as they would be applied, and apply nothing")
	wait := fs.Duration("wait", 10*time.Minute, "how long to wait for each stack's rollout; 0: not at all")
	fs.Parse(args)
	if fs.NArg() == 0 {
		return fmt.Errorf("system: name at least one stack directory")
	}
	ctx := context.Background()
	for _, dir := range fs.Args() {
		s := system.Stack{Name: filepath.Base(filepath.Clean(dir)), Dir: dir}
		if *only {
			out, err := system.Render(s, os.Environ())
			if err != nil {
				return err
			}
			os.Stdout.Write(out)
			continue
		}
		if err := system.Deploy(ctx, apply.Exec, s, os.Environ()); err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		if *wait > 0 {
			if err := system.Wait(ctx, apply.Exec, s.Name, wait.String()); err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
		}
	}
	return nil
}

// machineUpdateCmd carries out the update of the machine's system that the
// deployer wrote into -file, in a privileged pod on that machine.
func machineUpdateCmd(args []string) error {
	fs := flag.NewFlagSet("machine-update", flag.ExitOnError)
	file := fs.String("file", "", "the update, which it goes on with")
	node := fs.String("node", "", "the node's name")
	address := fs.String("address", "", "the node's address")
	image := fs.String("image", "", "an image gVisor starts, to see that it does")
	talosctl := fs.String("talosctl", "/talosctl/talosctl", "Talos's command")
	fs.Parse(args)
	if *file == "" || *node == "" || *address == "" || *image == "" {
		return fmt.Errorf("machine-update: -file, -node, -address and -image are needed")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	t := &machineos.Talos{Run: apply.Exec, Talosctl: *talosctl, Node: *node, Address: *address, Image: *image, Vars: "/run/efivars"}
	if err := t.Mount(); err != nil {
		return err
	}
	u := &machineos.Updater{File: *file, Machine: t, Settles: 3 * time.Minute, GivesUp: 20 * time.Minute, Loads: 2 * time.Minute, Every: 10 * time.Second}
	return u.Run(ctx)
}

// machineRenameCmd does its node's part of a machine's new name.
func machineRenameCmd(args []string) error {
	fs := flag.NewFlagSet("machine-rename", flag.ExitOnError)
	from := fs.String("from", "", "the machine's name")
	to := fs.String("to", "", "its new one")
	address := fs.String("address", "", "its address")
	endpoint := fs.String("endpoint", "", "the main machine's address, whose Talos passes on what is asked")
	talosctl := fs.String("talosctl", "/talosctl/talosctl", "Talos's command")
	fs.Parse(args)
	node := os.Getenv("NODE_NAME")
	if *from == "" || *to == "" || *address == "" || node == "" {
		return fmt.Errorf("machine-rename: -from, -to, -address and NODE_NAME are needed")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r := &machineos.Rename{From: *from, To: *to, Every: 5 * time.Second,
		Talos: &machineos.Talos{Run: apply.Exec, Talosctl: *talosctl, Node: node, Address: *address, Endpoint: *endpoint}}
	return r.Run(ctx)
}

func appliedCmd(args []string) error {
	fs := flag.NewFlagSet("applied", flag.ExitOnError)
	work := fs.String("work", workDir, "the deployer's checkouts and state")
	fs.Parse(args)
	s, err := gitops.ReadState(*work)
	if err != nil {
		return err
	}
	if len(s.Stacks) == 0 {
		return fmt.Errorf("nothing applied yet")
	}
	for _, name := range s.Names() {
		fmt.Println(name, s.Stacks[name])
	}
	keys := make([]string, 0, len(s.Apps))
	for k := range s.Apps {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		a := s.Apps[k]
		fmt.Printf("app %s %s %s\n", k, a.Stack, a.Commit)
	}
	return nil
}

// gatewayCmd serves the gateway: the MCP server the agents use, and the
// syncs of members, build accounts and approvals.
func gatewayCmd(args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "address to serve MCP on (/mcp, /mcp/<unit>/<agent>)")
	config := fs.String("config", etcDir+"/install.env", "installation settings")
	work := fs.String("work", workDir, "the deployer's state, read-only")
	gitURL := fs.String("git", "http://git:3000", "the Git server's URL")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service keys derive")
	caFile := fs.String("ca", "/run/secrets/tls.crt", "certificate the installation's TLS is verified with")
	prometheus := fs.String("prometheus", "http://prometheus:9090", "Prometheus's URL")
	browser := fs.String("browser", "http://browser:9222", "headless Chrome's DevTools, for screenshots; empty: none")
	loginsDir := fs.String("logins", "", "the units' site logins the deployer writes, <unit>/<name>.json, for browse; empty: none")
	webBrowser := fs.String("web-browser", "http://webbrowser:9222", "DevTools of the browser for the public web, which goes out through the agent service's internet proxy; empty: browse only the installation's pages")
	clients := fs.String("clients", "sso", "Keycloak clients whose access tokens are accepted, comma-separated: the sign-in's, which the API passes on for the app's chats")
	keycloakURL := fs.String("keycloak", "http://keycloak:8080", "Keycloak's URL, for the agents' accounts there; empty: agents get none, and runs without a person cannot browse")
	deployerURL := fs.String("deployer", "", "the deployer's URL, which takes snapshots on request (take_snapshot), e.g. http://deployer:8090; empty: none")
	feed := eventsFlags(fs)
	fs.Parse(args)

	_, vars, err := readEnvFile(*config)
	if err != nil {
		return err
	}
	store, err := feed.store()
	if err != nil {
		return err
	}
	domain := vars["DOMAIN"]
	if domain == "" || vars["ADMIN_USER"] == "" {
		return fmt.Errorf("%s must set DOMAIN and ADMIN_USER", *config)
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	pem, err := os.ReadFile(*caFile)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	verifier, err := keycloakVerifier(ctx, domain, pem, *caFile, strings.Split(*clients, ","))
	if err != nil {
		return err
	}

	adminPassword := strings.TrimSpace(string(password))
	g := gitClient(*gitURL, vars["ADMIN_USER"], adminPassword)
	catalog := &gateway.Catalog{Git: g}
	tools := &gateway.Tools{Git: g, Run: apply.Exec, WorkDir: *work, Prometheus: *prometheus}
	// The approval check asks where the deployer would put a changed stack.
	g.Place = func(ctx context.Context, s *stack.Stack, env, own string) error {
		_, err := apply.PlaceEnvAt(ctx, apply.Exec, s, env, own)
		return err
	}
	if vars["DOMAIN"] != "" {
		tools.Dashboard = "https://garrison." + vars["DOMAIN"]
	}
	if *keycloakURL != "" {
		tools.Keycloak = &gateway.Keycloak{URL: *keycloakURL, User: vars["ADMIN_USER"], Password: adminPassword}
	}
	serviceKey := gateway.ServiceKey(adminPassword)
	tools.Deployer, tools.ServiceKey = *deployerURL, serviceKey
	if store != nil {
		tools.Shots = store // screenshots shown in a chat
		tools.Feed = store  // read_feed
		tools.Runs = store  // chain_runs
	}
	tools.LoginsDir = *loginsDir
	if *browser != "" {
		tools.Browser = &gateway.Browser{URL: *browser, Domain: domain, Private: tools.PrivateHost, Unit: tools.UnitOnlyAt,
			Web: *webBrowser, ProxyKey: serviceKey, PlayerKey: door.KeyFrom(adminPassword)}
	}
	mcp := &gateway.MCP{
		Tools:      tools,
		Verifier:   verifier,
		Agents:     catalog,
		ServiceKey: serviceKey,
		NoteKey:    gateway.NoteKey(adminPassword),
	}
	if store != nil {
		mcp.Events = store
	}
	// The Git server's events wake the syncs; the intervals stay for while
	// they cannot be read.
	wake := &hooks.Wake{}
	go hooks.Follow(ctx, g.Git, wake, 2*time.Second, nil)
	go (&gateway.Members{Git: g, Wake: wake.Subscribe(), Events: recorder(store), Links: links(store), Keycloak: tools.Keycloak}).Run(ctx, 20*time.Second)
	catalog.Wake = wake.Subscribe()
	go catalog.Run(ctx, 20*time.Second)
	// A unit's page in the app, where its people talk to its agents.
	unitPage := func(ctx context.Context, ns string) (string, error) {
		return fmt.Sprintf("https://app.garrison.%s/u/%s", domain, ns), nil
	}
	// A unit made through an agent: every sync at once, and the agent
	// answers once its config repo is there.
	tools.Ready = func(ctx context.Context, ns string) (string, error) {
		wake.Poke()
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		for {
			if ok, err := g.Exists(ctx, ns, gateway.ConfigRepo); err == nil && ok {
				return unitPage(ctx, ns)
			}
			select {
			case <-ctx.Done():
				return "", fmt.Errorf("%s is made, but its config is not there yet; it follows shortly", ns)
			case <-time.After(time.Second):
			}
		}
	}
	tools.UnitChannel = unitPage

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp)
	mux.Handle("/mcp/", mcp)
	// unit.md, for the agent service's turns and the dashboard's unit pages.
	mux.Handle("GET /internal/units/{unit}/unit.md", gateway.UnitMDHandler(tools, serviceKey))
	mux.Handle("GET /internal/people/{person}/units.md", gateway.UnitMDHandler(tools, serviceKey))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Printf("gateway: MCP on %s/mcp", *listen)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// listenOn serves h on listen until ctx ends. It returns once listening.
func listenOn(ctx context.Context, listen string, h http.Handler) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go server.Serve(ln)
	go func() { <-ctx.Done(); server.Close() }()
	return nil
}

// gitClient is the platform's way to the Git server at url, as account
// (ADMIN_USER), with the service key made of the admin password.
func gitClient(url, account, adminPassword string) *gateway.Git {
	return &gateway.Git{Git: &gitserver.Client{URL: url, ServiceKey: gitserver.KeyFrom(adminPassword)}, User: account}
}

// gateCmd stands in front of an app that believes a header naming the
// person, e.g. the units' file browser (files/): it takes only what came through the sign-in
// (GARRISON_INGRESS_KEY), and lets only GARRISON_WRITERS, the unit's
// people ({{members}}), change anything.
func gateCmd(args []string) error {
	fs := flag.NewFlagSet("gate", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "address to serve on")
	upstream := fs.String("upstream", "http://127.0.0.1:8081", "the app, which only the gate reaches")
	userHeader := fs.String("user-header", "X-Garrison-User", "the header the app reads the person from")
	readPosts := fs.String("read-posts", "", "paths everyone signed in may POST to, comma-separated, e.g. a sign-in that makes a session")
	closed := fs.String("closed", "/api/shares,/api/public,/api/users", "path prefixes nobody reaches, comma-separated: public links would open files past the sign-in, and the people are Garrison's")
	files := fs.String("files", "", "the library's folder, of which a share link opens one file; empty: no such links")
	fs.Parse(args)
	up, err := url.Parse(*upstream)
	if err != nil {
		return err
	}
	key := os.Getenv(render.IngressKeyEnv)
	if key == "" {
		return fmt.Errorf("%s is not set: the gate needs a private environment", render.IngressKeyEnv)
	}
	g := &gate.Gate{Upstream: up, Key: key, Header: render.IngressHeader, UserHeader: *userHeader,
		Writers: gate.Writers(os.Getenv("GARRISON_WRITERS")), ReadPosts: gate.Writers(*readPosts), Closed: gate.Writers(*closed), Files: *files}
	log.Printf("gate on %s for %s; %d may change things", *listen, *upstream, len(g.Writers))
	return (&http.Server{Addr: *listen, Handler: g, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe()
}

// doorCmd answers Traefik's question, for each request to a private app of
// a unit, whether it may pass: Garrison's people by the login proxy, guests
// by the app's share links (docs/sharing.md).
func doorCmd(args []string) error {
	fs := flag.NewFlagSet("door", flag.ExitOnError)
	listen := fs.String("listen", ":8064", "address to serve on")
	sso := fs.String("sso", "http://sso:4180/", "the login proxy")
	ssoPublic := fs.String("sso-public", "http://sso-public:4180/", "the login proxy of the realm public")
	deployer := fs.String("deployer", "http://deployer:8090", "the deployer, which knows the units' own domains")
	gitURL := fs.String("git", "http://git:3000", "the Git server, which knows who is in a unit")
	config := fs.String("config", etcDir+"/install.env", "installation settings: DOMAIN")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the guests' key derives")
	feed := eventsFlags(fs)
	fs.Parse(args)
	store, err := feed.store()
	if err != nil {
		return err
	}
	if store == nil {
		return errors.New("-events-db is missing: the door reads the links from it")
	}
	_, vars, err := readEnvFile(*config)
	if err != nil {
		return err
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	u, err := url.Parse(*sso)
	if err != nil {
		return err
	}
	public, err := url.Parse(*ssoPublic)
	if err != nil {
		return err
	}
	git := &gitserver.Client{URL: *gitURL, ServiceKey: gitserver.KeyFrom(strings.TrimSpace(string(password)))}
	d := &door.Door{Links: store, People: door.UnitPeople(git, nil), SSO: u, SSOPublic: public, Domains: door.RemoteDomains(*deployer),
		Key: door.KeyFrom(strings.TrimSpace(string(password))), Domain: vars["DOMAIN"]}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("/", d)
	log.Printf("door on %s, before %s", *listen, *sso)
	return (&http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe()
}

// gitCmd runs the Git server: the repos and their database in -data, Git
// over HTTPS and the API for the control plane's parts (docs/git.md).
func gitCmd(args []string) error {
	fs := flag.NewFlagSet("git", flag.ExitOnError)
	listen := fs.String("listen", ":3000", "address to serve on")
	data := fs.String("data", "/data/git", "the repos (repos/<id>.git) and their database (garrison.db)")
	public := fs.String("url", "", "where people reach the server, e.g. https://git.garrison.example.com (default: https://git.garrison.$DOMAIN)")
	app := fs.String("app", "", "the app, where a browser is sent for a repo's or a change's page (default: https://app.garrison.$DOMAIN)")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service key derives")
	config := fs.String("config", etcDir+"/install.env", "installation settings: DOMAIN, and ADMIN_USER, the platform's own account")
	fs.Parse(args)
	_, vars, err := readEnvFile(*config)
	if err != nil {
		return err
	}
	if *public == "" {
		*public = "https://git.garrison." + vars["DOMAIN"]
	}
	if *app == "" {
		*app = "https://app.garrison." + vars["DOMAIN"]
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(*data, "repos"), 0o755); err != nil {
		return err
	}
	st, err := gitserver.OpenStore(filepath.Join(*data, "garrison.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	s := &gitserver.Server{Store: st, Root: filepath.Join(*data, "repos"), URL: *public, App: *app, Platform: vars["ADMIN_USER"],
		ServiceKey: gitserver.KeyFrom(strings.TrimSpace(string(password))), CheckFiles: filecheck.Check, Builds: runner.Builds}
	log.Printf("git: serving %s on %s, as %s", *data, *listen, *public)
	return (&http.Server{Addr: *listen, Handler: s.Handler(), ReadHeaderTimeout: 30 * time.Second}).ListenAndServe()
}

// runnerCmd runs the builds of the platform's repos (-units platform), or of
// every other unit's (-units others), as pods (docs/git.md).
func runnerCmd(args []string) error {
	fs := flag.NewFlagSet("runner", flag.ExitOnError)
	gitURL := fs.String("git", "http://git:3000", "the Git server's API")
	stepsGit := fs.String("steps-git", "http://git.garrison.svc.cluster.local:3000", "the Git server as the steps reach it")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service key derives")
	units := fs.String("units", "others", "platform: the garrison unit's repos; others: every other unit's")
	namespace := fs.String("namespace", "garrison-builds", "the namespace the builds' pods run in")
	node := fs.String("node", os.Getenv("NODE_NAME"), "the machine they run on; empty: any")
	registry := fs.String("registry", "", "where the steps push images (default: git.garrison.$DOMAIN)")
	caFile := fs.String("registry-ca", "", "the registry's certificate, when it is self-signed, for the steps")
	memory := fs.String("memory", "", "memory limit of each step, e.g. 4Gi")
	timeout := fs.Duration("timeout", time.Hour, "longest a build may take")
	fs.Parse(args)
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	if *registry == "" {
		*registry = "git.garrison." + os.Getenv("DOMAIN")
	}
	ca := ""
	if *caFile != "" {
		if b, err := os.ReadFile(*caFile); err == nil {
			ca = string(b)
		}
	}
	platform := *units == "platform"
	r := &runner.Runner{
		Git:    &gitserver.Client{URL: *gitURL, ServiceKey: gitserver.KeyFrom(strings.TrimSpace(string(password)))},
		Engine: &runner.Pods{Namespace: *namespace, Node: *node, Memory: *memory},
		For:    func(unit string) bool { return (unit == "garrison") == platform },
		GitURL: *stepsGit, Registry: *registry, RegistryCA: ca, Timeout: *timeout,
	}
	log.Printf("runner: the builds of the %s units' repos, as pods in %s", *units, *namespace)
	r.Run(context.Background())
	return nil
}

// gitKeyCmd prints the Git server's service key, derived from the admin
// password: the installer's scripts act as the platform with it.
func gitKeyCmd(args []string) error {
	fs := flag.NewFlagSet("git-key", flag.ExitOnError)
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password")
	fs.Parse(args)
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	fmt.Println(gitserver.KeyFrom(strings.TrimSpace(string(password))))
	return nil
}

// registryKeysCmd writes the public key that the registry checks the Git
// server's tokens with (jwks.json, root.crt), derived from the admin
// password as the server's own: the registry's init container runs it.
func registryKeysCmd(args []string) error {
	fs := flag.NewFlagSet("registry-keys", flag.ExitOnError)
	out := fs.String("out", "/keys", "where to write jwks.json and root.crt")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password")
	fs.Parse(args)
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	return gitserver.RegistryKeys(gitserver.KeyFrom(strings.TrimSpace(string(password))), *out)
}

func renderCmd(args []string) error {
	fs := flag.NewFlagSet("render", flag.ExitOnError)
	var o render.Options
	fs.StringVar(&o.Environment, "env", stack.MainEnvironment, "environment to render")
	fs.StringVar(&o.Domain, "domain", "", "installation domain, e.g. example.com")
	fs.StringVar(&o.DataRoot, "data-root", "", "where the ZFS pool is mounted (default /garrison)")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("render needs exactly one stack file")
	}
	s, err := load(fs.Arg(0))
	if err != nil {
		return err
	}
	out, err := render.Kubernetes(s, o)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}

// keycloakVerifier accepts access tokens of the installation's Keycloak
// realm issued to clients. Keycloak may still be starting.
func keycloakVerifier(ctx context.Context, domain string, pem []byte, caFile string, clients []string) (*gateway.KeycloakVerifier, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: no certificate", caFile)
	}
	httpClient := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	issuer := "https://keycloak.garrison." + domain + "/realms/garrison"
	for {
		verifier, err := gateway.NewKeycloakVerifier(oidc.ClientContext(ctx, httpClient), issuer, clients)
		if err == nil {
			return verifier, nil
		}
		log.Printf("waiting for Keycloak: %v", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// agentsCmd serves the agent service: the app's chats with the agents,
// through the API, and an OpenAI-compatible API whose models are the agents. It runs each turn of an
// agent: the LLM, which only it has the key of, with the agent's tools from
// the gateway, acting as the person chatting.
func agentsCmd(args []string) error {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	listen := fs.String("listen", ":8070", "address to serve the API on (/v1)")
	config := fs.String("config", etcDir+"/install.env", "installation settings")
	gitURL := fs.String("git", "http://git:3000", "the Git server's URL")
	gatewayURL := fs.String("gateway", "http://gateway:8080/mcp", "the gateway's MCP endpoint")
	searchURL := fs.String("search", "http://searxng:8080", "SearXNG, for the agents' web_search")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service keys derive")
	keyFile := fs.String("llm-key-file", etcDir+"/llm-api-key", "the install's LLM's API key")
	keyDir := fs.String("llm-keys", etcDir+"/llm-keys", "the providers' API keys, a file per provider named after it")
	modelsCheck := fs.Duration("models-check", time.Minute, "how often to look for a changed llm/providers.yaml in garrison's config")
	modelsEvery := fs.Duration("models-every", 24*time.Hour, "how often to ask the providers for their models")
	caFile := fs.String("ca", "/run/secrets/tls.crt", "certificate the installation's TLS is verified with")
	evalsEvery := fs.Duration("evals-every", time.Minute, "how often to look for pull requests of garrison/config that change an agent, for the check garrison/evals (0: never)")
	clients := fs.String("clients", "sso", "Keycloak clients whose access tokens are accepted, comma-separated: the sign-in's, which the API passes on for the app's chats")
	image := fs.String("sandbox-image", "", "the sandbox image; if empty, turns run in this process")
	namespace := fs.String("sandbox-namespace", "", "run the sandboxes as pods in this Kubernetes namespace; empty: as Docker containers through -sandbox-docker")
	dockerAddr := fs.String("sandbox-docker", "sandbox-guard:2375", "the Docker API sandboxes are started through")
	network := fs.String("sandbox-network", "garrison-sandboxes", "the network of the sandboxes")
	sandboxListen := fs.String("sandbox-listen", ":8071", "address to serve the sandboxes on: the LLM and the tools")
	sandboxAPI := fs.String("sandbox-api", "http://agents:8071", "that address, as sandboxes reach it")
	memory := fs.Int64("sandbox-memory", 1<<30, "memory limit of a sandbox, in bytes")
	cpus := fs.Float64("sandbox-cpus", 1, "CPU limit of a sandbox")
	buildsNamespace := fs.String("builds-namespace", "", "build the images of agents with packages as pods in this Kubernetes namespace; empty: every sandbox runs -sandbox-image")
	idle := fs.Duration("sandbox-idle", 15*time.Minute, "a sandbox without a message this long is stopped")
	perPerson := fs.Int("sandbox-per-person", 3, "running sandboxes per person")
	runtime := fs.String("sandbox-runtime", "runsc", "the runtime sandboxes run under (gVisor), as root; empty: Docker's default, as the image's user")
	internetListen := fs.String("internet-listen", ":8072", "address to serve the sandboxes' proxy to the internet on")
	apiKeysDir := fs.String("apikeys", "", "the units' API keys the deployer writes, <unit>/<name>.json, which the proxy adds to the agents' requests to <name>.key.garrison; empty: none")
	internetProxy := fs.String("internet-proxy", "http://agents:8072", "that address, as sandboxes reach it; empty: no internet for any agent")
	vmsOn := fs.Bool("vms", false, "the agents' throwaway VMs (vm_start, vm_run, vm_stop) in the namespace "+vms.Namespace+", with KubeVirt (garrison/kubevirt)")
	alertsListen := fs.String("alerts-listen", "", "address to take Alertmanager's webhook on (/alerts), which starts routines with on_alert; empty: none")
	alertsTokenFile := fs.String("alerts-token-file", "/run/secrets/alerts-token", "the bearer token Alertmanager sends")
	feed := eventsFlags(fs)
	fs.Parse(args)
	store, err := feed.store()
	if err != nil {
		return err
	}

	_, vars, err := readEnvFile(*config)
	if err != nil {
		return err
	}
	domain := vars["DOMAIN"]
	if domain == "" || vars["ADMIN_USER"] == "" {
		return fmt.Errorf("%s must set DOMAIN and ADMIN_USER", *config)
	}
	// The install's LLM, if its answers named one: the first provider. Else
	// the setup on the dashboard adds the providers.
	model, base := vars["LLM_MODEL"], vars["LLM_BASE_URL"]
	if base != "" && model == "" {
		model = "gpt-oss:120b"
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	pem, err := os.ReadFile(*caFile)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	verifier, err := keycloakVerifier(ctx, domain, pem, *caFile, strings.Split(*clients, ","))
	if err != nil {
		return err
	}
	adminPassword := strings.TrimSpace(string(password))
	g := gitClient(*gitURL, vars["ADMIN_USER"], adminPassword)
	srv := &agentapi.Server{
		Agents:       &agentapi.RepoAgents{Git: g},
		Verifier:     verifier,
		NoteKey:      gateway.NoteKey(adminPassword),
		LLM:          &agentapi.LLM{URL: base, KeyFile: *keyFile},
		Gateway:      &agentapi.Gateway{URL: *gatewayURL, ServiceKey: gateway.ServiceKey(adminPassword)},
		Domain:       domain,
		DefaultModel: model,
		Git:          g,
		Media:        g,
		Units:        &agentapi.GatewayPoster{URL: strings.TrimSuffix(*gatewayURL, "/mcp"), ServiceKey: gateway.ServiceKey(adminPassword)},
		Events:       recorder(store),
	}
	// What agents say that no message waits for goes into the app:
	// people's chats and the feed.
	if store != nil {
		srv.Poster = &agentapi.AppPoster{Chats: store, Events: recorder(store), Domain: domain}
	}
	// Each turn's trace, for the dashboard's agent pages (kept 14 days).
	if store != nil {
		srv.Traces = store
		// What fails of a change wakes the agent that proposed it.
		srv.Feed = store
	}
	// ComfyUI, outside Garrison, e.g. http://192.168.1.20:8188: the agents'
	// generate_media, into their unit's media library.
	if u := vars["COMFYUI_URL"]; u != "" {
		srv.ComfyUI, srv.Styles = &agentapi.ComfyUI{URL: u}, g
		log.Printf("generate_media uses ComfyUI at %s", u)
	}
	// A text-to-speech service outside Garrison with an OpenAI-style
	// /v1/audio/speech, e.g. Kokoro: the agents' generate_speech.
	if u := vars["TTS_URL"]; u != "" {
		srv.Speech, srv.Styles = &agentapi.Speech{URL: u}, g
		log.Printf("generate_speech uses the text-to-speech service at %s", u)
	}
	// The system stack searxng: web_search for agents that list it.
	srv.Search = &agentapi.Search{URL: *searchURL}
	if *vmsOn {
		srv.VMs, srv.VMProxy = &vms.Manager{Run: vms.Runner(apply.Exec)}, *internetProxy
		go srv.VMs.Serve(ctx, log.Printf)
	}
	srv.Models = &agentapi.Models{
		Git: g, KeyDir: *keyDir, InstallURL: base, InstallModel: model, InstallKey: *keyFile,
		Events: srv.Events, Domain: domain,
	}
	go srv.Models.Run(ctx, *modelsCheck, *modelsEvery)
	if *image != "" {
		// The sandbox image is pulled from the registry as the platform, with
		// the service key, if the build did not leave it on this machine.
		auth, _ := json.Marshal(map[string]string{"username": vars["ADMIN_USER"], "password": gitserver.KeyFrom(adminPassword), "serveraddress": "git.garrison." + domain})
		var engine sandbox.Engine = &sandbox.Docker{Addr: *dockerAddr}
		if *namespace != "" {
			// Pods: the kubelet pulls the image with the platform's pull secret,
			// and pods look the agent service up by name, on no Docker network.
			engine, *network = &sandbox.Kubernetes{Namespace: *namespace, PullSecret: "registry-pull"}, ""
		}
		srv.Sandboxes = &sandbox.Manager{
			Engine: engine, Image: *image, Network: *network, API: *sandboxAPI,
			Proxy: *internetProxy, Runtime: *runtime,
			Memory: *memory, CPUs: *cpus, Pids: 512, Idle: *idle, PerPerson: *perPerson,
			RegistryAuth: base64.URLEncoding.EncodeToString(auth),
		}
		if store != nil {
			// What the agents remember of their chats, kept outside the sandboxes.
			srv.Sessions = store
			go srv.TidySessions(ctx)
			if *buildsNamespace != "" {
				srv.Images = &agentapi.Images{
					Base: *image, Agents: srv.Agents, Store: store, Events: srv.Events, Tokens: g.Git,
					Engine:   &runner.Pods{Namespace: *buildsNamespace, Node: os.Getenv("NODE_NAME")},
					Registry: "git.garrison." + domain, RegistryCA: string(pem),
				}
				go srv.Images.Run(ctx)
			}
		}
		go func() {
			for ctx.Err() == nil {
				err := srv.Sandboxes.Clean(ctx)
				if err == nil {
					break
				}
				log.Printf("agents: sandboxes: %v", err)
				time.Sleep(5 * time.Second)
			}
			srv.Sandboxes.Run(ctx)
		}()
		srv.GitProxy = &agentapi.GitProxy{Git: g, Agents: srv.Agents}
		sb := &http.Server{Addr: *sandboxListen, Handler: srv.SandboxHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sb.Close()
		}()
		if *internetProxy != "" {
			ip := &agentapi.InternetProxy{Server: srv, KeysDir: *apiKeysDir}
			// Tests only: addresses that are not public, e.g. a fake web
			// site in the cluster, which the agents may reach as if it were.
			if also := vars["INTERNET_ALLOW"]; also != "" {
				allowed, ranges, err := agentapi.PublicOr(also)
				if err != nil {
					return err
				}
				ip.Allowed = allowed
				log.Printf("agents: the proxy also lets through %v (INTERNET_ALLOW, for tests)", ranges)
			}
			proxy := &http.Server{Addr: *internetListen, Handler: ip, ReadHeaderTimeout: 10 * time.Second}
			go func() {
				<-ctx.Done()
				proxy.Close()
			}()
			go func() {
				if err := proxy.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					log.Fatalf("agents: internet proxy: %v", err)
				}
			}()
		}
		go func() {
			if err := sb.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("agents: sandboxes: %v", err)
			}
		}()
		// The check garrison/evals: a pull request of garrison/config that
		// changes an agent, or of a unit's config that changes its cases or
		// what its agents may do there, has the cases run before and
		// after, in these sandboxes.
		if *evalsEvery > 0 {
			go (&evalcheck.Checker{Git: g, Turns: srv, Units: srv.Units, Poster: srv.Poster}).Run(ctx, *evalsEvery)
		}
		// What people and their programs push from outside is read by an
		// agent before it merges itself.
		go (&agentapi.Reviews{Git: g.Git, Agents: srv.Agents, Turn: srv.ReviewTurn, Poster: srv.Poster}).Run(ctx, 10*time.Second)
		routines := &agentapi.Routines{Server: srv, Git: g, Location: zone(vars["TIMEZONE"])}
		if store != nil {
			// Agents say in the person's chat when their changes are merged and live.
			go (&agentapi.Followups{Feed: store, Cards: g, Poster: srv.Poster, Dashboard: "https://garrison." + domain, App: "https://app.garrison." + domain, Platform: g.User}).Run(ctx, 10*time.Second)
		}
		if store != nil {
			routines.Store = store
			routines.Feed = store // on_event routines read it
		}
		// What routines ask people (ask_person), kept with the feed so a
		// question outlives a restart.
		srv.Questions = &agentapi.Questions{Server: srv, Store: &events.MemoryQuestions{}}
		if store != nil {
			srv.Questions.Store = store
		}
		go srv.Questions.Run(ctx)
		if store != nil {
			// The app's chats; a turn that ran before this start is gone.
			srv.Chats = store
			go func() {
				if err := store.StopChats(ctx); err != nil {
					log.Printf("agents: chats: %v", err)
				}
			}()
		}
		go routines.Run(ctx)
		if store != nil {
			// Turns cut off by the last stop: ended, and their people told.
			go srv.ReportInterrupted(ctx, store)
			// So were the merges that waited for their checks.
			srv.MergeWaits = store
			go srv.ReportMergeWaits(ctx)
		}
		if *alertsListen != "" {
			token, err := os.ReadFile(*alertsTokenFile)
			if err != nil {
				return fmt.Errorf("-alerts-token-file: %w", err)
			}
			mux := http.NewServeMux()
			mux.Handle("POST /alerts", routines.AlertHandler(strings.TrimSpace(string(token))))
			alerts := &http.Server{Addr: *alertsListen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if err := alerts.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					log.Fatalf("agents: alerts: %v", err)
				}
			}()
			log.Printf("agents: Alertmanager's webhook on %s/alerts", *alertsListen)
		}
		log.Printf("agents: sandboxes from %s on %s under %q, served on %s, proxy on %s", *image, *network, *runtime, *sandboxListen, *internetListen)
	}
	// Turns stream for minutes: no write timeout.
	server := &http.Server{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		// Turns cut off from here on are reported by the next start.
		srv.Stop()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Printf("agents: API on %s/v1, LLM %s at %s", *listen, model, base)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// feedFlags name the feed's database.
type feedFlags struct{ url, passwordFile *string }

func eventsFlags(fs *flag.FlagSet) feedFlags {
	return feedFlags{
		url:          fs.String("events-db", "", "the feed's Postgres database, e.g. postgres://garrison@postgres:5432/garrison; empty: no feed"),
		passwordFile: fs.String("events-db-password-file", "/run/secrets/garrison-db-password", "its password"),
	}
}

// store is the feed's store, or nil without -events-db. It connects when
// first used: Postgres may not answer yet.
func (f feedFlags) store() (*events.Lazy, error) {
	if *f.url == "" {
		return nil, nil
	}
	u, err := url.Parse(*f.url)
	if err != nil || u.User == nil {
		return nil, fmt.Errorf("-events-db: want postgres://USER@HOST/DATABASE, got %q", *f.url)
	}
	pw, err := os.ReadFile(*f.passwordFile)
	if err != nil {
		return nil, err
	}
	u.User = url.UserPassword(u.User.Username(), strings.TrimSpace(string(pw)))
	q := u.Query()
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable") // on the system network only
	}
	u.RawQuery = q.Encode()
	return &events.Lazy{URL: u.String()}, nil
}

// links avoids a non-nil interface holding a nil store.
func links(s *events.Lazy) events.Links {
	if s == nil {
		return nil
	}
	return s
}

// recorder avoids a non-nil interface holding a nil store.
func recorder(s *events.Lazy) events.Recorder {
	if s == nil {
		return nil
	}
	return s
}

// homeCmd serves the dashboard: the feed of what happens and how it was
// handled, to each person what they may read. Traefik puts it behind the
// sign-in, which names the person.
func homeCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, listen, store, err := newHome(ctx, "home", ":8060", args)
	if err != nil {
		return err
	}
	go store.Prune(ctx)
	return serve(ctx, "home: the dashboard", listen, s.Handler())
}

// apiCmd serves the API, at api.garrison.<domain>: what the dashboard shows, as
// JSON, and its live feed, for the front end at app.garrison.<domain>, scripts and
// tests. Traefik puts it behind the same sign-in as the dashboard.
func apiCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, listen, _, err := newHome(ctx, "api", ":8062", args)
	if err != nil {
		return err
	}
	go s.RunPush(ctx)
	return serve(ctx, "api: the API", listen, s.APIHandler("https://app.garrison."+s.Domain))
}

// serve serves h on listen until ctx ends, then lets requests finish.
func serve(ctx context.Context, what, listen string, h http.Handler) error {
	server := &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Printf("%s on %s", what, listen)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// newHome reads the dashboard's flags (for the role name, serving on
// listen by default) and makes its server, with the events store.
func newHome(ctx context.Context, name, listenDefault string, args []string) (*home.Server, string, *events.Lazy, error) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	listen := fs.String("listen", listenDefault, "address to serve on")
	config := fs.String("config", etcDir+"/install.env", "installation settings")
	gitURL := fs.String("git", "http://git:3000", "the Git server's URL, to ask what each person may read")
	passwordFile := fs.String("password-file", etcDir+"/admin-password", "the admin password, from which the service keys derive")
	deployer := fs.String("deployer", "", "the deployer's URL, which gives the units' public keys for the secrets page and the apps for the Apps page (e.g. http://deployer:8090); empty: neither page")
	agentsURL := fs.String("agents", "", "the agent service's URL, which says which agents work now (e.g. http://agents:8070); empty: the dashboard does not show it")
	gatewayURL := fs.String("gateway", "", "the gateway's URL, which gives each unit's unit.md for the Units page (e.g. http://gateway:8080); empty: no Units page")
	keycloakURL := fs.String("keycloak", "", "Keycloak's URL, where the setup makes the first root admin (e.g. http://keycloak:8080); empty: no setup")
	setupToken := fs.String("setup-token-file", "", "the setup's token, which the installer printed in its link; with -keycloak and -deployer, /setup completes the installation")
	kubeDir := fs.String("kube", "", "where the pod's service account token and CA are (e.g. /run/secrets/kubernetes.io/serviceaccount): the apps' VMs and their screens; empty: none")
	prometheus := fs.String("prometheus", "", "Prometheus's URL, which says where data is for the Storage page (e.g. http://prometheus:9090); empty: no Storage page")
	app := fs.String("app", "", "the front end's address (e.g. https://app.garrison.example): the dashboard's pages send people there once they have an account; empty: the dashboard shows them")
	feed := eventsFlags(fs)
	fs.Parse(args)

	_, vars, err := readEnvFile(*config)
	if err != nil {
		return nil, "", nil, err
	}
	if vars["DOMAIN"] == "" || vars["ADMIN_USER"] == "" {
		return nil, "", nil, fmt.Errorf("%s must set DOMAIN and ADMIN_USER", *config)
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return nil, "", nil, err
	}
	store, err := feed.store()
	if err != nil {
		return nil, "", nil, err
	}
	if store == nil {
		return nil, "", nil, fmt.Errorf("-events-db is needed")
	}
	adminPassword := strings.TrimSpace(string(password))
	g := gitClient(*gitURL, vars["ADMIN_USER"], adminPassword)
	s := &home.Server{Events: store, Access: g, Changes: g, Tokens: g, Builds: g, Domain: vars["DOMAIN"]}
	if *deployer != "" {
		s.Secrets = &secrets.Store{Git: g, Recipients: secrets.Remote(*deployer), Run: secrets.Runner(apply.Exec), Domain: vars["DOMAIN"]}
		s.Providers = homeProviders{g}
		s.Apps = home.RemoteApps(*deployer)
		s.Machine = homeMachine{g, *deployer}
		s.Domains = homeDomains{g, *deployer}
		s.Snapshots = home.RemoteSnapshots(*deployer, gateway.ServiceKey(adminPassword))
	}
	if *kubeDir != "" && s.Apps != nil {
		k, err := kube.InCluster(*kubeDir)
		if err != nil {
			return nil, "", nil, fmt.Errorf("-kube: %w", err)
		}
		s.Screens = k
	}
	if *prometheus != "" {
		s.Storage = func(ctx context.Context) (storage.Report, error) { return storage.Read(ctx, nil, *prometheus) }
		s.NewPool = g.ProposePool
	}
	if *agentsURL != "" {
		s.Running = home.RemoteRunning(*agentsURL, gateway.ServiceKey(adminPassword))
		if store != nil {
			s.Chats, s.ChatAgents = store, home.RemoteChatAgents(*agentsURL)
		}
	}
	if *gatewayURL != "" {
		s.Units = home.RemoteUnits(*gatewayURL, gateway.ServiceKey(adminPassword))
		s.Autonomy = g
		s.Evals = g
	}
	if store != nil {
		s.Traces, s.Shots, s.Links = store, store, store
		s.Push = &home.Push{Store: store, Extra: strings.FieldsFunc(vars["PUSH_SERVICES"], func(r rune) bool { return r == ',' || r == ' ' })}
	}
	s.PlatformUser, s.App = vars["ADMIN_USER"], strings.TrimSuffix(*app, "/")
	// The chats' voice, outside Garrison like ComfyUI: answers read aloud
	// with TTS_URL (Kokoro, as generate_speech), what people say written
	// down with STT_URL (a Whisper ASR web service).
	if tts, stt := vars["TTS_URL"], vars["STT_URL"]; tts != "" || stt != "" {
		s.Voice = &home.Voice{TTS: tts, STT: stt}
		log.Printf("%s: the chats' voice: text-to-speech %q, speech-to-text %q", name, tts, stt)
	}
	if *keycloakURL != "" {
		kc := &gateway.Keycloak{URL: *keycloakURL, User: vars["ADMIN_USER"], Password: adminPassword}
		if *setupToken != "" && s.Secrets != nil {
			s.Setup = homeSetup{g: g, kc: kc, secrets: s.Secrets}
			s.SetupTokenFile = *setupToken
		}
		s.People, s.Invites = homePeople{g: g, kc: kc}, store
	}
	return s, *listen, store, nil
}

// zone is Garrison's time zone, TIMEZONE in install.env (e.g.
// Europe/Berlin); UTC if unset or unknown.
func zone(name string) *time.Location {
	if name == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		log.Printf("TIMEZONE %q: %v; schedules run in UTC", name, err)
		return time.UTC
	}
	return loc
}

// homeMachine is the deployer's report of the machine, and the change that
// asks for another version of its system.
type homeMachine struct {
	g        *gateway.Git
	deployer string
}

func (h homeMachine) Report(ctx context.Context) (gitops.MachineReport, error) {
	return home.RemoteMachine(ctx, h.deployer)
}

func (h homeMachine) Propose(ctx context.Context, person, version string, at time.Time) (int, error) {
	return h.g.ProposeMachineSystem(ctx, person, version, at)
}

// homeDomains is the deployer's list of the units' own domains, and the
// change that asks for one.
type homeDomains struct {
	g        *gateway.Git
	deployer string
}

func (h homeDomains) List(ctx context.Context) ([]gitops.DomainState, error) {
	return home.RemoteDomains(ctx, h.deployer)
}

func (h homeDomains) Propose(ctx context.Context, person, unit, domain, app string, drop bool) (int, error) {
	c, err := h.g.ProposeDomain(ctx, person, unit, domain, app, drop)
	return c.Number, err
}

// homePeople is Keycloak and the Git server for the People page and its links.
type homePeople struct {
	g  *gateway.Git
	kc *gateway.Keycloak
}

func (h homePeople) List(ctx context.Context) ([]home.Person, error) {
	list, err := h.kc.People(ctx)
	out := make([]home.Person, 0, len(list))
	for _, p := range list {
		out = append(out, home.Person{Username: p.Username, Email: p.Email, Root: p.Root, Enabled: p.Enabled})
	}
	return out, err
}

func (h homePeople) Add(ctx context.Context, username, email, password string) error {
	return h.kc.AddPerson(ctx, username, email, password, false)
}

func (h homePeople) SetPassword(ctx context.Context, username, password string) error {
	return h.kc.SetPassword(ctx, username, password)
}

func (h homePeople) ProposeMember(ctx context.Context, as, unit, person, role string) (int, error) {
	c, err := h.g.ProposeMember(ctx, as, unit, person, role, "")
	return c.Number, err
}

// homeSetup is Keycloak and garrison's config for the dashboard's setup.
type homeSetup struct {
	g       *gateway.Git
	kc      *gateway.Keycloak
	secrets home.Secrets
}

func (h homeSetup) RootAdmins(ctx context.Context) ([]string, error) { return h.kc.RootAdmins(ctx) }

func (h homeSetup) AddRootAdmin(ctx context.Context, username, email, password string) error {
	return h.kc.AddRootAdmin(ctx, username, email, password)
}

func (h homeSetup) Configured(ctx context.Context) (bool, error) {
	raw, err := h.g.File(ctx, models.Unit, models.Repo, models.ProvidersFile)
	return strings.TrimSpace(raw) != "", err
}

// Save stores the keys first, so the agent service has them once the
// providers are on main, then writes both files in one commit.
func (h homeSetup) Save(ctx context.Context, person string, providers, catalog []byte, keys map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		if err := h.secrets.Set(ctx, secrets.PlatformUnit, models.KeySecret(name), keys[name], h.g.User); err != nil {
			return fmt.Errorf("the key of %s: %w", name, err)
		}
	}
	return h.g.Commit(ctx, models.Unit, models.Repo, "The LLM providers and the default model, from the setup", person,
		map[string][]byte{models.ProvidersFile: providers, models.ModelsFile: catalog})
}

// homeProviders is garrison's config for the dashboard's Models page.
type homeProviders struct{ g *gateway.Git }

func (h homeProviders) Providers(ctx context.Context) (models.Providers, models.Catalog, bool, error) {
	l, ok, err := h.g.LLM(ctx, "main")
	return l.Providers, l.Catalog, ok, err
}

func (h homeProviders) Agents(ctx context.Context) ([]home.AgentModel, error) {
	defs, err := h.g.Definitions(ctx)
	if err != nil {
		return nil, err
	}
	l, _, err := h.g.LLM(ctx, "main")
	if err != nil {
		return nil, err
	}
	out := make([]home.AgentModel, 0, len(defs))
	for _, a := range defs {
		m := a.Model
		if m != "" {
			_, _, m = l.Providers.Resolve(m)
		}
		out = append(out, home.AgentModel{Name: a.Name, Description: a.Description, Model: m})
	}
	return out, nil
}

func (h homeProviders) ProposeModels(ctx context.Context, person, def string, choose map[string]string, sees *string) (int, error) {
	c, err := h.g.ProposeModels(ctx, person, def, choose, sees, "")
	if errors.Is(err, gateway.ErrInvalid) {
		err = fmt.Errorf("%w: %v", models.ErrInvalidProvider, err)
	}
	return c.Number, err
}

func (h homeProviders) ProposeProvider(ctx context.Context, person, name, apiURL string, include []string) (int, error) {
	c, err := h.g.ProposeProvider(ctx, person, name, apiURL, include, "")
	if errors.Is(err, gateway.ErrInvalid) {
		err = fmt.Errorf("%w: %v", models.ErrInvalidProvider, err)
	}
	return c.Number, err
}
