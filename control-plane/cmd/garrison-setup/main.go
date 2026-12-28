// Command garrison-setup is the page of Garrison's install image, a service of
// Talos's on the machine itself (installer/image): `garrison-setup image`
// from the USB stick, `garrison-setup disk` after the restart, with what the
// first part left in Talos's configuration (/config).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"garrison/control-plane/internal/installpage"
)

const (
	payload  = "/garrison"      // this checkout, as the image brings it
	work     = "/work"          // the installer's files, in memory
	config   = "/config"        // what the first part left, once installed
	listen   = ":8443"          // the page
	registry = "127.0.0.1:5011" // Talos's installer, for the machine itself
)

func main() {
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	what := ""
	if len(os.Args) == 2 {
		what = os.Args[1]
	}
	var err error
	switch what {
	case "image":
		err = fromImage(ctx)
	case "disk":
		err = fromDisk(ctx)
	default:
		err = fmt.Errorf("usage: garrison-setup image|disk")
	}
	if err != nil && ctx.Err() == nil {
		log.Fatal("garrison-setup: ", err)
	}
}

// installed says whether Talos started from the machine's disk.
func installed() bool {
	b, _ := os.ReadFile("/proc/cmdline")
	return strings.Contains(string(b), "talos.boot.partuuid=")
}

// setting is a file of the image's, without its newline; empty without one.
func setting(name string) string {
	b, _ := os.ReadFile(filepath.Join(payload, "image", name))
	return strings.TrimSpace(string(b))
}

