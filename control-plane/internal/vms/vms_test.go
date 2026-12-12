package vms

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// cluster is kubectl on a fake cluster: the VMs created, each Running at
// once with an address, which Dial sends to an SSH server that takes only
// the key its cloud-init gave.
type cluster struct {
	mu   sync.Mutex
	vms  map[string]map[string]any
	ran  []string // commands the SSH server ran
	user []string // the users they ran as
	pods []any    // what get pods returns
}

func (c *cluster) run(_ context.Context, _ []string, stdin []byte, name string, args ...string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if name != "kubectl" || args[0] != "--namespace" || args[1] != Namespace {
		return nil, fmt.Errorf("unexpected %s %v", name, args)
	}
	switch args[2] {
	case "create":
		var o map[string]any
		if err := json.Unmarshal(stdin, &o); err != nil {
			return nil, err
		}
		c.vms[o["metadata"].(map[string]any)["name"].(string)] = o
	case "delete":
		delete(c.vms, args[4])
	case "get":
		if args[3] == "pods" {
			return json.Marshal(map[string]any{"items": c.pods})
		}
		sel := ""
		for i, a := range args {
			if a == "--selector" {
				sel = args[i+1]
			}
		}
		var items []any
		for _, o := range c.vms {
			md := o["metadata"].(map[string]any)
			labels := md["labels"].(map[string]any)
			if k, v, ok := strings.Cut(sel, "="); ok && labels[k] != v {
				continue
			}
			items = append(items, map[string]any{"metadata": md,
				"status": map[string]any{"phase": "Running", "interfaces": []any{map[string]any{"ipAddress": "10.42.0.9"}}}})
		}
		return json.Marshal(map[string]any{"items": items})
	}
	return nil, nil
}

// authorized is the key the VM's cloud-init names.
func (c *cluster) authorized(vm string) ssh.PublicKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	o, ok := c.vms[vm]
	if !ok {
		return nil
	}
	for _, v := range o["spec"].(map[string]any)["volumes"].([]any) {
		ci, ok := v.(map[string]any)["cloudInitNoCloud"].(map[string]any)
		if !ok {
			continue
		}
		for _, line := range strings.Split(ci["userData"].(string), "\n") {
			if l, ok := strings.CutPrefix(strings.TrimSpace(line), "- ssh-ed25519 "); ok {
				k, _, _, _, err := ssh.ParseAuthorizedKey([]byte("ssh-ed25519 " + l))
				if err == nil {
					return k
				}
			}
		}
	}
	return nil
}

// dial serves one SSH connection for the VM named in ctx's test: a session
// whose command's output is "ran <command>", exit status 3 for "false".
func (c *cluster) dial(vm *string) func(context.Context, string) (net.Conn, error) {
	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hostKey)
	return func(_ context.Context, addr string) (net.Conn, error) {
		if addr != "10.42.0.9:22" {
			return nil, fmt.Errorf("dialled %s", addr)
		}
		// TCP, not net.Pipe: both sides send their version first, and a
		// pipe holds nothing until the other reads.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		defer l.Close()
		a, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			return nil, err
		}
		b, err := l.Accept()
		if err != nil {
			return nil, err
		}
		cfg := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			want := c.authorized(*vm)
			if want == nil || !bytes.Equal(want.Marshal(), key.Marshal()) {
				return nil, errors.New("not its key")
			}
			c.mu.Lock()
			c.user = append(c.user, meta.User())
			c.mu.Unlock()
			return nil, nil
		}}
		cfg.AddHostKey(signer)
		go func() {
			_, chans, reqs, err := ssh.NewServerConn(b, cfg)
			if err != nil {
				return
			}
			go ssh.DiscardRequests(reqs)
			for nc := range chans {
				ch, in, _ := nc.Accept()
				go func() {
					for r := range in {
						if r.Type != "exec" {
							r.Reply(false, nil)
							continue
						}
						r.Reply(true, nil)
						n := binary.BigEndian.Uint32(r.Payload)
						cmd := string(r.Payload[4 : 4+n])
						c.mu.Lock()
						c.ran = append(c.ran, cmd)
						c.mu.Unlock()
						status := uint32(0)
						if strings.HasSuffix(cmd, "false") {
							status = 3
						}
						fmt.Fprintf(ch, "ran %s", cmd)
						ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, status))
						ch.Close()
					}
				}()
			}
		}()
		return a, nil
	}
}

