// Package vms runs the agents' throwaway VMs: an agent starts one (Ubuntu,
// Debian, Fedora), runs commands in it over SSH and stops it, for work its
// sandbox cannot do (a kernel module, Docker, systemd, another system).
// Each is a KubeVirt VirtualMachineInstance in Namespace, started from a
// container disk and kept nowhere: nothing of it is in Git or on ZFS. The
// agent service holds each VM's SSH key, in memory only; a VM whose key it
// lost, by restarting, and one past its time are deleted (Reap).
package vms

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"garrison/control-plane/internal/render"
)

// Namespace is where the VMs run (garrison/kubevirt: its NetworkPolicy
// lets only the agent service in, to SSH, and the VMs out only to the
// cluster's DNS and the agent service's internet proxy).
const Namespace = "garrison-vms"

// Image is a system an agent may start.
type Image struct {
	Name  string // as people say it
	Image string // KubeVirt's container disk
	User  string // its cloud image's user, who may sudo
}

// Images are the systems offered, by the name the agent gives.
var Images = map[string]Image{
	"ubuntu": {"Ubuntu 26.04", "quay.io/containerdisks/ubuntu:26.04", "ubuntu"},
	"debian": {"Debian 13", "quay.io/containerdisks/debian:13", "debian"},
	"fedora": {"Fedora 44", "quay.io/containerdisks/fedora:44", "fedora"},
}

// Limits: a unit's VMs at once, a VM's size, and how long it lives.
const (
	MaxPerUnit     = 2
	MaxCPUs        = 4
	MaxMemoryGi    = 8
	DefaultMinutes = 60
	MaxMinutes     = 240
	// MaxOutput is how much of a command's output the agent gets: its end.
	MaxOutput = 20000
)

// Labels and annotations on each VM.
const (
	LabelUnit       = "garrison.unit"
	LabelOwner      = "garrison.io/vm-owner" // a hash of agent and person
	AnnotationAgent = "garrison.io/agent"
	AnnotationOwner = "garrison.io/person"
	AnnotationEnds  = "garrison.io/ends" // RFC 3339
	AnnotationImage = "garrison.io/image"
)

// Runner runs kubectl (apply.Runner's shape).
type Runner func(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error)

// Owner is whose a VM is: the agent (<unit>/<agent>) in one person's turns.
// A VM started in alice's chat is not the same agent's in bob's.
type Owner struct{ Agent, Person string }

func (o Owner) unit() string { u, _, _ := strings.Cut(o.Agent, "/"); return u }

// label is the owner as a label value: a hash, as names hold characters
// labels do not. The annotations say it in full.
func (o Owner) label() string {
	sum := sha256.Sum256([]byte(o.Agent + "\x00" + o.Person))
	return hex.EncodeToString(sum[:20])
}

// VM is one of an owner's VMs, as the tools tell of it.
type VM struct {
	Name  string
	Image string // the key of Images
	Phase string // KubeVirt's: Pending, Scheduling, Scheduled, Running...
	IP    string
	Ends  time.Time
	Agent string
	Owner string
}

// Manager starts, reaches and stops the VMs, as the agent service.
type Manager struct {
	Run Runner
	Now func() time.Time
	// Dial reaches a VM's SSH; nil: TCP to its pod's address, port 22.
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// Wait is how long Start waits for SSH to answer (5 minutes).
	Wait time.Duration
	// NoRoom is how long it waits on a VM no machine has the memory or
	// CPUs for (30 s): only another VM stopping makes room.
	NoRoom time.Duration
	poll   time.Duration // between looks (5 s)

	mu   sync.Mutex
	keys map[string]ssh.Signer // by VM name
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) kubectl(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return m.Run(ctx, nil, stdin, "kubectl", append([]string{"--namespace", Namespace}, args...)...)
}

