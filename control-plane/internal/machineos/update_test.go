package machineos

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake is a machine with systemd-boot. Its versions are boot entries; bad
// ones do not start, sick ones start but nothing runs on them.
type fake struct {
	booted, def, once string
	boot              int
	down              bool // restarted: whoever ran on it is gone
	bad, sick, noZFS  bool // of the new version
	halts             bool
	installErr        error
	cutAfterInstall   bool // the power goes before the entries are set
	installs, starts  int
	deaf              bool // does not restart
}

const newEntry = "Talos-v1.15.1.efi"

var errGone = errors.New("the machine went off")

// start is what the firmware and the boot loader do.
func (f *fake) start() {
	f.boot++
	f.starts++
	next := f.def
	if f.once != "" {
		next, f.once = f.once, ""
	}
	if same(next, newEntry) && f.bad {
		f.start() // the kernel dies and restarts the machine
		return
	}
	f.booted = strings.ToLower(next)
}
func (f *fake) Booted() (string, error)           { return f.booted, nil }
func (f *fake) Default() (string, error)          { return f.def, nil }
func (f *fake) Once() (string, error)             { return f.once, nil }
func (f *fake) SetOnce(e string) error            { f.once = e; return nil }
func (f *fake) BootID() (string, error)           { return string(rune('a' + f.boot)), nil }
func (f *fake) RestartsAfterPanic() (bool, error) { return !f.halts, nil }
func (f *fake) Runs(context.Context) ([]string, error) {
	return []string{"garrison/Deployment/git"}, nil
}
func (f *fake) SetDefault(e string) error {
	if f.cutAfterInstall && f.def == newEntry {
		f.cutAfterInstall = false
		f.start()
		return errGone
	}
	f.def = e
	return nil
}
func (f *fake) Install(context.Context, string, string) error {
	f.installs++
	if f.installErr != nil {
		return f.installErr
	}
	f.def = newEntry
	return nil
}
func (f *fake) Restart(context.Context) error {
	if !f.deaf {
		f.start()
	}
	return errGone
}
func (f *fake) Lacks() error {
	if f.noZFS && same(f.booted, newEntry) {
		return errors.New("it has no ZFS")
	}
	return nil
}
func (f *fake) Healthy(_ context.Context, ran []string) error {
	if len(ran) != 1 {
		return errors.New("what ran is forgotten")
	}
	if (f.sick || f.noZFS) && same(f.booted, newEntry) {
		return errors.New("garrison/Deployment/git does not run")
	}
	return nil
}

// update runs an update to its end, the updater started anew each time.
func update(t *testing.T, f *fake) Update {
	t.Helper()
	f.booted, f.def = "talos-v1.15.0.efi", "Talos-v1.15.0.efi"
	u := &Updater{File: filepath.Join(t.TempDir(), "update.json"), Machine: f, Settles: 3 * time.Millisecond, GivesUp: 30 * time.Millisecond, Every: time.Millisecond}
	if err := Write(u.File, Update{From: "v1.15.0", To: "v1.15.1", Phase: Asked}); err != nil {
		t.Fatal(err)
	}
	for range 12 {
		if err := u.Run(t.Context()); err != nil && !errors.Is(err, errGone) {
			t.Fatal(err)
		}
		s, err := Read(u.File)
		if err != nil {
			t.Fatal(err)
		}
		if s.Over() {
			return s
		}
	}
	t.Fatal("the update does not end")
	return Update{}
}

func TestUpdate(t *testing.T) {
	const old = "talos-v1.15.0.efi"
	for _, c := range []struct {
		name  string
		f     fake
		phase string
		runs  string
		why   string
	}{
		{"a good version stays", fake{}, Done, newEntry, ""},
		{"one that does not start goes back", fake{bad: true}, Failed, old, "did not start"},
		{"one on which not all runs goes back", fake{sick: true}, Failed, old, "git does not run"},
		{"one without ZFS goes back at once", fake{noZFS: true}, Failed, old, "no ZFS"},
		{"one that cannot be installed changes nothing", fake{installErr: errors.New("no such image")}, Failed, old, "no such image"},
		{"the power goes after the installation", fake{cutAfterInstall: true}, Done, newEntry, ""},
		{"and the version is no good", fake{cutAfterInstall: true, sick: true}, Failed, old, "git does not run"},
		{"an image that halts for good is not updated", fake{halts: true}, Failed, old, "panic=10"},
		{"a machine that does not restart", fake{deaf: true}, Failed, old, "does not restart"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := update(t, &c.f)
			if s.Phase != c.phase || !strings.Contains(s.Why, c.why) || (c.why == "") != (s.Why == "") {
				t.Errorf("ended %s: %q", s.Phase, s.Why)
			}
			if !same(c.f.booted, c.runs) {
				t.Errorf("runs %s, want %s", c.f.booted, c.runs)
			}
			// What the next restart, whenever it is, starts.
			c.f.bad = false
			if c.f.start(); !same(c.f.booted, c.runs) {
				t.Errorf("the next restart starts %s, want %s", c.f.booted, c.runs)
			}
			if c.f.halts && c.f.installs > 0 {
				t.Error("something was installed")
			}
		})
	}
}

// Without UEFI there is no entry for one time: nothing is begun.
func TestUpdateNeedsTheBootLoader(t *testing.T) {
	f := &fake{}
	u := &Updater{File: filepath.Join(t.TempDir(), "update.json"), Machine: f}
	if err := Write(u.File, Update{Phase: Asked}); err != nil {
		t.Fatal(err)
	}
	if err := u.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, _ := Read(u.File); s.Phase != Failed || f.installs != 0 {
		t.Errorf("%+v, %d installed", s, f.installs)
	}
}