func newManager(t *testing.T) (*Manager, *cluster, *string) {
	t.Helper()
	c := &cluster{vms: map[string]map[string]any{}}
	vm := new(string)
	return &Manager{Run: c.run, Dial: c.dial(vm), Wait: time.Second}, c, vm
}

// An agent starts a VM for one person, runs commands in it as the image's
// user, with the proxy's variables, and stops it; nobody else's turns
// reach it, and a unit has at most MaxPerUnit at once.
func TestAnAgentsVM(t *testing.T) {
	ctx := context.Background()
	m, c, current := newManager(t)
	alice := Owner{Agent: "lab/operator", Person: "alice"}
	// Start names the VM only once it answers; the fake's server needs to
	// know it beforehand: the first VM made.
	m.Now = time.Now
	go func() {
		for *current == "" {
			c.mu.Lock()
			for n := range c.vms {
				*current = n
			}
			c.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}()
	v, err := m.Start(ctx, alice, "debian", 2, 4, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !vmName.MatchString(v.Name) || v.Image != "debian" || time.Until(v.Ends) < 29*time.Minute {
		t.Errorf("started %+v", v)
	}
	spec, _ := json.Marshal(c.vms[v.Name])
	for _, want := range []string{`"quay.io/containerdisks/debian:13"`, `"cores":2`, `"guest":"4Gi"`, `env_keep`, `"garrison.unit":"lab"`, `"masquerade":{}`, `"container.apparmor.security.beta.kubernetes.io/compute":"unconfined"`} {
		if !strings.Contains(string(spec), want) {
			t.Errorf("no %s in %s", want, spec)
		}
	}
	r, err := m.Exec(ctx, alice, v.Name, "uname -a", []string{"https_proxy=http://sandbox:t'k@agents:8072"}, time.Minute)
	if err != nil || r.Exit != 0 || r.Output != `ran export https_proxy='http://sandbox:t'\''k@agents:8072'; uname -a` {
		t.Errorf("exec: %+v %v", r, err)
	}
	if r, _ := m.Exec(ctx, alice, v.Name, "false", nil, time.Minute); r.Exit != 3 {
		t.Errorf("exit status: %+v", r)
	}
	if c.user[len(c.user)-1] != "debian" {
		t.Errorf("ran as %v", c.user)
	}
	// The same agent in bob's turns does not reach alice's VM.
	bob := Owner{Agent: "lab/operator", Person: "bob"}
	if _, err := m.Exec(ctx, bob, v.Name, "id", nil, time.Minute); err == nil || !strings.Contains(err.Error(), "no VM") {
		t.Errorf("bob ran in alice's VM: %v", err)
	}
	if err := m.Stop(ctx, bob, v.Name); err == nil {
		t.Error("bob stopped alice's VM")
	}
	// Two at most in lab: a third waits for one to stop.
	c.vms["vm-000001"] = map[string]any{"metadata": map[string]any{"name": "vm-000001", "labels": map[string]any{LabelUnit: "lab"}, "annotations": map[string]any{}}}
	if _, err := m.Start(ctx, bob, "ubuntu", 1, 2, 0); !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "stop one first") {
		t.Errorf("a third VM in lab: %v", err)
	}
	for _, bad := range []struct {
		image             string
		cpus, mem, minute int
	}{{"windows", 1, 2, 0}, {"ubuntu", 9, 2, 0}, {"ubuntu", 1, 64, 0}, {"ubuntu", 1, 2, 1000}} {
		if _, err := m.Start(ctx, Owner{Agent: "x/operator", Person: "carol"}, bad.image, bad.cpus, bad.mem, bad.minute); !errors.Is(err, ErrLimit) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if err := m.Stop(ctx, alice, v.Name); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.vms[v.Name]; ok {
		t.Error("the VM is still there")
	}
	if _, err := m.Exec(ctx, alice, v.Name, "id", nil, time.Minute); err == nil {
		t.Error("ran in a stopped VM")
	}
}

// A VM no machine has the memory for is told as such, with what it needs,
// after NoRoom rather than Wait, and is deleted again.
func TestNoRoom(t *testing.T) {
	m, c, _ := newManager(t)
	c.pods = []any{map[string]any{
		"spec": map[string]any{"containers": []any{
			map[string]any{"resources": map[string]any{"requests": map[string]any{"memory": "2318Mi", "cpu": "100m"}}},
			map[string]any{"resources": map[string]any{"requests": map[string]any{"memory": "40M", "cpu": "5m"}}},
		}},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable",
			"message": "0/1 nodes are available: 1 Insufficient memory. preemption: 0/1 nodes are available: 1 No preemption victims found for incoming pod."}}},
	}}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { now = now.Add(20 * time.Second); return now }
	m.Wait, m.poll = time.Hour, time.Millisecond
	// The VM never runs: the fake reports it Running without an answer.
	m.Dial = func(context.Context, string) (net.Conn, error) { return nil, errors.New("no answer") }
	_, err := m.Start(context.Background(), Owner{Agent: "lab/operator", Person: "alice"}, "ubuntu", 1, 2, 0)
	if !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "needs 2.3 GiB of memory and 0.11 CPUs") ||
		!strings.Contains(err.Error(), "(Kubernetes: 0/1 nodes are available: 1 Insufficient memory.)") {
		t.Errorf("no room: %v", err)
	}
	if now.Sub(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)) > 5*time.Minute {
		t.Errorf("waited until %s", now)
	}
	if len(c.vms) != 0 {
		t.Errorf("left %v", c.vms)
	}
	// Anything else lacking is waited out: KubeVirt's kvm while it starts.
	c.pods[0].(map[string]any)["status"].(map[string]any)["conditions"].([]any)[0].(map[string]any)["message"] = "0/1 nodes are available: 1 Insufficient devices.kubevirt.io/kvm."
	m.Wait = 3 * time.Minute
	if _, err := m.Start(context.Background(), Owner{Agent: "lab/operator", Person: "alice"}, "ubuntu", 1, 2, 0); err == nil || errors.Is(err, ErrLimit) {
		t.Errorf("no kvm yet: %v", err)
	}
}

