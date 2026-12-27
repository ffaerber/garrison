package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/machineos"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/system"
)

// The machine's own system, where it is Talos (docs/talos.md, "Updating
// Talos"). Once a day the deployer looks which versions are out, for the
// app to offer. garrison/config's machines/system.yaml says which one the
// machine is to run; the deployer has a job of its own bring it there
// (internal/machineos), as the deployer goes down with the machine, and
// tells the feed how it went. One update per commit of that file: one that
// went back is tried again only when somebody asks again.

const (
	machineDir   = "machine" // in WorkDir
	updateFile   = "update.json"
	offersFile   = "offers.json"
	machineJob   = "update"
	offersEvery  = 24 * time.Hour
	offersRetry  = time.Hour
	releasesPage = "https://api.github.com/repos/siderolabs/talos/releases?per_page=50"
)

type machineState struct {
	told   string    // the commit whose end the feed has
	failed string    // what last went wrong, to say it once
	looked time.Time // the last look for new versions
}

// MachineReport is the main machine's system, as the app shows it.
type MachineReport struct {
	Name   string `json:"name"`
	System string `json:"system"` // Talos (v1.15.0), Ubuntu 26.04 LTS
	Kernel string `json:"kernel"`
	// Talos is its version, empty on another system, which Garrison does
	// not update; Offers the versions it may go to.
	Talos  string              `json:"talos,omitempty"`
	Offers []machineos.Release `json:"offers"`
	// Asked is the version garrison/config asks for later, at At; Update
	// the last update, or the one going on.
	Asked  string            `json:"asked,omitempty"`
	At     *time.Time        `json:"at,omitempty"`
	Update *machineos.Update `json:"update,omitempty"`
}

func (c *Config) machineFile(name string) string { return filepath.Join(c.WorkDir, machineDir, name) }

// node is the main machine: its name, address and system.
func (c *Config) node(ctx context.Context) (r MachineReport, address string, err error) {
	return c.nodeBy(ctx, "--selector", apply.MainNodeLabel)
}