// list reads the VMs that selector names (a label selector; "" for all).
func (m *Manager) list(ctx context.Context, selector string) ([]VM, error) {
	args := []string{"get", "virtualmachineinstances.kubevirt.io", "--output", "json"}
	if selector != "" {
		args = append(args, "--selector", selector)
	}
	out, err := m.kubectl(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Name        string
				Annotations map[string]string
			}
			Status struct {
				Phase      string
				Interfaces []struct {
					IPAddress string `json:"ipAddress"`
				}
			}
		}
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, err
	}
	var vms []VM
	for _, i := range l.Items {
		v := VM{Name: i.Metadata.Name, Image: i.Metadata.Annotations[AnnotationImage], Phase: i.Status.Phase,
			Agent: i.Metadata.Annotations[AnnotationAgent], Owner: i.Metadata.Annotations[AnnotationOwner]}
		v.Ends, _ = time.Parse(time.RFC3339, i.Metadata.Annotations[AnnotationEnds])
		if len(i.Status.Interfaces) > 0 {
			v.IP = i.Status.Interfaces[0].IPAddress
		}
		vms = append(vms, v)
	}
	sort.Slice(vms, func(a, b int) bool { return vms[a].Name < vms[b].Name })
	return vms, nil
}

// Of are the owner's VMs.
func (m *Manager) Of(ctx context.Context, o Owner) ([]VM, error) {
	vms, err := m.list(ctx, LabelOwner+"="+o.label())
	if err != nil {
		return nil, err
	}
	var mine []VM
	for _, v := range vms { // the label is a prefix only for long names
		if v.Agent == o.Agent && v.Owner == o.Person {
			mine = append(mine, v)
		}
	}
	return mine, nil
}

// ErrLimit is a start refused by a limit; its message says which.
var ErrLimit = errors.New("limit")

// Start starts a VM of image for o, cpus and memory (GiB) large, which
// stops by itself after minutes, and waits until its SSH answers. The VM is
// deleted again if it does not.
func (m *Manager) Start(ctx context.Context, o Owner, image string, cpus, memoryGi, minutes int) (VM, error) {
	img, ok := Images[image]
	if !ok {
		return VM{}, fmt.Errorf("%w: no image %q; there are %s", ErrLimit, image, strings.Join(ImageNames(), ", "))
	}
	cpus, memoryGi, minutes = max(cpus, 1), max(memoryGi, 2), max(minutes, 0)
	if minutes == 0 {
		minutes = DefaultMinutes
	}
	if cpus > MaxCPUs || memoryGi > MaxMemoryGi || minutes > MaxMinutes {
		return VM{}, fmt.Errorf("%w: at most %d CPUs, %d GiB and %d minutes", ErrLimit, MaxCPUs, MaxMemoryGi, MaxMinutes)
	}
	running, err := m.list(ctx, LabelUnit+"="+o.unit())
	if err != nil {
		return VM{}, err
	}
	if len(running) >= MaxPerUnit {
		var names []string
		for _, v := range running {
			names = append(names, v.Name)
		}
		return VM{}, fmt.Errorf("%w: %s has %d VMs already (%s), as many as a unit may: stop one first", ErrLimit, o.unit(), len(running), strings.Join(names, ", "))
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return VM{}, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return VM{}, err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return VM{}, err
	}
	b := make([]byte, 3)
	rand.Read(b)
	name := "vm-" + hex.EncodeToString(b)
	ends := m.now().Add(time.Duration(minutes) * time.Minute).UTC()
	obj, err := json.Marshal(vmi(name, o, image, img, cpus, memoryGi, ends, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))))
	if err != nil {
		return VM{}, err
	}
	// Its key first: Reap deletes a VM whose key this service does not hold.
	m.mu.Lock()
	if m.keys == nil {
		m.keys = map[string]ssh.Signer{}
	}
	m.keys[name] = signer
	m.mu.Unlock()
	if _, err := m.kubectl(ctx, obj, "create", "--filename", "-"); err != nil {
		m.remove(context.WithoutCancel(ctx), name)
		return VM{}, err
	}
	wait := m.Wait
	if wait == 0 {
		wait = 5 * time.Minute
	}
	deadline := m.now().Add(wait)
	noRoomWait, poll := m.NoRoom, m.poll
	if noRoomWait == 0 {
		noRoomWait = 30 * time.Second
	}
	if poll == 0 {
		poll = 5 * time.Second
	}
	var noRoomSince time.Time
	for {
		if vms, err := m.Of(ctx, o); err == nil {
			for _, v := range vms {
				if v.Name == name && v.Phase == "Running" && v.IP != "" {
					if _, _, err := m.exec(ctx, v, "true", nil, 20*time.Second); err == nil {
						return v, nil
					}
				}
			}
		}
		// A VM no machine has room for will not get it by waiting, unless
		// another VM stops meanwhile: told after noRoomWait, not after wait.
		if why, needs, ok := m.noRoom(ctx, name); !ok {
			noRoomSince = time.Time{}
		} else if noRoomSince.IsZero() {
			noRoomSince = m.now()
		} else if m.now().Sub(noRoomSince) >= noRoomWait {
			m.remove(context.WithoutCancel(ctx), name)
			return VM{}, fmt.Errorf("%w: no machine has room for %s, which needs %s with KubeVirt's share (Kubernetes: %s); ask for less memory or fewer CPUs (2 GiB and 1 CPU at least), or stop another VM first", ErrLimit, name, needs, why)
		}
		if m.now().After(deadline) || ctx.Err() != nil {
			m.remove(context.WithoutCancel(ctx), name)
			return VM{}, fmt.Errorf("%s did not answer within %s, and is gone again: the machine may lack the memory, or KubeVirt hardware virtualization", name, wait)
		}
		select {
		case <-ctx.Done():
		case <-time.After(poll):
		}
	}
}