// Reap deletes a VM past its time, and one whose key this service does not
// hold, as after a restart; it keeps the others.
func TestReap(t *testing.T) {
	ctx := context.Background()
	m, c, _ := newManager(t)
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	vm := func(name string, ends time.Time) {
		c.vms[name] = map[string]any{"metadata": map[string]any{"name": name, "labels": map[string]any{LabelUnit: "lab"},
			"annotations": map[string]any{AnnotationEnds: ends.Format(time.RFC3339)}}}
	}
	vm("vm-aaaaaa", now.Add(time.Minute))  // ours, in time
	vm("vm-bbbbbb", now.Add(-time.Minute)) // ours, past its time
	vm("vm-cccccc", now.Add(time.Hour))    // not ours: its key is lost
	vm("desk", now.Add(-time.Hour))        // not a throwaway VM's name
	signer, _ := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(make([]byte, 32)))
	m.keys = map[string]ssh.Signer{"vm-aaaaaa": signer, "vm-bbbbbb": signer}
	gone, err := m.Reap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(gone, " ") != "vm-bbbbbb vm-cccccc" {
		t.Errorf("reaped %v", gone)
	}
	if _, ok := c.vms["vm-aaaaaa"]; !ok {
		t.Error("a VM in its time is gone")
	}
	if _, ok := c.vms["desk"]; !ok {
		t.Error("a VM not of the agents is gone")
	}
}
