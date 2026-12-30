package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rules on outgoing traffic are set for what runs already, again when
// network/home.yaml or a machine's address changes, and only then.
func TestTheRulesOnOutgoingTrafficFollow(t *testing.T) {
	node, applied := "192.168.1.11", []string{}
	c := &Config{Org: "garrison", WorkDir: t.TempDir()}
	c.Run = func(_ context.Context, _ []string, in []byte, name string, args ...string) ([]byte, error) {
		if args[0] == "get" {
			return []byte(`{"items":[{"metadata":{"labels":{"node-role.kubernetes.io/control-plane":""}},"spec":{"podCIDR":"10.42.0.0/24"},"status":{"addresses":[{"type":"InternalIP","address":"` + node + `"}]}}]}`), nil
		}
		applied = append(applied, string(in))
		return nil, nil
	}
	apps := map[string]App{
		"house/ha@main": {Unit: "house", Repo: "ha", Environment: "main", Stack: "ha.house"},
		"house/ha@dev":  {Unit: "house", Repo: "ha", Environment: "dev", Stack: "dev-ha.house"},
	}
	write := func(text string) {
		f := filepath.Join(c.WorkDir, "repos", "config", "network", "home.yaml")
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sync := func(want int, what string) string {
		t.Helper()
		c.outgoing(context.Background(), apps)
		if len(applied) != want {
			t.Fatalf("%s: applied %d times, want %d", what, len(applied), want)
		}
		return applied[want-1]
	}
	if got := sync(1, "at first"); strings.Contains(got, "192.168.1.40") || !strings.Contains(got, "app-house-ha") || !strings.Contains(got, "garrison-builds") {
		t.Errorf("%s", got)
	}
	sync(1, "nothing changed")
	write("home:\n  - app: house/ha\n    to: [192.168.1.40]\n    why: the heating\n")
	got := sync(2, "a device allowed")
	// main only: the others run code nobody merged.
	if strings.Count(got, "192.168.1.40/32") != 1 {
		t.Errorf("%s", got)
	}
	write("home: nonsense\n")
	sync(2, "a file that cannot be read changes nothing")
	node = "192.168.1.12"
	if got := sync(3, "the machine moved"); !strings.Contains(got, "192.168.1.12/32") || !strings.Contains(got, "192.168.1.40/32") {
		t.Errorf("%s", got)
	}
	os.Remove(filepath.Join(c.WorkDir, "repos", "config", "network", "home.yaml"))
	if got := sync(4, "taken back"); strings.Contains(got, "192.168.1.40") {
		t.Errorf("%s", got)
	}
}