// noRoom says whether Kubernetes finds no machine with the memory or CPUs
// for VM name's pod: its reason, and what the pod asks for. A lack of
// anything else (KubeVirt's /dev/kvm while virt-handler starts) is waited
// out like a slow boot.
func (m *Manager) noRoom(ctx context.Context, name string) (why, needs string, ok bool) {
	out, err := m.kubectl(ctx, nil, "get", "pods", "--selector", "vm.kubevirt.io/name="+name, "--output", "json")
	if err != nil {
		return "", "", false
	}
	var l struct {
		Items []struct {
			Spec struct {
				Containers []struct {
					Resources struct{ Requests map[string]string }
				}
			}
			Status struct {
				Conditions []struct{ Type, Status, Reason, Message string }
			}
		}
	}
	if json.Unmarshal(out, &l) != nil {
		return "", "", false
	}
	for _, p := range l.Items {
		for _, c := range p.Status.Conditions {
			if c.Type != "PodScheduled" || c.Status != "False" || c.Reason != "Unschedulable" ||
				!strings.Contains(c.Message, "Insufficient memory") && !strings.Contains(c.Message, "Insufficient cpu") {
				continue
			}
			var mem int64
			cpu := 0.0
			for _, ct := range p.Spec.Containers {
				mem += bytesOf(ct.Resources.Requests["memory"])
				cpu += cpusOf(ct.Resources.Requests["cpu"])
			}
			why, _, _ = strings.Cut(c.Message, " preemption:")
			return strings.TrimSpace(why), fmt.Sprintf("%.1f GiB of memory and %.2g CPUs", float64(mem)/(1<<30), cpu), true
		}
	}
	return "", "", false
}

// bytesOf reads a Kubernetes memory quantity (2318Mi, 2Gi, 2500M,
// 2147483648); 0 for what it does not know.
func bytesOf(q string) int64 {
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}} {
		if n, ok := strings.CutSuffix(q, u.suffix); ok {
			v, err := strconv.ParseFloat(n, 64)
			if err != nil {
				return 0
			}
			return int64(v * float64(u.mult))
		}
	}
	v, _ := strconv.ParseFloat(q, 64)
	return int64(v)
}

