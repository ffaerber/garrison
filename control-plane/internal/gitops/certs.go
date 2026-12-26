package gitops

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"garrison/control-plane/internal/certs"
	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/render"
)

// unitCerts are the units' certificates the deployer signed, kept in its
// work directory, and the CA it signs them with.
type unitCerts struct {
	mu     sync.Mutex
	ca     *certs.CA
	loaded bool
	byUnit map[string]*render.Cert
}

// unitCert is the certificate of unit's addresses, *.<unit>.<domain>,
// signed with the installation's CA (CADir) and made again before it ends;
// nil if the installation has no CA (one from before it had), so its apps
// get Traefik's default certificate.
func (c *Config) unitCert(unit string) *render.Cert {
	if c.CADir == "" {
		return nil
	}
	uc := &c.certs
	uc.mu.Lock()
	defer uc.mu.Unlock()
	if !uc.loaded {
		uc.loaded, uc.byUnit = true, map[string]*render.Cert{}
		ca, err := certs.Load(c.CADir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("certs: the CA: %v", err)
		}
		uc.ca = ca
	}
	if uc.ca == nil {
		return nil
	}
	now := time.Now()
	names := certs.Names(unit, c.Domain)
	if have := uc.byUnit[unit]; have != nil && certs.Fresh(have.Chain, names, now) {
		return have
	}
	dir := filepath.Join(c.WorkDir, "certs")
	chainFile, keyFile := filepath.Join(dir, unit+".crt"), filepath.Join(dir, unit+".key")
	chain, err1 := os.ReadFile(chainFile)
	key, err2 := os.ReadFile(keyFile)
	if err1 != nil || err2 != nil || len(key) == 0 || !certs.Fresh(chain, names, now) {
		var err error
		if chain, key, err = uc.ca.Unit(unit, c.Domain, now); err != nil {
			log.Printf("certs: %s: %v", unit, err)
			return nil
		}
		os.MkdirAll(dir, 0o700)
		if err := writeKey(keyFile, string(key)); err != nil {
			log.Printf("certs: %s: %v", unit, err)
		}
		if err := durable.Write(chainFile, chain, 0o644); err != nil {
			log.Printf("certs: %s: %v", unit, err)
		}
		log.Printf("certs: signed the certificate of *.%s.%s", unit, c.Domain)
	}
	uc.byUnit[unit] = &render.Cert{Chain: chain, Key: key}
	return uc.byUnit[unit]
}