// nodeBy is the first machine kubectl finds by flag and value.
func (c *Config) nodeBy(ctx context.Context, flag, value string) (r MachineReport, address string, err error) {
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "nodes", flag, value, "--output", "json")
	if err != nil {
		return r, "", err
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Addresses []struct{ Type, Address string } `json:"addresses"`
				NodeInfo  struct {
					OSImage       string `json:"osImage"`
					KernelVersion string `json:"kernelVersion"`
				} `json:"nodeInfo"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return r, "", err
	}
	if len(list.Items) == 0 {
		return r, "", fmt.Errorf("there is no machine with %s %s", flag, value)
	}
	n := list.Items[0]
	for _, a := range n.Status.Addresses {
		if a.Type == "InternalIP" && address == "" {
			address = a.Address
		}
	}
	info := n.Status.NodeInfo
	return MachineReport{Name: n.Metadata.Name, System: info.OSImage, Kernel: info.KernelVersion, Talos: machineos.Running(info.OSImage)}, address, nil
}

// updateMachine takes the update garrison/config asks for a step on.
func (c *Config) updateMachine(ctx context.Context, cfgDir string, now time.Time) {
	if c.Host != apply.HostTalos {
		return
	}
	err := c.machineStep(ctx, cfgDir, now)
	if err == nil {
		c.machine.failed = ""
		return
	}
	log.Printf("machine: %v", err)
	if err.Error() != c.machine.failed {
		c.machine.failed = err.Error()
		c.record(ctx, events.Event{Kind: events.KindMachine, Status: events.StatusFailed, Unit: c.Org,
			Title: "the machine's system cannot be updated as " + stack.MachineSystemFile + " asks", Detail: err.Error(), Key: "machine-failed:" + err.Error()})
	}
}

func (c *Config) machineStep(ctx context.Context, cfgDir string, now time.Time) error {
	// Both use one namespace, and restart the machine.
	if renaming, err := c.renaming(ctx); err != nil || renaming {
		return err
	}
	u, err := machineos.Read(c.machineFile(updateFile))
	if err != nil {
		return err
	}
	if u.Phase != "" && !u.Over() {
		return c.followUpdate(ctx, u)
	}
	if u.Over() && c.machine.told != u.Commit {
		c.tellUpdate(ctx, u)
		if err := c.endUpdate(ctx); err != nil {
			return err
		}
		c.machine.told = u.Commit
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.MachineSystemFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	want, err := stack.ParseMachineSystem(data)
	if err != nil {
		return fmt.Errorf("%s: %w", stack.MachineSystemFile, err)
	}
	commit, err := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", stack.MachineSystemFile)
	if err != nil {
		return err
	}
	if u.Commit == commit || now.Before(want.At) {
		return nil
	}
	n, address, err := c.node(ctx)
	if err != nil {
		return err
	}
	if n.Talos == want.Talos && (want.Schematic == "" || u.Phase == machineos.Done && u.Schematic == want.Schematic) {
		return nil
	}
	if err := machineos.Follows(n.Talos, want.Talos); err != nil {
		return err
	}
	u = machineos.Update{Commit: commit, Machine: n.Name, From: n.Talos, To: want.Talos, Schematic: want.Schematic,
		Phase: machineos.Asked, Began: now.UTC()}
	if err := os.MkdirAll(filepath.Join(c.WorkDir, machineDir), 0o755); err != nil {
		return err
	}
	if err := c.startUpdate(ctx, u, address); err != nil {
		return err
	}
	c.tellUpdate(ctx, u)
	return nil
}

func (c *Config) tellUpdate(ctx context.Context, u machineos.Update) {
	ev := events.Event{Kind: events.KindMachine, Unit: c.Org, Commit: u.Commit, Key: "machine:" + u.Commit}
	from, to := u.Names()
	switch u.Phase {
	case machineos.Done:
		ev.Status = events.StatusOK
		ev.Title = fmt.Sprintf("%s runs Talos now: %s", u.Machine, to)
		ev.Detail = fmt.Sprintf("Before, it ran %s. Everything that ran then has run on the new version for a while, so it stays.", from)
	case machineos.Failed:
		ev.Status = events.StatusFailed
		ev.Title = fmt.Sprintf("the update of %s's Talos was not taken: it runs %s", u.Machine, from)
		ev.Detail = u.Why + "\n\nIt is tried again only when it is asked for again."
	default:
		ev.Status = events.StatusRunning
		ev.Title = fmt.Sprintf("updating the Talos of %s, from %s to %s: everything stops for a minute or two while it restarts", u.Machine, from, to)
	}
	log.Printf("machine: %s", ev.Title)
	c.record(ctx, ev)
}

// followUpdate sees that an update that runs has its job, which goes on by
// itself after each restart.
func (c *Config) followUpdate(ctx context.Context, u machineos.Update) error {
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "job", machineJob, "--namespace", machineos.Namespace, "--ignore-not-found",
		"--output", `jsonpath={.metadata.name}/{.status.conditions[?(@.type=="Failed")].message}`)
	if err != nil {
		return err
	}
	name, failed, _ := strings.Cut(strings.TrimSpace(string(out)), "/")
	if failed != "" {
		u.Phase, u.Ended = machineos.Failed, time.Now().UTC()
		u.Why = "its job gave up: " + failed
		return machineos.Write(c.machineFile(updateFile), u)
	}
	if name != "" {
		return nil
	}
	_, address, err := c.node(ctx)
	if err != nil {
		return err
	}
	return c.startUpdate(ctx, u, address)
}

// startUpdate writes u for its job and makes that: a privileged pod, in a
// namespace of its own, which alone gets rights over the machine from Talos.
func (c *Config) startUpdate(ctx context.Context, u machineos.Update, address string) error {
	image, err := c.machineRights(ctx, machineJob,
		[]map[string]any{
			{"apiGroups": []string{""}, "resources": []string{"nodes"}, "verbs": []string{"get", "list"}},
			{"apiGroups": []string{"apps"}, "resources": []string{"deployments", "statefulsets", "daemonsets"}, "verbs": []string{"get", "list"}}},
		[]map[string]any{{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"get", "create", "delete"}}})
	if err != nil {
		return err
	}
	if err := machineos.Write(c.machineFile(updateFile), u); err != nil {
		return err
	}
	if err := c.applyJSON(ctx, updateJob(u, address, image, filepath.Join(c.WorkDir, machineDir))); err != nil {
		// Without its job nothing goes on: asked for anew at the next sync.
		os.Remove(c.machineFile(updateFile))
		return err
	}
	return nil
}

// machineRights makes the namespace of what works on the machine, with the
// account name, which may do anywhere what cluster lists and there what own
// does, and, from Talos, the right over the machine. It gives the control
// plane's image, for its pod.
func (c *Config) machineRights(ctx context.Context, account string, cluster, own []map[string]any) (image string, err error) {
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "deployment", "deployer", "--namespace", system.Namespace,
		"--output", "jsonpath={.spec.template.spec.containers[0].image}")
	if err != nil {
		return "", err
	}
	ns := machineos.Namespace
	named := func(name string) map[string]any { return map[string]any{"name": name, "namespace": ns} }
	if err := c.applyJSON(ctx, map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": ns}}); err != nil {
		return "", err
	}
	if err := apply.CopyPullSecret(ctx, c.Run, ns); err != nil {
		return "", err
	}
	rbac := "rbac.authorization.k8s.io"
	objects := []map[string]any{
		// Talos answers it with the Secret of the same name.
		map[string]any{"apiVersion": "talos.dev/v1alpha1", "kind": "ServiceAccount", "metadata": named("talos"), "spec": map[string]any{"roles": []string{"os:admin"}}},
		map[string]any{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": named(account)},
		map[string]any{"apiVersion": rbac + "/v1", "kind": "ClusterRole", "metadata": map[string]any{"name": ns}, "rules": cluster},
		map[string]any{"apiVersion": rbac + "/v1", "kind": "ClusterRoleBinding", "metadata": map[string]any{"name": ns},
			"roleRef":  map[string]string{"apiGroup": rbac, "kind": "ClusterRole", "name": ns},
			"subjects": []map[string]string{{"kind": "ServiceAccount", "name": account, "namespace": ns}}},
	}
	if len(own) > 0 {
		objects = append(objects,
			map[string]any{"apiVersion": rbac + "/v1", "kind": "Role", "metadata": named(account), "rules": own},
			map[string]any{"apiVersion": rbac + "/v1", "kind": "RoleBinding", "metadata": named(account),
				"roleRef":  map[string]string{"apiGroup": rbac, "kind": "Role", "name": account},
				"subjects": []map[string]string{{"kind": "ServiceAccount", "name": account, "namespace": ns}}})
	}
	if err := c.applyJSON(ctx, objects...); err != nil {
		return "", fmt.Errorf("the rights over the machine (does Talos's configuration have KubeTalosAPIAccessConfig for %s? installer/talos/config.py): %w", ns, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// updateJob is the updater's job. A restart of the machine ends its pod,
// and the job makes the next, which goes on.
func updateJob(u machineos.Update, address, image, dir string) map[string]any {
	return map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": machineJob, "namespace": machineos.Namespace},
		"spec": map[string]any{
			"backoffLimit": 20,
			"template": map[string]any{"spec": map[string]any{
				"restartPolicy": "Never", "nodeName": u.Machine, "priorityClassName": "system-node-critical",
				"serviceAccountName": machineJob, "enableServiceLinks": false, "terminationGracePeriodSeconds": 2,
				// The machine's own network, which is there before the pods'.
				"hostNetwork": true, "dnsPolicy": "ClusterFirstWithHostNet",
				"imagePullSecrets": []map[string]string{{"name": render.PullSecret}},
				"tolerations":      []map[string]string{{"operator": "Exists"}},
				"containers": []map[string]any{{
					"name": "update", "image": image, "imagePullPolicy": "IfNotPresent",
					"args": []string{"machine-update", "-file=/state/" + updateFile, "-node=" + u.Machine, "-address=" + address, "-image=" + image},
					"env":  []map[string]string{{"name": "TALOSCONFIG", "value": "/talos/config"}},
					// The boot loader's variables, and the kernel's restart.
					"securityContext": map[string]any{"privileged": true},
					"volumeMounts": []map[string]any{
						{"name": "state", "mountPath": "/state"}, {"name": "talos", "mountPath": "/talos", "readOnly": true},
						{"name": "talosctl", "mountPath": "/talosctl", "readOnly": true}},
				}},
				"volumes": []map[string]any{
					{"name": "state", "hostPath": map[string]string{"path": dir, "type": "Directory"}},
					{"name": "talos", "secret": map[string]any{"secretName": "talos"}},
					{"name": "talosctl", "image": map[string]string{"reference": "ghcr.io/siderolabs/talosctl:" + u.To, "pullPolicy": "IfNotPresent"}},
				},
			}},
		},
	}
}

// endUpdate takes away the job and its rights over the machine.
func (c *Config) endUpdate(ctx context.Context) error {
	if _, err := c.Run(ctx, nil, nil, "kubectl", "delete", "namespace", machineos.Namespace, "--ignore-not-found", "--wait=false"); err != nil {
		return err
	}
	_, err := c.Run(ctx, nil, nil, "kubectl", "delete", "clusterrole,clusterrolebinding", machineos.Namespace, "--ignore-not-found")
	return err
}

// offersDue looks once a day which versions of Talos are out. It asks
// GitHub, and says nothing about this installation.
func (c *Config) offersDue(ctx context.Context, now time.Time) {
	if c.Host != apply.HostTalos || now.Sub(c.machine.looked) < offersEvery {
		return
	}
	c.machine.looked = now
	if err := c.lookForOffers(ctx); err != nil {
		log.Printf("machine: new versions of Talos: %v", err)
		c.machine.looked = now.Add(offersRetry - offersEvery)
	}
}

func (c *Config) lookForOffers(ctx context.Context) error {
	n, _, err := c.node(ctx)
	if err != nil {
		return err
	}
	all, err := talosReleases(ctx, c.Outside)
	if err != nil {
		return err
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(c.WorkDir, machineDir), 0o755); err != nil {
		return err
	}
	if err := durable.Write(c.machineFile(offersFile), data, 0o644); err != nil {
		return err
	}
	for _, r := range machineos.Offers(n.Talos, all) {
		c.record(ctx, events.Event{Kind: events.KindMachine, Status: events.StatusOK, Unit: c.Org, Audience: events.AudienceMembers,
			Title:  fmt.Sprintf("Talos %s is out: %s runs %s", r.Version, n.Name, n.Talos),
			Detail: "A root admin can have it installed from the Storage page. What is new: " + r.Notes, Key: "talos-out:" + r.Version})
	}
	return nil
}

// talosReleases are the released versions, no pre-releases.
func talosReleases(ctx context.Context, client *http.Client) ([]machineos.Release, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesPage, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var list []struct {
		Tag        string    `json:"tag_name"`
		URL        string    `json:"html_url"`
		Published  time.Time `json:"published_at"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&list); err != nil {
		return nil, err
	}
	var out []machineos.Release
	for _, r := range list {
		if !r.Draft && !r.Prerelease {
			out = append(out, machineos.Release{Version: r.Tag, Published: r.Published.UTC().Format(time.DateOnly), Notes: r.URL})
		}
	}
	return out, nil
}