// cpusOf reads a Kubernetes CPU quantity (100m, 2); 0 for what it does not
// know.
func cpusOf(q string) float64 {
	if n, ok := strings.CutSuffix(q, "m"); ok {
		v, _ := strconv.ParseFloat(n, 64)
		return v / 1000
	}
	v, _ := strconv.ParseFloat(q, 64)
	return v
}

// vmi is the VirtualMachineInstance of a VM: its container disk, a cloud-init
// disk with the user's key (and sudo keeping the proxy's variables, which
// each command sets), on the pod's network.
func vmi(name string, o Owner, key string, img Image, cpus, memoryGi int, ends time.Time, authorized string) map[string]any {
	userData := "#cloud-config\nhostname: " + name + "\nssh_authorized_keys:\n  - " + authorized + "\n" +
		"write_files:\n  - path: /etc/sudoers.d/90-garrison-proxy\n    permissions: '0440'\n" +
		"    content: |\n      Defaults env_keep += \"http_proxy https_proxy no_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY\"\n"
	annotations := map[string]any{AnnotationAgent: o.Agent, AnnotationOwner: o.Person,
		AnnotationEnds: ends.Format(time.RFC3339), AnnotationImage: key}
	for k, v := range render.VMPodAnnotations() { // as a stack's VMs
		annotations[k] = v
	}
	return map[string]any{
		"apiVersion": "kubevirt.io/v1", "kind": "VirtualMachineInstance",
		"metadata": map[string]any{
			"name":        name,
			"labels":      map[string]string{LabelUnit: o.unit(), LabelOwner: o.label()},
			"annotations": annotations,
		},
		"spec": map[string]any{
			"terminationGracePeriodSeconds": 0,
			"domain": map[string]any{
				"cpu":    map[string]any{"cores": cpus},
				"memory": map[string]any{"guest": fmt.Sprintf("%dGi", memoryGi)},
				"devices": map[string]any{
					"disks": []any{
						map[string]any{"name": "system", "disk": map[string]any{"bus": "virtio"}},
						map[string]any{"name": "cloudinit", "disk": map[string]any{"bus": "virtio"}},
					},
					"interfaces": []any{map[string]any{"name": "default", "masquerade": map[string]any{}}},
				},
			},
			"networks": []any{map[string]any{"name": "default", "pod": map[string]any{}}},
			"volumes": []any{
				map[string]any{"name": "system", "containerDisk": map[string]any{"image": img.Image}},
				map[string]any{"name": "cloudinit", "cloudInitNoCloud": map[string]any{"userData": userData}},
			},
		},
	}
}

