// Package installpage is the page of Garrison's install image
// (installer/image): it runs on the machine itself, first from the image,
// where it asks which disks, name and domain, and after the restart from the
// machine's disk, where it installs the platform and hands over the keys.
// What it does to the machine is the installer's, installer/talos/install.sh.
package installpage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Answers is what a person fills in.
type Answers struct {
	Name       string // the machine's
	Domain     string
	Email      string // the first admin's
	Timezone   string
	SystemDisk string // an ID in /dev/disk/by-id
	PoolDisk   string // empty: the pool is on the system's disk
	Erase      string // "erase", once a disk holds something
}

var (
	nameOK     = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	domainOK   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	emailOK    = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	timezoneOK = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)
)

// Check says what is wrong with the answers, for the disks the machine has.
// The installer's shell reads them, so each may hold only what its kind does.
func (a Answers) Check(disks []Disk) error {
	var why []error
	if !nameOK.MatchString(a.Name) {
		why = append(why, errors.New("the machine's name: lowercase letters, digits and hyphens, starting with a letter"))
	}
	if !domainOK.MatchString(a.Domain) || len(a.Domain) > 200 {
		why = append(why, errors.New("the domain: like home.example, in lowercase"))
	}
	if !emailOK.MatchString(a.Email) {
		why = append(why, errors.New("the email: like you@home.example"))
	}
	if !timezoneOK.MatchString(a.Timezone) {
		why = append(why, errors.New("the time zone: like Europe/Berlin"))
	}
	holds := false
	find := func(what, id string) {
		for _, d := range disks {
			if d.ID == id {
				holds = holds || len(d.Holds) > 0
				return
			}
		}
		why = append(why, fmt.Errorf("choose the disk for %s", what))
	}
	find("the system", a.SystemDisk)
	if a.PoolDisk != "" {
		find("the data", a.PoolDisk)
		if a.PoolDisk == a.SystemDisk {
			why = append(why, errors.New("the data's disk is the system's: choose “the rest of the system's disk”, or another"))
		}
	}
	if holds && strings.TrimSpace(a.Erase) != "erase" {
		why = append(why, errors.New("a chosen disk holds something: type erase to lose it"))
	}
	return errors.Join(why...)
}

// File is the answers as install.sh reads them, after the image's own.
func (a Answers) File(defaults string) string {
	if defaults != "" && !strings.HasSuffix(defaults, "\n") {
		defaults += "\n"
	}
	return defaults + fmt.Sprintf("DOMAIN=%s\nADMIN_EMAIL=%s\nTIMEZONE=%s\n", a.Domain, a.Email, a.Timezone)
}
