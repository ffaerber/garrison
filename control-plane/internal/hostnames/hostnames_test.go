package hostnames

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

// mk is a stack with a second public service, admin; bare has none.
func mk(t *testing.T, unit, name string, envs ...string) *stack.Stack {
	t.Helper()
	return with(t, "  adm: { image: a:1, port: 81, public: admin }\n", unit, name, envs)
}

func bare(t *testing.T, unit, name string, envs ...string) *stack.Stack {
	t.Helper()
	return with(t, "", unit, name, envs)
}

func with(t *testing.T, more, unit, name string, envs []string) *stack.Stack {
	t.Helper()
	y := fmt.Sprintf("stack: %s\nunit: %s\nentrypoint: web\nservices:\n  web: { image: a:1, port: 80 }\n%senvironments:\n", name, unit, more)
	for _, e := range envs {
		y += "  " + e + ": {}\n"
	}
	s, err := stack.Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOf(t *testing.T) {
	var got []string
	for _, c := range Of(mk(t, "media", "jellyfin", "main", "dev")) {
		got = append(got, c.Hostname)
	}
	want := "dev-admin.media dev-jellyfin.media admin.media jellyfin.media"
	if strings.Join(got, " ") != want {
		t.Errorf("claims = %v, want %s", got, want)
	}
}

func TestClaim(t *testing.T) {
	r := NewRegistry([]string{"git"})
	if err := r.Claim(mk(t, "media", "jellyfin", "main", "dev")); err != nil {
		t.Fatal(err)
	}

	// Sharing a prefix is not a clash.
	if err := r.Claim(bare(t, "media", "jelly", "main")); err != nil {
		t.Errorf("prefix-sharing stack rejected: %v", err)
	}
	// Redeploying the same stack is not a clash, and drops names it no longer declares.
	if err := r.Claim(mk(t, "media", "jellyfin", "main")); err != nil {
		t.Errorf("redeploy rejected: %v", err)
	}
	if err := r.Claim(bare(t, "media", "dev-jellyfin", "main")); err != nil {
		t.Errorf("released hostname still held: %v", err)
	}
	// Each unit's addresses are its own: the same name, or a platform's
	// (git), in another unit is no clash, as the unit is in the address.
	for _, s := range []*stack.Stack{mk(t, "other", "jellyfin", "main"), bare(t, "other", "git", "main")} {
		if err := r.Claim(s); err != nil {
			t.Errorf("%s in %s: %v", s.Name, s.Unit, err)
		}
	}

	for name, s := range map[string]*stack.Stack{
		"two stacks with one public name":       mk(t, "media", "music", "main"),
		"environment hostname of another stack": mk(t, "media", "jellyfin", "main", "dev"),
	} {
		before := len(r.held)
		if err := r.Claim(s); err == nil {
			t.Errorf("%s: clash accepted", name)
		}
		if len(r.held) != before {
			t.Errorf("%s: rejected claim changed the registry", name)
		}
	}
}

func TestSaveLoad(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "claims.json")
	r := NewRegistry(nil)
	if err := r.Load(file); err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if err := r.Claim(mk(t, "media", "jellyfin", "main")); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(file); err != nil {
		t.Fatal(err)
	}
	r2 := NewRegistry(nil)
	if err := r2.Load(file); err != nil {
		t.Fatal(err)
	}
	if err := r2.Claim(mk(t, "media", "music", "main")); err == nil {
		t.Error("clash with a loaded claim accepted")
	}
}

// The app web has its unit's own name as well, on main only.
func TestTheAppWebHasItsUnitsName(t *testing.T) {
	var got []string
	for _, c := range Of(mk(t, "todo", "web", "main", "dev")) {
		got = append(got, c.Hostname)
	}
	want := "dev-admin.todo dev-web.todo admin.todo web.todo todo"
	if s := strings.Join(got, " "); s != want {
		t.Errorf("got %q, want %q", s, want)
	}
	// A name kept for something else is refused there too.
	if err := NewRegistry([]string{"todo"}).Claim(mk(t, "todo", "web", "main")); err == nil {
		t.Error("the unit's name is reserved, yet claimed")
	}
}
