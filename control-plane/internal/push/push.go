// Package push sends notifications to people's browsers and phones (Web
// Push, docs/notifications.md): each message is encrypted for one browser
// (RFC 8291), signed with Garrison's key (VAPID, RFC 8292) and handed to
// the push service of the browser's maker, which brings it there and cannot
// read it.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// Services are the push services of the browsers' makers: where a
// subscription may point. The address comes from a browser, and Garrison
// sends to it from inside the machine's network, so no other is taken. An
// entry that starts with a dot stands for every name below it.
var Services = []string{
	"fcm.googleapis.com",         // Chrome, Edge on Android, and others built on it
	".push.services.mozilla.com", // Firefox
	".push.apple.com",            // Safari, and every browser on an iPhone
	".notify.windows.com",        // Edge on Windows
}

// contact is who a push service may turn to (VAPID's sub, which Apple asks
// for). It is the project's page and not this installation's address, which
// the browsers' makers need not learn.
const contact = "https://ffaerber.github.io/garrison/"

// Device is one browser's subscription, as it gave it.
type Device struct {
	Endpoint string // the push service's address for it
	P256dh   string // the browser's public key
	Auth     string // the secret it shares with who may send
}

// ErrGone: the browser has dropped the subscription, and it can be forgotten.
var ErrGone = errors.New("the browser no longer takes notifications")

// Sender sends with Garrison's key.
type Sender struct {
	Key *ecdh.PrivateKey
	// Extra are addresses (scheme and host) taken besides Services, for the
	// tests' own push service.
	Extra []string
	HTTP  *http.Client
	Now   func() time.Time
}

// NewKey makes a key, as it is stored.
func NewKey() (string, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	return b64.EncodeToString(k.Bytes()), nil
}

// ParseKey reads a stored key.
func ParseKey(s string) (*ecdh.PrivateKey, error) {
	b, err := b64.DecodeString(s)
	if err != nil {
		return nil, errors.New("the key for notifications is not base64url")
	}
	return ecdh.P256().NewPrivateKey(b)
}

// PublicKey is what a browser subscribes with.
func (s *Sender) PublicKey() string { return b64.EncodeToString(s.Key.PublicKey().Bytes()) }

// Check says whether d is a subscription that can be sent to.
func (s *Sender) Check(d Device) error {
	if _, _, err := d.keys(); err != nil {
		return err
	}
	_, err := s.service(d.Endpoint)
	return err
}

// service is the push service an endpoint belongs to: its scheme and host.
func (s *Sender) service(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || len(endpoint) > 2048 || u.User != nil {
		return "", errors.New("that is no push service's address")
	}
	origin := u.Scheme + "://" + u.Host
	for _, x := range s.Extra {
		if origin == x {
			return origin, nil
		}
	}
	if u.Scheme == "https" {
		for _, name := range Services {
			if u.Host == name || name[0] == '.' && strings.HasSuffix(u.Host, name) {
				return origin, nil
			}
		}
	}
	return "", errors.New("Garrison does not know this browser's push service")
}

// keys are the browser's public key and secret, decoded. Some browsers pad
// their base64.
func (d Device) keys() (*ecdh.PublicKey, []byte, error) {
	p, err := b64.DecodeString(strings.TrimRight(d.P256dh, "="))
	if err != nil {
		return nil, nil, errors.New("the browser's key is not base64url")
	}
	pub, err := ecdh.P256().NewPublicKey(p)
	if err != nil {
		return nil, nil, errors.New("the browser's key is no P-256 point")
	}
	auth, err := b64.DecodeString(strings.TrimRight(d.Auth, "="))
	if err != nil || len(auth) != 16 {
		return nil, nil, errors.New("the browser's secret is not 16 bytes of base64url")
	}
	return pub, auth, nil
}

// MaxMessage is the longest message: one record of 4096 bytes, which every
// push service takes, less what the encryption adds.
const MaxMessage = 3900

// Send sends message to d; the service keeps it up to ttl for a phone that
// is off. ErrGone if the browser has unsubscribed.
func (s *Sender) Send(ctx context.Context, d Device, message []byte, ttl time.Duration) error {
	origin, err := s.service(d.Endpoint)
	if err != nil {
		return err
	}
	if len(message) > MaxMessage {
		return fmt.Errorf("the message is %d bytes long, at most %d go", len(message), MaxMessage)
	}
	pub, auth, err := d.keys()
	if err != nil {
		return err
	}
	once, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	body, err := seal(message, once, pub, auth, salt)
	if err != nil {
		return err
	}
	token, err := s.token(origin)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+s.PublicKey())
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", fmt.Sprint(int(ttl.Seconds())))
	req.Header.Set("Urgency", "high")
	resp, err := s.client().Do(req)
	if err != nil {
		// Its text names the whole address, which is a secret of the
		// browser's: only the service is told.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", origin, err)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode >= 300:
		return fmt.Errorf("%s: %s: %s", origin, resp.Status, strings.TrimSpace(strings.ReplaceAll(string(said), d.Endpoint, "…")))
	}
	return nil
}

func (s *Sender) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return client
}

// client follows no redirect: a push service sends none, and one could lead
// into the machine's own network.
var client = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// seal encrypts message for the browser with the public key ua and the
// secret auth (RFC 8291), as the one record of an aes128gcm body (RFC
// 8188). once is a key used for this message only.
func seal(message []byte, once *ecdh.PrivateKey, ua *ecdh.PublicKey, auth, salt []byte) ([]byte, error) {
	shared, err := once.ECDH(ua)
	if err != nil {
		return nil, err
	}
	mine := once.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(ua.Bytes())+string(mine), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, 4096)
	out = append(out, byte(len(mine)))
	out = append(out, mine...)
	// 2 ends the last record.
	return gcm.Seal(out, nonce, append(append([]byte{}, message...), 2), nil), nil
}

// token is the signed word that the message is Garrison's (VAPID): a JWT for
// the service at origin, for half a day.
func (s *Sender) token(origin string) (string, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	claims, err := json.Marshal(map[string]any{"aud": origin, "exp": now().Add(12 * time.Hour).Unix(), "sub": contact})
	if err != nil {
		return "", err
	}
	text := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	p := s.Key.PublicKey().Bytes() // 4, x, y
	k := &ecdsa.PrivateKey{D: new(big.Int).SetBytes(s.Key.Bytes()),
		PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(p[1:33]), Y: new(big.Int).SetBytes(p[33:])}}
	sum := sha256.Sum256([]byte(text))
	r, v, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	v.FillBytes(sig[32:])
	return text + "." + b64.EncodeToString(sig), nil
}
