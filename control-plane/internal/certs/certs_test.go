package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testCA(t *testing.T) string {
	dir := t.TempDir()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour * 24 * 3650)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	kd, _ := x509.MarshalPKCS8PrivateKey(k)
	os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(filepath.Join(dir, "ca.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600)
	return dir
}

// A unit's certificate covers its apps one level below it, and the CA
// vouches for it.
func TestAUnitsCertificate(t *testing.T) {
	ca, err := Load(testCA(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	chain, key, err := ca.Unit("animalfacts", "garrison.test", now)
	if err != nil || len(key) == 0 {
		t.Fatal(err)
	}
	b, rest := pem.Decode(chain)
	leaf, _ := x509.ParseCertificate(b.Bytes)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(rest)
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "filebrowser.animalfacts.garrison.test", Roots: roots}); err != nil {
		t.Errorf("filebrowser.animalfacts: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "filebrowser.todo.garrison.test", Roots: roots}); err == nil {
		t.Error("another unit's name is covered")
	}
	names := Names("animalfacts", "garrison.test")
	if !Fresh(chain, names, now) || Fresh(chain, names, now.Add(Lifetime-Renew/2)) || Fresh(chain, Names("todo", "garrison.test"), now) {
		t.Error("Fresh")
	}
	if _, err := Load(t.TempDir()); !os.IsNotExist(err) {
		t.Errorf("no CA: %v", err)
	}
}
