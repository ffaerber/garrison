// Package machineos updates the system of a machine that runs Talos
// (docs/talos.md, "Updating Talos"), in a way that a version which does not
// start, or on which Garrison does not run, is left again by itself.
//
// Talos makes a new version the boot loader's default as it installs it, so
// one that never starts is started again and again. Here the version before
// stays the default, and the new one is entered as what systemd-boot starts
// once: any end of it, a kernel's panic, a power loss or somebody's hand on
// the reset button, leads back. Only once everything that ran before runs
// on it does the new version become the default.
package machineos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"time"

	"garrison/control-plane/internal/durable"
)

// The phases of an update.
const (
	Asked      = "asked"      // the deployer wants it; nothing is done yet
	Installing = "installing" // the new version goes onto the disk
	Trying     = "trying"     // it is started once, and watched
	Back       = "back"       // it is no good: the one before is started
	Done       = "done"
	Failed     = "failed" // the version before runs; Why says what was wrong
)

// Update is one update of the machine's system, and how far it is. It is
// kept in a file on the machine's own disk, as neither the pool nor
// Kubernetes may be there when it is needed.
type Update struct {
	Commit    string `json:"commit"` // of garrison/config, which asks for it
	Machine   string `json:"machine"`
	From      string `json:"from"`
	To        string `json:"to"`
	Schematic string `json:"schematic,omitempty"` // of the image; empty: as it is
	Phase     string `json:"phase"`
	Why       string `json:"why,omitempty"`
	// Old and New are the boot loader's entries of the two versions.
	Old string `json:"old,omitempty"`
	New string `json:"new,omitempty"`
	// Boot is the kernel's ID of the start in which the restart was asked
	// for, Tries how often the phase was begun.
	Boot  string `json:"boot,omitempty"`
	Tries int    `json:"tries,omitempty"`
	// Ran are the workloads that ran before, <namespace>/<kind>/<name>.
	Ran   []string  `json:"ran,omitempty"`
	Began time.Time `json:"began,omitzero"`
	Ended time.Time `json:"ended,omitzero"`
}

// Over tells whether nothing more happens to it.
func (u Update) Over() bool { return u.Phase == Done || u.Phase == Failed }

// Names are the two versions in words, told apart where only the image is
// another.
func (u Update) Names() (from, to string) {
	if u.From == u.To {
		return "the image of " + u.From + " it had", "the other image of " + u.To
	}
	return u.From, u.To
}

// Read reads the last update from file; one without a Phase if there was
// none.
func Read(file string) (Update, error) {
	var u Update
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return u, nil
	}
	if err != nil {
		return u, err
	}
	return u, json.Unmarshal(data, &u)
}

// Write writes u to file, through to the disk: a restart follows.
func Write(file string, u Update) error {
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return durable.Write(file, data, 0o644)
}

// Machine is what the updater does to the machine (talos.go).
type Machine interface {
	// Booted is the boot loader's entry that runs, "" if the machine was
	// not started by systemd-boot; Default the one it starts unless told
	// otherwise; Once what it starts next, one time, "" if nothing is set.
	Booted() (string, error)
	Default() (string, error)
	Once() (string, error)
	SetDefault(entry string) error
	SetOnce(entry string) error // "": nothing any more
	// BootID differs between any two starts of the machine.
	BootID() (string, error)
	// RestartsAfterPanic tells whether a kernel that dies restarts the
	// machine, in place of halting it for good.
	RestartsAfterPanic() (bool, error)
	// Install puts the version on the disk and makes it the default.
	Install(ctx context.Context, version, schematic string) error
	// Restart restarts the machine through its firmware, so that the boot
	// loader chooses.
	Restart(ctx context.Context) error
	// Runs lists the workloads that run; NotReady is an error naming the
	// platform's that do not.
	Runs(ctx context.Context) (ran []string, err error)
	// Healthy is nil when the node is ready, all of ran runs and gVisor
	// starts a pod.
	Healthy(ctx context.Context, ran []string) error
	// Lacks is an error naming what Garrison cannot do without and this
	// version of the system does not have, which no waiting brings.
	Lacks() error
}

