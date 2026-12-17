package gitserver

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRegistryToken(t *testing.T) {
	ts := newServer(t)
	ts.c.PutAccount(ctx, "registry-pull", AccountIn{Kind: KindBuild, Reader: true})
	tok := func(user, scope string) map[string]any {
		t.Helper()
		var secret string
		if user != "" {
			out, err := ts.c.MakeToken(ctx, user, "t")
			if err != nil {
				t.Fatal(err)
			}
			secret = out.Secret
		}
		req, _ := http.NewRequest("GET", ts.http.URL+"/registry/token?service=garrison+registry&scope="+scope, nil)
		if user != "" {
			req.SetBasicAuth(user, secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil
		}
		var body struct{ Token string }
		json.NewDecoder(resp.Body).Decode(&body)
		parts := strings.Split(body.Token, ".")
		pub := registryKey("key").Public().(ed25519.PublicKey)
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
			t.Fatal("the signature does not verify")
		}
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var c map[string]any
		json.Unmarshal(claims, &c)
		return c
	}
	actions := func(c map[string]any) []string {
		var out []string
		for _, a := range c["access"].([]any) {
			for _, x := range a.(map[string]any)["actions"].([]any) {
				out = append(out, x.(string))
			}
		}
		return out
	}
	if c := tok("bob", "repository:todo/app:pull,push"); !slices.Equal(actions(c), []string{"pull", "push"}) || c["aud"] != RegistryService || c["iss"] != RegistryIssuer {
		t.Fatalf("bob: %v", c)
	}
	if got := actions(tok("carol", "repository:todo/app:pull")); len(got) != 0 {
		t.Fatalf("carol may %v", got)
	}
	if got := actions(tok("registry-pull", "repository:todo/app:pull,push")); !slices.Equal(got, []string{"pull"}) {
		t.Fatalf("the cluster's puller may %v", got)
	}
	// A unit's image without a repo of its name is its people's.
	if got := actions(tok("bob", "repository:todo/sandbox:pull,push")); !slices.Equal(got, []string{"pull", "push"}) {
		t.Fatalf("bob on a unit image: %v", got)
	}
	if tok("", "repository:todo/app:pull") != nil {
		t.Fatal("a token for nobody")
	}
	// The registry's view of the key matches the signing key.
	dir := t.TempDir()
	if err := RegistryKeys("key", dir); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(filepath.Join(dir, "jwks.json"))
	data, _ := io.ReadAll(f)
	if !strings.Contains(string(data), keyID(registryKey("key").Public().(ed25519.PublicKey))) {
		t.Fatalf("jwks: %s", data)
	}
}
