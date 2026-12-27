// Package installpage is the page of Garrison's install image
// (installer/image): it runs on the machine itself, first from the image,
// where it asks which disks, name and domain, and after the restart from the
// machine's disk, where it installs the platform and hands over the keys.
// What it does to the machine is the installer's, installer/talos/install.sh.
package installpage

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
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
	Certificate
	// Join has the machine join a Garrison that runs, whose main machine's
	// Keys these are (JoinKeys); it needs no domain, email, time zone or
	// certificate then.
	Join bool
	Keys map[string][]byte
}

// joinFiles are what joining needs of the main machine's keys.
var joinFiles = []string{"talosconfig", "machine.yaml"}

// JoinKeys reads from the zip a main machine's page gave to download what
// joining needs.
func JoinKeys(content []byte) (map[string][]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, errors.New("the keys: this is not the zip file the main machine gave to download")
	}
	keys := map[string][]byte{}
	for _, name := range joinFiles {
		for _, f := range z.File {
			if path.Base(f.Name) != name {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("the keys: %s cannot be read", name)
			}
			b, err := io.ReadAll(io.LimitReader(r, 1<<20))
			_ = r.Close()
			if err != nil {
				return nil, fmt.Errorf("the keys: %s cannot be read", name)
			}
			keys[name] = b
			break
		}
		if len(keys[name]) == 0 {
			return nil, fmt.Errorf("the keys: the file has no %s; choose the zip the main machine gave to download", name)
		}
	}
	return keys, nil
}

// Certificate is where Garrison's certificate comes from.
type Certificate struct {
	LetsEncrypt    bool   // else Garrison's own CA signs it
	DNSProvider    string // Let's Encrypt's challenge goes through it; its name as Traefik knows it
	DNSCredentials string // KEY=value lines, as Traefik names them
}

// CredentialsFile is beside the answers, which name it.
const CredentialsFile = "acme-dns.env"

var (
	nameOK     = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	domainOK   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	emailOK    = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	providerOK = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	variableOK = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	timezoneOK = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)
)

// Check says what is wrong with the answers, for the disks the machine has.
// The installer's shell reads them, so each may hold only what its kind does.
func (a Answers) Check(disks []Disk) error {
	var why []error
	if !nameOK.MatchString(a.Name) {
		why = append(why, errors.New("the machine's name: lowercase letters, digits and hyphens, starting with a letter"))
	}
	if a.Join {
		if len(a.Keys) == 0 {
			why = append(why, errors.New("the main machine's keys: choose the zip file it gave to download"))
		}
	} else if err := a.checkNew(); err != nil {
		why = append(why, err)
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

// checkNew says what is wrong with what only a new Garrison is asked.
func (a Answers) checkNew() error {
	var why []error
	if !domainOK.MatchString(a.Domain) || len(a.Domain) > 200 {
		why = append(why, errors.New("the domain: like home.example, in lowercase"))
	}
	if !emailOK.MatchString(a.Email) {
		why = append(why, errors.New("the email: like you@home.example"))
	}
	if !timezoneOK.MatchString(a.Timezone) {
		why = append(why, errors.New("the time zone: like Europe/Berlin"))
	}
	if err := a.Certificate.Check(); err != nil {
		why = append(why, err)
	}
	return errors.Join(why...)
}

// File is the answers as install.sh reads them, after the image's own.
func (a Answers) File(defaults string) string {
	if defaults != "" && !strings.HasSuffix(defaults, "\n") {
		defaults += "\n"
	}
	return defaults + fmt.Sprintf("DOMAIN=%s\nADMIN_EMAIL=%s\nTIMEZONE=%s\nMACHINE_NAME=%s\n", a.Domain, a.Email, a.Timezone, a.Name) + a.Certificate.lines()
}

// lines are the answers about the certificate.
func (c Certificate) lines() string {
	if !c.LetsEncrypt {
		return "TLS_MODE=selfsigned\n"
	}
	return fmt.Sprintf("TLS_MODE=letsencrypt\nACME_DNS_PROVIDER=%s\nACME_DNS_ENV=%s\n", c.DNSProvider, CredentialsFile)
}

// Change is the answers in file with this certificate instead: of a key given
// twice, the installer's shell takes the last.
func (c Certificate) Change(file string) string {
	if file != "" && !strings.HasSuffix(file, "\n") {
		file += "\n"
	}
	return file + c.lines()
}

// ReadCertificate is the certificate the answers in file name, without the
// credentials.
func ReadCertificate(file string) Certificate {
	var c Certificate
	for _, line := range strings.Split(file, "\n") {
		switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
		case "TLS_MODE":
			c.LetsEncrypt = value == "letsencrypt"
		case "ACME_DNS_PROVIDER":
			c.DNSProvider = value
		}
	}
	if !c.LetsEncrypt {
		c.DNSProvider = ""
	}
	return c
}

// Check says what is wrong with it. An error never repeats a value: it may be
// a password.
func (c Certificate) Check() error {
	if !c.LetsEncrypt {
		return nil
	}
	var why []error
	if !providerOK.MatchString(c.DNSProvider) {
		why = append(why, errors.New("the DNS provider: its code in Traefik's list, like namecheap or cloudflare"))
	}
	_, err := c.Credentials()
	return errors.Join(append(why, err)...)
}

// Credentials is the file of the DNS provider's credentials: the lines typed,
// without what a shell's file has around them.
func (c Certificate) Credentials() (string, error) {
	var out strings.Builder
	for i, line := range strings.Split(strings.ReplaceAll(c.DNSCredentials, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, _ := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if n := len(value); n > 1 && value[0] == value[n-1] && (value[0] == '"' || value[0] == '\'') {
			value = value[1 : n-1]
		}
		if !variableOK.MatchString(key) || value == "" {
			return "", fmt.Errorf("the DNS provider's credentials, line %d: like NAMECHEAP_API_KEY=value", i+1)
		}
		out.WriteString(key + "=" + value + "\n")
	}
	if out.Len() == 0 {
		return "", errors.New("the DNS provider's credentials: a line for each, like NAMECHEAP_API_KEY=value")
	}
	return out.String(), nil
}