// ImageNames are the images offered, sorted.
func ImageNames() []string {
	var n []string
	for k := range Images {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// find is the owner's VM name, or an error that lists the owner's VMs.
func (m *Manager) find(ctx context.Context, o Owner, name string) (VM, error) {
	vms, err := m.Of(ctx, o)
	if err != nil {
		return VM{}, err
	}
	var names []string
	for _, v := range vms {
		if v.Name == name {
			return v, nil
		}
		names = append(names, v.Name)
	}
	if len(names) == 0 {
		return VM{}, fmt.Errorf("you have no VM %s, nor any other running: start one with vm_start", name)
	}
	return VM{}, fmt.Errorf("you have no VM %s; yours: %s", name, strings.Join(names, ", "))
}

// Result is what a command did.
type Result struct {
	Output   string // stdout and stderr together, its end if long
	Exit     int    // -1: it did not end in time
	Duration time.Duration
}

// Exec runs command in the owner's VM name, with env (KEY=VALUE, e.g. the
// proxy), as the image's user, for up to timeout.
func (m *Manager) Exec(ctx context.Context, o Owner, name, command string, env []string, timeout time.Duration) (Result, error) {
	v, err := m.find(ctx, o, name)
	if err != nil {
		return Result{}, err
	}
	if v.Phase != "Running" || v.IP == "" {
		return Result{}, fmt.Errorf("%s is %s, not running", name, strings.ToLower(v.Phase))
	}
	start := m.now()
	out, exit, err := m.exec(ctx, v, command, env, timeout)
	return Result{Output: out, Exit: exit, Duration: m.now().Sub(start)}, err
}

// exec runs command in v over SSH: its output, and its exit status.
func (m *Manager) exec(ctx context.Context, v VM, command string, env []string, timeout time.Duration) (string, int, error) {
	m.mu.Lock()
	signer := m.keys[v.Name]
	m.mu.Unlock()
	if signer == nil {
		return "", 0, fmt.Errorf("%s lost its key when the agent service restarted, and is stopped soon: start another", v.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(v.IP, "22")
	var conn net.Conn
	var err error
	if m.Dial != nil {
		conn, err = m.Dial(ctx, addr)
	} else {
		conn, err = (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return "", 0, err
	}
	defer conn.Close()
	// The handshake and the session end with ctx: SSH's own wait does not.
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	user := Images[v.Image].User
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		// A VM made a minute ago, on the cluster's network, that nobody else
		// reaches: its host key is new each time, and cannot be known.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 15 * time.Second,
	})
	if err != nil {
		return "", 0, err
	}
	client := ssh.NewClient(cc, chans, reqs)
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		return "", 0, err
	}
	defer sess.Close()
	out := &tail{max: MaxOutput}
	sess.Stdout, sess.Stderr = out, out
	var prefix strings.Builder
	for _, kv := range env {
		k, val, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&prefix, "export %s=%s; ", k, shellQuote(val))
	}
	done := make(chan error, 1)
	go func() { done <- sess.Run(prefix.String() + command) }()
	select {
	case err := <-done:
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return out.String(), exit.ExitStatus(), nil
		}
		return out.String(), 0, err
	case <-ctx.Done():
		client.Close()
		return out.String(), -1, nil
	}
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// tail keeps the last max bytes written to it.
type tail struct {
	mu   sync.Mutex
	max  int
	buf  bytes.Buffer
	lost int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.lost += over
		t.buf.Next(over)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lost > 0 {
		return fmt.Sprintf("[%d bytes before]\n%s", t.lost, t.buf.String())
	}
	return t.buf.String()
}

// Stop deletes the owner's VM name.
func (m *Manager) Stop(ctx context.Context, o Owner, name string) error {
	if _, err := m.find(ctx, o, name); err != nil {
		return err
	}
	return m.remove(ctx, name)
}

func (m *Manager) remove(ctx context.Context, name string) error {
	m.mu.Lock()
	delete(m.keys, name)
	m.mu.Unlock()
	_, err := m.kubectl(ctx, nil, "delete", "virtualmachineinstances.kubevirt.io", name, "--ignore-not-found", "--wait=false")
	return err
}

var vmName = regexp.MustCompile(`^vm-[0-9a-f]{6}$`)

// Reap deletes the VMs past their time, and those whose key this service
// does not hold (started before it restarted): nobody can reach them.
// It answers what it deleted.
func (m *Manager) Reap(ctx context.Context) ([]string, error) {
	vms, err := m.list(ctx, "")
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, v := range vms {
		m.mu.Lock()
		_, known := m.keys[v.Name]
		m.mu.Unlock()
		if !vmName.MatchString(v.Name) || (known && m.now().Before(v.Ends)) {
			continue
		}
		if err := m.remove(ctx, v.Name); err != nil {
			return gone, err
		}
		gone = append(gone, v.Name)
	}
	return gone, nil
}

// Serve reaps every minute until ctx ends.
func (m *Manager) Serve(ctx context.Context, logf func(string, ...any)) {
	for {
		if gone, err := m.Reap(ctx); err != nil {
			logf("vms: %v", err)
		} else if len(gone) > 0 {
			logf("vms: stopped %s: past their time, or their keys lost", strings.Join(gone, ", "))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}