// Updater carries an update out. It is started again after each restart of
// the machine, and goes on from the file.
type Updater struct {
	File    string
	Machine Machine
	// Settles is how long everything must run on the new version, without a
	// break, GivesUp how long it may take until it does.
	Settles, GivesUp, Every time.Duration
	// Loads is how long the system may take to load what Lacks asks for.
	Loads time.Duration
}

const maxTries = 4

// Run goes on with the update in the file, until it is over or the machine
// restarts.
func (u *Updater) Run(ctx context.Context) error {
	s, err := Read(u.File)
	if err != nil {
		return err
	}
	if s.Phase == "" || s.Over() {
		return nil
	}
	booted, err := u.Machine.Booted()
	if err != nil {
		return fmt.Errorf("the boot loader's entry: %w", err)
	}
	switch s.Phase {
	case Asked:
		if err := u.check(ctx, &s, booted); err != nil {
			return u.fail(s, "it was not begun: "+err.Error())
		}
		s.Phase, s.Old, s.Tries = Installing, u.name(booted), 0
		if err := Write(u.File, s); err != nil {
			return err
		}
		return u.install(ctx, s)
	case Installing:
		if same(booted, s.Old) {
			return u.install(ctx, s)
		}
		// The machine went off between the installation and the entry for
		// one time, and started the new version: it is on trial all the same.
		s.Phase, s.New, s.Tries = Trying, u.name(booted), 0
		if err := u.Machine.SetDefault(s.Old); err != nil {
			return err
		}
		return u.try(ctx, s)
	case Trying:
		if same(booted, s.New) {
			return u.try(ctx, s)
		}
		if boot, err := u.Machine.BootID(); err != nil {
			return err
		} else if boot == s.Boot {
			return u.once(ctx, s) // the restart did not happen yet
		}
		from, to := s.Names()
		return u.fail(s, fmt.Sprintf("%s did not start, or did not stay up: the machine went back to %s by itself", to, from))
	case Back:
		if same(booted, s.New) {
			return u.restart(ctx, s)
		}
		return u.fail(s, s.Why)
	}
	return fmt.Errorf("the update's phase %q is not known", s.Phase)
}

// check looks, before anything is changed, whether the way back is there and
// what runs now.
func (u *Updater) check(ctx context.Context, s *Update, booted string) error {
	if booted == "" {
		return errors.New("the machine was not started by systemd-boot (UEFI), without which there is no way back from a bad version")
	}
	ok, err := u.Machine.RestartsAfterPanic()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("this machine's image halts when its kernel dies, so nothing would bring it back: its kernel needs the argument panic=10 (installer/talos/install.sh)")
	}
	ran, err := u.Machine.Runs(ctx)
	if err != nil {
		return err
	}
	if err := u.Machine.Healthy(ctx, ran); err != nil {
		return err
	}
	s.Ran = ran
	return nil
}

func (u *Updater) install(ctx context.Context, s Update) error {
	if s.Tries++; s.Tries > maxTries {
		return u.fail(s, "the new version could not be installed; see the job's log")
	}
	if err := Write(u.File, s); err != nil {
		return err
	}
	log.Printf("installing %s; %s stays the default", s.To, s.Old)
	err := u.Machine.Install(ctx, s.To, s.Schematic)
	next, derr := u.Machine.Default()
	if derr != nil {
		return derr
	}
	// Whatever became of it, the version that runs is the default again.
	if !same(next, s.Old) {
		if derr := u.Machine.SetDefault(s.Old); derr != nil {
			return derr
		}
	}
	if err != nil {
		return u.fail(s, "the new version could not be installed: "+err.Error())
	}
	if next == "" || same(next, s.Old) {
		return u.fail(s, "Talos's installer entered no new version in the boot loader")
	}
	s.Phase, s.New, s.Tries = Trying, next, 0
	return u.once(ctx, s)
}

