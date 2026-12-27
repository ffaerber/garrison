package gitops

import (
	"context"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
)

func TestJoinMachines(t *testing.T) {
	seen, marked := &feed{}, ""
	says, fails := "aldershot holds data", errors.New("exit status 3")
	c := &Config{Org: "garrison", Host: apply.HostTalos, WorkDir: t.TempDir(), Events: seen}
	c.Run = func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(line, "get nodes"):
			return []byte(`{"items":[{"metadata":{"name":"aldershot","annotations":{"garrison.io/pool-disk":"system"` + marked + `}}}]}`), nil
		case strings.Contains(line, "get pods"):
			return []byte("True"), nil
		case strings.Contains(line, "annotate node aldershot"):
			marked = `,"garrison.io/joined":"yes"`
		case name == "sh":
			return []byte(says + "\n"), fails
		}
		return nil, nil
	}
	ctx := context.Background()
	c.joinMachines(ctx)
	c.joinMachines(ctx)
	if len(seen.events) != 1 || seen.events[0].Status != events.StatusFailed || seen.events[0].Detail != says || marked != "" {
		t.Fatalf("a refusal is told once: %+v", seen.events)
	}
	says, fails = "made", nil
	c.joinMachines(ctx)
	c.joinMachines(ctx)
	if len(seen.events) != 2 || seen.events[1].Status != events.StatusOK || !strings.Contains(seen.events[1].Title, "aldershot") {
		t.Fatalf("joined, told once: %+v", seen.events)
	}
	c.Host, marked = "", ""
	c.joinMachines(ctx)
	if len(seen.events) != 2 {
		t.Error("on Ubuntu, whose machines bring their pool")
	}
}
