package machineos

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/system"
)

// Namespace is where the updater's job runs, and nothing else: Talos gives
// a pod there the rights over the machine it asks for (installer/talos/
// config.py, KubeTalosAPIAccessConfig).
const Namespace = "garrison-machine"

// Talos is the machine the updater's pod runs on.
type Talos struct {
	Run      apply.Runner
	Talosctl string // the command, of the version that is installed
	Node     string // the node's name
	Address  string // and its address
	Endpoint string // the machine whose Talos is asked, for it; itself without one
	Image    string // which gVisor starts, to see that it does
	Vars     string // where the boot loader's variables are mounted
	sandbox  bool   // gVisor started a pod
}

// loader is systemd's namespace of EFI variables.
const loader = "-4a67b082-0a4c-41cf-b6c7-440b29bb8c4f"

// Mount mounts the EFI variables at Vars, for reading.
func (t *Talos) Mount() error {
	if err := os.MkdirAll(t.Vars, 0o755); err != nil {
		return err
	}
	if err := syscall.Mount("efivarfs", t.Vars, "efivarfs", syscall.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("the EFI variables cannot be mounted: %w", err)
	}
	return nil
}

// variable reads one of the boot loader's variables; "" if it is not set.
func (t *Talos) variable(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(t.Vars, name+loader))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return decode(data)
}

// decode reads a variable's file: four bytes of attributes, then UTF-16.
func decode(data []byte) (string, error) {
	if len(data) < 4 || len(data)%2 != 0 {
		return "", fmt.Errorf("an EFI variable of %d bytes", len(data))
	}
	var u []uint16
	for i := 4; i < len(data); i += 2 {
		u = append(u, binary.LittleEndian.Uint16(data[i:]))
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00"), nil
}

func encode(value string) []byte {
	// Kept without power, and seen by the boot loader and by the system.
	data := binary.LittleEndian.AppendUint32(nil, 7)
	for _, c := range append(utf16.Encode([]rune(value)), 0) {
		data = binary.LittleEndian.AppendUint16(data, c)
	}
	return data
}

// set writes a variable, or removes it when value is "". As Talos does, the
// variables are writable only for that moment, for the whole machine.
func (t *Talos) set(name, value string) (err error) {
	if err := syscall.Mount("efivarfs", t.Vars, "efivarfs", syscall.MS_REMOUNT, ""); err != nil {
		return fmt.Errorf("the EFI variables cannot be made writable: %w", err)
	}
	defer func() {
		if e := syscall.Mount("efivarfs", t.Vars, "efivarfs", syscall.MS_REMOUNT|syscall.MS_RDONLY, ""); err == nil {
			err = e
		}
	}()
	file := filepath.Join(t.Vars, name+loader)
	if err := mutable(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if value == "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(encode(value)) // in one piece, or the firmware refuses it
	return errors.Join(err, f.Close())
}

// mutable takes the flag from file that keeps `rm -rf` from breaking a
// machine's firmware (Linux, Documentation/filesystems/efivarfs.rst).
func mutable(file string) error {
	const getFlags, setFlags, immutable = 0x80086601, 0x40086602, 0x10
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var flags uint64
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), getFlags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	flags &^= immutable
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), setFlags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	return nil
}

func (t *Talos) Booted() (string, error)       { return t.variable("LoaderEntrySelected") }
func (t *Talos) Default() (string, error)      { return t.variable("LoaderEntryDefault") }
func (t *Talos) Once() (string, error)         { return t.variable("LoaderEntryOneShot") }
func (t *Talos) SetDefault(entry string) error { return t.set("LoaderEntryDefault", entry) }
func (t *Talos) SetOnce(entry string) error    { return t.set("LoaderEntryOneShot", entry) }

func (t *Talos) BootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func (t *Talos) RestartsAfterPanic() (bool, error) {
	data, err := os.ReadFile("/proc/cmdline")
	return restartsAfterPanic(string(data)), err
}

// Lacks looks for ZFS, which holds everybody's data: an image without that
// extension starts well, and nothing of Garrison runs on it.
func (t *Talos) Lacks() error {
	data, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return nil // not known
	}
	if !slices.Contains(strings.Fields(string(data)), "zfs") {
		return errors.New("it has no ZFS, which holds all data")
	}
	return nil
}

func restartsAfterPanic(cmdline string) bool {
	ok := false
	for _, a := range strings.Fields(cmdline) {
		if v, is := strings.CutPrefix(a, "panic="); is {
			ok = v != "0" // the last one counts
		}
	}
	return ok
}

func (t *Talos) talosctl(ctx context.Context, args ...string) error {
	at := t.Endpoint
	if at == "" {
		at = t.Address
	}
	_, err := t.Run(ctx, nil, nil, t.Talosctl, append([]string{"--nodes", t.Address, "--endpoints", at}, args...)...)
	return err
}

// Install has Talos's own installer put the version on the disk; without a
// schematic it takes the one the machine has.
func (t *Talos) Install(ctx context.Context, version, schematic string) error {
	args := []string{"upgrade", "--talos-version", version, "--no-reboot", "--timeout", "20m"}
	if schematic != "" {
		args = append(args, "--schematic-id", schematic)
	}
	return t.talosctl(ctx, args...)
}