// once has the boot loader start the new version one time, and restarts.
func (u *Updater) once(ctx context.Context, s Update) error {
	if err := u.Machine.SetOnce(s.New); err != nil {
		return u.fail(s, "the new version could not be entered for one start: "+err.Error())
	}
	def, err := u.Machine.Default()
	if err != nil {
		return err
	}
	once, err := u.Machine.Once()
	if err != nil {
		return err
	}
	if !same(def, s.Old) || !same(once, s.New) {
		return u.fail(s, fmt.Sprintf("the boot loader did not keep its entries: default %q, once %q", def, once))
	}
	return u.restart(ctx, s)
}

func (u *Updater) restart(ctx context.Context, s Update) error {
	if s.Tries++; s.Tries > maxTries {
		return u.fail(s, "the machine does not restart when it is told to")
	}
	var err error
	if s.Boot, err = u.Machine.BootID(); err != nil {
		return err
	}
	if err := Write(u.File, s); err != nil {
		return err
	}
	log.Printf("restarting: %s", s.Phase)
	return u.Machine.Restart(ctx)
}

// try watches the new version. It becomes the default once all runs for a
// while; else the machine restarts, which leads back.
func (u *Updater) try(ctx context.Context, s Update) error {
	if s.Boot != "" {
		// The first look at it after the restart.
		s.Boot, s.Tries = "", 0
	}
	s.Tries++
	if err := Write(u.File, s); err != nil {
		return err
	}
	log.Printf("%s runs, on trial: it stays once everything has run for %s", s.To, u.Settles)
	var well time.Time
	last := errors.New("it was not looked at")
	began := time.Now()
	from, to := s.Names()
	for s.Tries <= maxTries {
		now := time.Now()
		if err := u.Machine.Healthy(ctx, s.Ran); err != nil {
			if last == nil || last.Error() != err.Error() {
				log.Printf("not yet: %v", err)
			}
			last, well = err, time.Time{}
		} else {
			if last, well = nil, first(well, now); now.Sub(well) >= u.Settles {
				return u.keep(s)
			}
		}
		if err := u.Machine.Lacks(); err != nil && now.Sub(began) > u.Loads {
			return u.back(ctx, s, fmt.Sprintf("%s started, but %v. The machine went back to %s", to, err, from))
		}
		if now.Sub(began) > u.GivesUp {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(u.Every):
		}
	}
	if last == nil {
		last = errors.New("what ran did not stay up")
	}
	return u.back(ctx, s, fmt.Sprintf("%s started, but not everything ran on it within %d minutes: %v. The machine went back to %s", to, int(u.GivesUp.Minutes()), last, from))
}

// back leaves the version on trial, as the one before is still the default.
func (u *Updater) back(ctx context.Context, s Update, why string) error {
	log.Printf("%s", why)
	s.Phase, s.Tries, s.Why = Back, 0, why
	return u.restart(ctx, s)
}

func (u *Updater) keep(s Update) error {
	if err := u.Machine.SetDefault(s.New); err != nil {
		return err
	}
	if def, err := u.Machine.Default(); err != nil {
		return err
	} else if !same(def, s.New) {
		return fmt.Errorf("the boot loader did not keep %s as its default", s.New)
	}
	log.Printf("%s is the machine's version now", s.To)
	s.Phase, s.Why, s.Ended = Done, "", time.Now().UTC()
	return Write(u.File, s)
}

func (u *Updater) fail(s Update, why string) error {
	log.Printf("%s", why)
	// Nothing may start it at some later restart, when nobody watches.
	if once, err := u.Machine.Once(); err == nil && once != "" {
		if err := u.Machine.SetOnce(""); err != nil {
			return err
		}
	}
	s.Phase, s.Why, s.Ended = Failed, why, time.Now().UTC()
	return Write(u.File, s)
}

// name is entry as the installer wrote it: the boot loader tells the one it
// started in lower case.
func (u *Updater) name(entry string) string {
	if def, err := u.Machine.Default(); err == nil && same(def, entry) {
		return def
	}
	return entry
}

func same(a, b string) bool { return strings.EqualFold(a, b) }

func first(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	return a
}
