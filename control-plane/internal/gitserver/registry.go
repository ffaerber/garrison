package gitserver

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The image registry (distribution, registry:3, at git.<domain>/v2/)
// trusts the tokens this server signs (Docker's token auth): whoever may
// read a repo may pull its images, whoever may write it may push them,
// and a unit's build account pushes the unit's images. The key is derived
// from the admin password, so nothing needs storing; RegistryKeys writes
// its public half for the registry.

// Registry token settings: the registry's config names the same.
const (
	RegistryIssuer  = "garrison git"
	RegistryService = "garrison registry"
)

// registryKey is the key that signs the registry's tokens.
func registryKey(serviceKey string) ed25519.PrivateKey {
	m := hmac.New(sha256.New, []byte(serviceKey))
	m.Write([]byte("garrison registry tokens v1"))
	return ed25519.NewKeyFromSeed(m.Sum(nil))
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// keyID is the public key's JWK thumbprint (RFC 7638, RFC 8037), by
// which the registry finds it in its JWKS.
func keyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + b64(pub) + `"}`))
	return b64(h[:])
}

// RegistryKeys writes, into dir, the registry's view of the signing key:
// jwks.json and a certificate of it (root.crt), which its config needs.
func RegistryKeys(serviceKey, dir string) error {
	key := registryKey(serviceKey)
	pub := key.Public().(ed25519.PublicKey)
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "crv": "Ed25519", "x": b64(pub), "kid": keyID(pub), "use": "sig", "alg": "EdDSA",
	}}})
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: RegistryIssuer},
		NotBefore:             time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "jwks.json"), jwks, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "root.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// signJWT signs claims for the registry.
func signJWT(key ed25519.PrivateKey, claims any) (string, error) {
	head, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": keyID(key.Public().(ed25519.PublicKey))})
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	msg := b64(head) + "." + b64(body)
	return msg + "." + b64(ed25519.Sign(key, []byte(msg))), nil
}

// access is one grant of a registry token.
type access struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

// imageActions is what c may do with the images of repository name
// (unit/repo, or deeper: unit/repo/...): what was asked, as far as allowed.
func (s *Server) imageActions(c *Caller, name string, asked []string) []string {
	parts := strings.Split(name, "/")
	if len(parts) < 2 {
		return nil
	}
	unit, repoName := parts[0], parts[1]
	l := None
	switch {
	case c.Platform:
		l = Admin
	case c.Build != nil:
		s.Store.View(func(tx *Tx) error {
			r, err := tx.RepoByID(c.Build.Repo)
			if err == nil && strings.EqualFold(r.Unit, unit) && strings.EqualFold(r.Name, repoName) {
				l = Write
			}
			return nil
		})
	default:
		s.Store.View(func(tx *Tx) error {
			u, err := tx.Unit(unit)
			if err != nil {
				return nil
			}
			if r, err := tx.Repo(unit, repoName); err == nil {
				l = LevelOf(c.Account, u, r)
			} else {
				// An image without a repo of its name (the platform's
				// sandbox, say): the unit's people's.
				l = UnitLevel(c.Account, u)
			}
			if c.Account.Reader && l < Read {
				l = Read
			}
			return nil
		})
	}
	var out []string
	for _, a := range asked {
		switch {
		case a == "pull" && l >= Read, a == "push" && l >= Write, a == "delete" && l >= Admin:
			out = append(out, a)
		}
	}
	return out
}

// registryToken is GET /registry/token?service=&scope=repository:NAME:ACTIONS:
// a token for what the caller asked, as far as it may (none, if it may
// nothing: the registry then refuses).
func (s *Server) registryToken(w http.ResponseWriter, r *http.Request) {
	c, err := s.caller(r)
	if err != nil || c == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Garrison registry"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "sign in with your name and a token"})
		return
	}
	var grants []access
	for _, scope := range r.URL.Query()["scope"] {
		f := strings.Split(scope, ":")
		if len(f) < 3 || f[0] != "repository" {
			continue
		}
		name, actions := strings.Join(f[1:len(f)-1], ":"), strings.Split(f[len(f)-1], ",")
		if ok := s.imageActions(c, name, actions); len(ok) > 0 {
			slices.Sort(ok)
			grants = append(grants, access{Type: "repository", Name: name, Actions: ok})
		}
	}
	if grants == nil {
		grants = []access{}
	}
	now := time.Now().UTC()
	jti := make([]byte, 12)
	rand.Read(jti)
	tok, err := signJWT(registryKey(s.ServiceKey), map[string]any{
		"iss": RegistryIssuer, "sub": c.Name(), "aud": RegistryService,
		"iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		"jti": hex.EncodeToString(jti), "access": grants,
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok, "access_token": tok, "expires_in": 600, "issued_at": now.Format(time.RFC3339)})
}
