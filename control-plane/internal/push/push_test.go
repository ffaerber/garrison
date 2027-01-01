package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func raw(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The example of RFC 8291, section 5, byte for byte.
func TestTheStandardsExample(t *testing.T) {
	once, err := ecdh.P256().NewPrivateKey(raw(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	d := Device{P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", Auth: "BTBZMqHH6r4Tts7J_aSIgg"}
	ua, auth, err := d.keys()
	if err != nil {
		t.Fatal(err)
	}
	got, err := seal([]byte("When I grow up, I want to be a watermelon"), once, ua, auth, raw(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	if b64.EncodeToString(got) != example {
		t.Errorf("sealed: %s", b64.EncodeToString(got))
	}
}

// open decrypts a body as the browser with the key ua does.
func open(t *testing.T, body []byte, ua *ecdh.PrivateKey, auth []byte) string {
	t.Helper()
	salt, n := body[:16], int(body[20])
	from := body[21 : 21+n]
	pub, err := ecdh.P256().NewPublicKey(from)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := ua.ECDH(pub)
	ikm, _ := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(ua.PublicKey().Bytes())+string(from), 32)
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	text, err := gcm.Open(nil, nonce, body[21+n:], nil)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(text), "\x02")
}

// A message reaches the push service sealed and signed, and only the
// browser reads it.
func TestSending(t *testing.T) {
	stored, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ParseKey(stored)
	if err != nil {
		t.Fatal(err)
	}
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := []byte("0123456789abcdef")
	status := http.StatusCreated
	var body []byte
	var head http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		head = r.Header
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Location", "http://127.0.0.1:1/")
		w.WriteHeader(status)
		io.WriteString(w, "no: http://"+r.Host+r.URL.Path)
	}))
	defer srv.Close()
	s := &Sender{Key: key, Extra: []string{srv.URL}}
	d := Device{Endpoint: srv.URL + "/send/secret", P256dh: b64.EncodeToString(ua.PublicKey().Bytes()), Auth: b64.EncodeToString(auth)}
	if err := s.Send(context.Background(), d, []byte("hello"), time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := open(t, body, ua, auth); got != "hello" {
		t.Errorf("the browser reads %q", got)
	}
	if head.Get("TTL") != "3600" || head.Get("Content-Encoding") != "aes128gcm" {
		t.Errorf("headers: %v", head)
	}

	// The signature is of the key the browser subscribed with.
	tok, k, ok := strings.Cut(strings.TrimPrefix(head.Get("Authorization"), "vapid t="), ", k=")
	parts := strings.Split(tok, ".")
	if !ok || k != s.PublicKey() || len(parts) != 3 {
		t.Fatalf("authorization: %s", head.Get("Authorization"))
	}
	p, sig := raw(t, k), raw(t, parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(p[1:33]), Y: new(big.Int).SetBytes(p[33:])}
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("the signature does not hold")
	}
	if c := string(raw(t, parts[1])); !strings.Contains(c, `"aud":"`+srv.URL+`"`) {
		t.Errorf("claims: %s", c)
	}

	status = http.StatusGone
	if err := s.Send(context.Background(), d, []byte("hello"), time.Hour); !errors.Is(err, ErrGone) {
		t.Errorf("unsubscribed: %v", err)
	}
	// A redirect is not followed, and no error names the browser's address.
	for _, status = range []int{http.StatusFound, http.StatusForbidden} {
		if err := s.Send(context.Background(), d, []byte("hello"), time.Hour); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "127.0.0.1:1/") {
			t.Errorf("%d: %v", status, err)
		}
	}
	srv.Close()
	if err := s.Send(context.Background(), d, []byte("hello"), time.Hour); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("not reached: %v", err)
	}
}

// Garrison sends to the browsers' makers, and nowhere a person names.
func TestOnlyKnownServices(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	d := Device{P256dh: b64.EncodeToString(ua.PublicKey().Bytes()) + "=", Auth: b64.EncodeToString([]byte("0123456789abcdef")) + "=="}
	s := &Sender{}
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/x":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/x": true,
		"https://web.push.apple.com/x":                         true,
		"https://wns2-db5p.notify.windows.com/w/?token=x":      true,
		"http://fcm.googleapis.com/x":                          false,
		"https://fcm.googleapis.com:8443/x":                    false,
		"https://fcm.googleapis.com@10.0.0.1/x":                false,
		"https://x@fcm.googleapis.com/x":                       false,
		"https://fcm.googleapis.com.example.org/x":             false,
		"https://evilpush.apple.com.example.org/x":             false,
		"http://postgres:5432/":                                false,
		"https://10.0.0.1/":                                    false,
		"":                                                     false,
	} {
		d.Endpoint = endpoint
		if err := s.Check(d); (err == nil) != want {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	d.Endpoint, d.Auth = "https://web.push.apple.com/x", "short"
	if s.Check(d) == nil {
		t.Error("a short secret is taken")
	}
}

// example is the message body the standard gives for its keys.
const example = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
