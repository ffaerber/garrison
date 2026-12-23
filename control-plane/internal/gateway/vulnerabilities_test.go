package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/gitops"
)

// Where a unit is vulnerable is for its people, garrison's for root admins.
func TestVulnerabilitiesAreForTheUnitsPeople(t *testing.T) {
	_, g := setupGit(t)
	tools := &Tools{Git: g, WorkDir: t.TempDir()}
	ask := func(p Person, unit string) (string, error) {
		raw, _ := json.Marshal(map[string]string{"unit": unit})
		return tools.Call(context.Background(), p, nil, "list_vulnerabilities", raw)
	}
	bob, carol, alice := Person{Name: "bob"}, Person{Name: "carol"}, Person{Name: "alice", Admin: true}
	if out, err := ask(bob, "homepage"); err != nil || !strings.Contains(out, "not been scanned yet") {
		t.Errorf("before a scan: %q %v", out, err)
	}
	place := func(u, s string) []gitops.ScanPlace { return []gitops.ScanPlace{{Unit: u, Stack: s, Service: "web"}} }
	data, _ := json.Marshal(gitops.Scan{At: time.Now(), Images: []gitops.ImageScan{
		{Image: "site:1", Where: place("homepage", "site"), Counts: map[string]int{"High": 3}, Fixed: 2,
			Urgent: []gitops.Finding{{ID: "CVE-7", Severity: "High", Package: "libx", Version: "1", Fixed: "2", Exploited: true}}},
		{Image: "grafana:1", Where: place("garrison", "grafana"), Counts: map[string]int{"High": 9}}}})
	os.WriteFile(filepath.Join(tools.WorkDir, gitops.ScanFile), data, 0o644)
	if out, err := ask(bob, "homepage"); err != nil || !strings.Contains(out, "urgent: CVE-7: high, libx 1, fixed in 2, used by attackers already") || strings.Contains(out, "grafana") {
		t.Errorf("bob: %q %v", out, err)
	}
	if out, err := ask(carol, "homepage"); err == nil {
		t.Errorf("carol sees %q", out)
	}
	if out, err := ask(bob, "garrison"); err == nil {
		t.Errorf("bob sees garrison's: %q", out)
	}
	if out, err := ask(alice, "garrison"); err != nil || !strings.Contains(out, "high 9") {
		t.Errorf("alice: %q %v", out, err)
	}
}
