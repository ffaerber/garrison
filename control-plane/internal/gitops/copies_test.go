package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/stack"
)

// A copy waits while a machine is down, and after a try, for as long as
// it asks: each try snapshots the data, and one every sync piled them up.
func TestCopiesWaitForMachines(t *testing.T) {
	cfg := t.TempDir()
	os.MkdirAll(filepath.Join(cfg, filepath.Dir(stack.CopiesFile)), 0o755)
	os.WriteFile(filepath.Join(cfg, stack.CopiesFile), []byte("copies:\n  - to: { machine: main }\n    every: 10m\n    keep: 3\n"), 0o644)
	ready := map[string]string{"main": "True", "node2": "False"}
	var other []string
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "kubectl get pods"):
			return []byte("main node2"), nil
		case strings.HasPrefix(line, "kubectl get node "):
			return []byte(ready[args[2]]), nil
		}
		other = append(other, line)
		return nil, nil
	}
	c := &Config{Org: "garrison", WorkDir: t.TempDir(), Run: run}
	key := "node2->main/garrison"

	c.copyMachines(context.Background(), cfg)
	if c.copies.running[key] || len(other) > 0 {
		t.Fatalf("a copy from a machine that is down started: %v", other)
	}
	if _, ok := c.copies.asked[key]; !ok {
		t.Errorf("the copy is not asked for, so CopyLate cannot tell it is late: %v", c.copies.asked)
	}

	ready["node2"] = "True"
	c.copies.tried[key] = time.Now().Add(-time.Minute)
	c.copyMachines(context.Background(), cfg)
	if c.copies.running[key] || len(other) > 0 {
		t.Fatalf("a copy tried a minute ago, every 10m, started again: %v", other)
	}
}