// Restart restarts the machine through its firmware: Talos's usual way
// starts the next kernel from the running one, past the boot loader.
func (t *Talos) Restart(ctx context.Context) error {
	var err error
	for range 6 {
		if err = t.talosctl(ctx, "reboot", "--mode", "powercycle", "--wait=false"); err == nil {
			// It takes this process with it.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Minute):
				return errors.New("the machine was told to restart, and did not")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
	// Talos does not answer, on a version that is no good. The kernel does.
	for _, c := range []string{"s", "u", "b"} {
		if werr := os.WriteFile("/proc/sysrq-trigger", []byte(c), 0o200); werr != nil {
			return errors.Join(err, werr)
		}
		time.Sleep(2 * time.Second)
	}
	return err
}

// workloads is what `kubectl get --output json` says of nodes and workloads.
type workloads struct {
	Items []struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace  string `json:"namespace"`
			Name       string `json:"name"`
			Generation int64  `json:"generation"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int `json:"replicas"`
		} `json:"spec"`
		Status struct {
			Observed   int64 `json:"observedGeneration"`
			Ready      int   `json:"readyReplicas"`
			Desired    int   `json:"desiredNumberScheduled"` // a DaemonSet's
			DaemonsUp  int   `json:"numberReady"`
			Conditions []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
		} `json:"status"`
	} `json:"items"`
}

// states are the workloads that should run, by <namespace>/<kind>/<name>,
// and whether they do; a node's is whether it is ready.
func states(data []byte) (map[string]bool, error) {
	var w workloads
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, i := range w.Items {
		name := i.Metadata.Namespace + "/" + i.Kind + "/" + i.Metadata.Name
		current := i.Status.Observed >= i.Metadata.Generation
		switch i.Kind {
		case "Node":
			for _, c := range i.Status.Conditions {
				if c.Type == "Ready" {
					out[name] = c.Status == "True"
				}
			}
		case "DaemonSet":
			if i.Status.Desired > 0 {
				out[name] = current && i.Status.DaemonsUp >= i.Status.Desired
			}
		default:
			want := 1
			if i.Spec.Replicas != nil {
				want = *i.Spec.Replicas
			}
			if want > 0 {
				out[name] = current && i.Status.Ready >= want
			}
		}
	}
	return out, nil
}

func (t *Talos) look(ctx context.Context) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := t.Run(ctx, nil, nil, "kubectl", "get", "deployments,statefulsets,daemonsets", "--all-namespaces", "--output", "json")
	if err != nil {
		return nil, fmt.Errorf("Kubernetes does not answer: %w", err)
	}
	all, err := states(out)
	if err != nil {
		return nil, err
	}
	node, err := t.Run(ctx, nil, nil, "kubectl", "get", "nodes", "--field-selector", "metadata.name="+t.Node, "--output", "json")
	if err != nil {
		return nil, fmt.Errorf("Kubernetes does not answer: %w", err)
	}
	n, err := states(node)
	if err != nil {
		return nil, err
	}
	if !n["/Node/"+t.Node] {
		return nil, fmt.Errorf("the node %s is not ready", t.Node)
	}
	return all, nil
}

// Runs lists what runs, and refuses while something of the platform does
// not: after the update nobody could tell what broke it.
func (t *Talos) Runs(ctx context.Context) ([]string, error) {
	all, err := t.look(ctx)
	if err != nil {
		return nil, err
	}
	var ran, not []string
	for name, ok := range all {
		if ok {
			ran = append(ran, name)
		} else if strings.HasPrefix(name, system.Namespace+"/") {
			not = append(not, name)
		}
	}
	slices.Sort(ran)
	if len(not) > 0 {
		slices.Sort(not)
		return nil, fmt.Errorf("not all of the platform runs as it is: %s", strings.Join(not, ", "))
	}
	return ran, nil
}

func (t *Talos) Healthy(ctx context.Context, ran []string) error {
	all, err := t.look(ctx)
	if err != nil {
		return err
	}
	var not []string
	for _, name := range ran {
		// One that is gone was removed meanwhile, or is meant not to run.
		if ok, there := all[name]; there && !ok {
			not = append(not, name)
		}
	}
	if len(not) > 0 {
		return fmt.Errorf("what ran before does not run: %s", strings.Join(not, ", "))
	}
	if t.sandbox {
		return nil
	}
	if err := t.startSandbox(ctx); err != nil {
		return fmt.Errorf("gVisor, which the agents' sandboxes need, starts no pod: %w", err)
	}
	t.sandbox = true
	return nil
}

// startSandbox runs a pod under gVisor that ends at once.
func (t *Talos) startSandbox(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	const name = "gvisor-check"
	remove := func(ctx context.Context) error {
		_, err := t.Run(ctx, nil, nil, "kubectl", "delete", "pod", name, "--namespace", Namespace, "--ignore-not-found", "--grace-period", "1")
		return err
	}
	if err := remove(ctx); err != nil {
		return err
	}
	pod, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": name, "namespace": Namespace},
		"spec": map[string]any{"runtimeClassName": "gvisor", "nodeName": t.Node, "restartPolicy": "Never", "automountServiceAccountToken": false,
			"imagePullSecrets": []map[string]string{{"name": PullSecret}},
			"containers":       []map[string]any{{"name": "check", "image": t.Image, "command": []string{"/bin/true"}}}},
	})
	if err != nil {
		return err
	}
	if _, err := t.Run(ctx, nil, pod, "kubectl", "create", "--filename", "-"); err != nil {
		return err
	}
	defer remove(context.WithoutCancel(ctx))
	for {
		out, err := t.Run(ctx, nil, nil, "kubectl", "get", "pod", name, "--namespace", Namespace, "--output", "jsonpath={.status.phase}")
		switch phase := string(bytes.TrimSpace(out)); {
		case err != nil:
			return err
		case phase == "Succeeded":
			return nil
		case phase == "Failed":
			return errors.New("it failed")
		}
		select {
		case <-ctx.Done():
			return errors.New("it did not run within 2 minutes")
		case <-time.After(2 * time.Second):
		}
	}
}