// addresses are the machine's, for its screen.
func addresses() []string {
	var out []string
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// screen is one of the machine's text screens (Alt+F3), which Talos leaves
// alone. The code is shown only there: Talos's log can be read by anyone on
// the network until the machine has its configuration.
const screen = "/dev/tty3"

// announce shows where the page is, and the code, on the machine's screen. It
// brings that screen to the front in its first minute, as Talos's own takes
// it while the machine starts; later, whoever is there may look at another.
func announce(ctx context.Context, s installpage.State) {
	shown := ""
	for i := 0; ; i++ {
		text := "\r\n\r\n   GARRISON\r\n\r\n   Install it from a browser on this network:\r\n\r\n"
		at := addresses()
		for _, a := range at {
			text += fmt.Sprintf("       https://%s%s\r\n", a, listen)
		}
		if len(at) == 0 {
			text += "       (waiting for an address: is the network cable in?)\r\n"
		}
		text += fmt.Sprintf("\r\n   Code:  %s\r\n\r\n   The browser warns once, as this machine made the page's certificate itself.\r\n   Its SHA-256 fingerprint:\r\n\r\n       %s\r\n       %s\r\n\r\n   Nothing is written to a disk before you say so there.\r\n",
			s.Code, s.Fingerprint()[:48], s.Fingerprint()[48:])
		if err := show(text, text != shown, i < 12); err != nil {
			log.Print("the machine's screen: ", err)
		} else {
			shown = text
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// show writes text to the screen, if it is to, and brings it to the front.
func show(text string, write, front bool) error {
	f, err := os.OpenFile(screen, os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if write {
		// Clear, and no cursor.
		if _, err := f.WriteString("\x1b[2J\x1b[H\x1b[?25l" + text); err != nil {
			return err
		}
	}
	if front {
		const vtActivate = 0x5606 // linux/vt.h
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), vtActivate, 3); errno != 0 {
			return errno
		}
	}
	return nil
}

func talosctl(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "talosctl", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	return out, err
}

func disks(ctx context.Context) ([]installpage.Disk, error) {
	at := []string{"--insecure", "--nodes", "127.0.0.1", "--endpoints", "127.0.0.1", "--output", "json"}
	d, err := talosctl(ctx, append([]string{"get", "disks"}, at...)...)
	if err != nil {
		return nil, err
	}
	v, err := talosctl(ctx, append([]string{"get", "discoveredvolumes"}, at...)...)
	if err != nil {
		return nil, err
	}
	return installpage.ReadDisks(bytes.NewReader(d), bytes.NewReader(v))
}

// machine is this one's disks.
var machine = installpage.Machine{Block: "/sys/class/block", Dev: "/dev"}

// wipe makes the disks a person chose empty.
func wipe(ctx context.Context, out io.Writer, ids ...string) error {
	all, err := disks(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		for _, d := range all {
			if d.ID == id && len(d.Holds) > 0 {
				_, _ = fmt.Fprintf(out, "==> Erasing %s (%s)\n", d.ID, d.Dev)
				if err := machine.Wipe(d.Dev); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// restart restarts the machine at once, without writing anything more: what
// is mounted from a wiped disk must not come back.
func restart() error {
	return os.WriteFile("/host/sysrq-trigger", []byte("b"), 0o200)
}

func write(name string, content []byte) error {
	path := filepath.Join(work, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o600)
}

// writeCredentials puts the DNS provider's credentials beside the answers.
func writeCredentials(c installpage.Certificate) error {
	text, err := c.Credentials()
	if err != nil {
		return err
	}
	return write(installpage.CredentialsFile, []byte(text))
}

// installer runs installer/talos/install.sh, with the image's tools and files.
func installer(ctx context.Context, out io.Writer, part, address, name string, more ...string) error {
	args := append([]string{payload + "/installer/talos/install.sh", "--answers", work + "/answers.env", "--node", address, "--name", name, "--work", work}, more...)
	return installpage.Run(ctx, []string{"IMAGE_PART=" + part, "HOME=" + work, "INSTALL_IMAGE=" + registry + "/garrison/installer:" + setting("version"),
		"SCHEMATIC_ID=" + setting("schematic")}, out, "bash", args...)
}

// fromImage asks, and installs Talos on the disk.
func fromImage(ctx context.Context) error {
	if installed() {
		return nil // the machine's disk has this service too: done
	}
	if err := os.Chmod(work, 0o700); err != nil {
		return err
	}
	state, err := installpage.NewState(setting("code"))
	if err != nil {
		return err
	}
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := write("page.json", b); err != nil {
		return err
	}
	go func() { log.Print(http.ListenAndServe(registry, installpage.Registry("/installer"))) }()
	go announce(ctx, state)
	defaults := setting("defaults.env")
	s := &installpage.Server{State: state, Defaults: defaults, Disks: disks, Systems: machine.Systems()}
	s.Clear = func() error {
		for _, d := range s.Systems {
			if err := machine.Wipe(d.Dev); err != nil {
				return err
			}
		}
		return restart()
	}
	s.Install = func(ctx context.Context, a installpage.Answers, address string, out io.Writer) error {
		if a.Join {
			return join(ctx, a, address, out)
		}
		if err := write("answers.env", []byte(a.File(defaults))); err != nil {
			return err
		}
		if a.LetsEncrypt {
			if err := writeCredentials(a.Certificate); err != nil {
				return err
			}
		}
		if err := wipe(ctx, out, a.SystemDisk, a.PoolDisk); err != nil {
			return err
		}
		args := []string{"--system-disk", a.SystemDisk}
		if a.PoolDisk != "" {
			args = append(args, "--pool-disk", a.PoolDisk)
		}
		return installer(ctx, out, "machine", address, a.Name, args...)
	}
	return s.Serve(ctx, listen)
}

// join has the machine join a Garrison that runs. Nothing of the setup is on
// it afterwards. The main machine is asked before a disk is touched: the
// installer runs twice, as its configuration is made only then.
func join(ctx context.Context, a installpage.Answers, address string, out io.Writer) error {
	for name, content := range a.Keys {
		if err := write("join/"+name, content); err != nil {
			return err
		}
	}
	defer os.RemoveAll(filepath.Join(work, "join"))
	args := []string{"--join", work + "/join", "--system-disk", a.SystemDisk}
	if a.PoolDisk != "" {
		args = append(args, "--pool-disk", a.PoolDisk)
	}
	if err := installer(ctx, out, "check", address, a.Name, args...); err != nil {
		return err
	}
	if err := wipe(ctx, out, a.SystemDisk, a.PoolDisk); err != nil {
		return err
	}
	return installer(ctx, out, "machine", address, a.Name, args...)
}

// fromDisk installs the platform, and hands over the keys.
func fromDisk(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(config, "page.json")); os.IsNotExist(err) {
		log.Print("garrison-setup: nothing to set up")
		return nil // the setup is done, at every start from then on
	}
	files, err := installpage.ReadDir(config, "page.json", "machine.json", "answers.env", "talosconfig", "ca.key", "ca.crt")
	if err != nil {
		return err
	}
	if err := os.Chmod(work, 0o700); err != nil {
		return err
	}
	var state installpage.State
	var m struct{ Name, Address, Domain, SystemDisk, PoolDisk string }
	if err := json.Unmarshal(files["page.json"], &state); err != nil {
		return err
	}
	if err := json.Unmarshal(files["machine.json"], &m); err != nil {
		return err
	}
	for from, to := range map[string]string{"answers.env": "answers.env", "talosconfig": "talosconfig", "ca.key": "ca/ca.key", "ca.crt": "ca/ca.crt"} {
		if err := write(to, files[from]); err != nil {
			return err
		}
	}
	// The certificate chosen, for the page to correct: as the answers say.
	chosen := installpage.ReadCertificate(string(files["answers.env"]))
	if chosen.LetsEncrypt {
		b, err := os.ReadFile(filepath.Join(config, installpage.CredentialsFile))
		if err != nil {
			return err
		}
		chosen.DNSCredentials = string(b)
	}
	args := []string{"--system-disk", m.SystemDisk}
	if m.PoolDisk != "" {
		args = append(args, "--pool-disk", m.PoolDisk)
	}
	s := &installpage.Server{State: state, Installed: true, Name: m.Name, Domain: m.Domain, Certificate: chosen,
		Disks: func(context.Context) ([]installpage.Disk, error) { return nil, nil },
		Install: func(ctx context.Context, a installpage.Answers, _ string, out io.Writer) error {
			// The certificate may be another than the one chosen first.
			if err := write("answers.env", []byte(a.Certificate.Change(string(files["answers.env"])))); err != nil {
				return err
			}
			if err := os.Remove(filepath.Join(work, installpage.CredentialsFile)); err != nil && !os.IsNotExist(err) {
				return err
			}
			if a.LetsEncrypt {
				if err := writeCredentials(a.Certificate); err != nil {
					return err
				}
			}
			return installer(ctx, out, "platform", m.Address, m.Name, args...)
		},
		Keys: func(context.Context) (map[string][]byte, error) {
			names := []string{"talosconfig", "kubeconfig", "machine.yaml", "ca/ca.key", "ca/ca.crt", "recovery-key.txt", "setup-link", "answers.env"}
			if _, err := os.Stat(filepath.Join(work, installpage.CredentialsFile)); err == nil {
				names = append(names, installpage.CredentialsFile)
			}
			return installpage.ReadDir(work, names...)
		},
		Link: func() string {
			b, _ := os.ReadFile(filepath.Join(work, "setup-link"))
			return strings.TrimSpace(string(b))
		}}
	done := make(chan struct{})
	s.Finish = func(ctx context.Context) error {
		if err := installer(ctx, os.Stdout, "finish", m.Address, m.Name, args...); err != nil {
			return err
		}
		close(done)
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			log.Printf("GARRISON'S SETUP goes on at https://%s%s", m.Address, listen)
			time.Sleep(time.Minute)
		}
	}()
	go s.Work(ctx, installpage.Answers{Certificate: chosen}, m.Address)
	go func() {
		<-done
		cancel()
	}()
	return s.Serve(ctx, listen)
}