// MachineHandler answers the main machine's system (MachineReport).
func (c *Config) MachineHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, err := c.machineReport(r.Context(), time.Now())
		if err != nil {
			log.Printf("machine: %v", err)
			http.Error(w, "the machine's system cannot be read right now", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rep)
	})
}

func (c *Config) machineReport(ctx context.Context, now time.Time) (MachineReport, error) {
	rep, _, err := c.node(ctx)
	if err != nil {
		return rep, err
	}
	rep.Offers = []machineos.Release{}
	if rep.Talos == "" {
		return rep, nil
	}
	if data, err := os.ReadFile(c.machineFile(offersFile)); err == nil {
		var all []machineos.Release
		if err := json.Unmarshal(data, &all); err != nil {
			return rep, err
		}
		rep.Offers = append(rep.Offers, machineos.Offers(rep.Talos, all)...)
	}
	if data, err := os.ReadFile(filepath.Join(c.WorkDir, "repos", "config", stack.MachineSystemFile)); err == nil {
		if want, err := stack.ParseMachineSystem(data); err == nil && want.At.After(now) {
			rep.Asked, rep.At = want.Talos, &want.At
		}
	}
	u, err := machineos.Read(c.machineFile(updateFile))
	if err != nil {
		return rep, err
	}
	if u.Phase != "" {
		u.Ran = nil
		rep.Update = &u
	}
	return rep, nil
}
