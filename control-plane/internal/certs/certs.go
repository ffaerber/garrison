// Package certs signs the certificates of the units' addresses with the
// installation's own CA (install.sh makes it, /etc/garrison/ca): one per
// unit, for <unit>.<domain> and *.<unit>.<domain>, as a wildcard covers one
// level of names only and every app is <name>.<unit>.<domain>.
package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Lifetime is how long a unit's certificate is valid; Renew before its
// end it is made again.
const (
	Lifetime = 825 * 24 * time.Hour
	Renew    = 30 * 24 * time.Hour
)

// CA is the installation's CA.
type CA struct {
	cert    *x509.Certificate
	certPEM []byte
	key     any
}

// Load reads the CA from dir: ca.crt and ca.key, as install.sh writes them.
// os.ErrNotExist if the installation has none (made before it had one).
func Load(dir string) (*CA, error) {
	certPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, "ca.key"))
	if err != nil {
		return nil, err
	}
	cb, _ := pem.Decode(certPEM)
	kb, _ := pem.Decode(keyPEM)
	if cb == nil || kb == nil {
		return nil, errors.New("the CA's files are not PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		if key, err = x509.ParseECPrivateKey(kb.Bytes); err != nil {
			return nil, fmt.Errorf("the CA's key: %w", err)
		}
	}
	return &CA{cert: cert, certPEM: certPEM, key: key}, nil
}

// Unit is the certificate of a unit's addresses below domain, followed by
// the CA's, and its key, both PEM; valid from now for Lifetime.
func (ca *CA) Unit(unit, domain string, now time.Time) (chain, key []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	names := Names(unit, domain)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(Lifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &k.PublicKey, ca.key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	chain = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), ca.certPEM...)
	return chain, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), nil
}

// Names are what a unit's certificate covers.
func Names(unit, domain string) []string {
	return []string{unit + "." + domain, "*." + unit + "." + domain}
}

// Fresh tells whether chain is a certificate for exactly names that is
// valid beyond now plus Renew.
func Fresh(chain []byte, names []string, now time.Time) bool {
	b, _ := pem.Decode(chain)
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	return err == nil && now.Add(Renew).Before(c.NotAfter) && slices.Equal(c.DNSNames, names)
}

// Sum names a certificate, e.g. for a deploy's spec, so that a new one
// redeploys what uses it.
func Sum(chain []byte) string {
	h := sha256.Sum256(chain)
	return hex.EncodeToString(h[:6])
}
