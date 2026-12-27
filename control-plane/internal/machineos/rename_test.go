package machineos

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRename(t *testing.T) {
	var ran []string
	restarted := false
	at := func(node string) *Rename {
		return &Rename{From: "catterick", To: "tidworth", Every: time.Millisecond,
			restart: func(context.Context) error { restarted = true; return nil },
			Talos: &Talos{Talosctl: "talosctl", Node: node, Address: "192.0.2.7",
				Run: func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
					ran = append(ran, name+" "+strings.Join(args, " "))
					return nil, nil
				}}}
	}
	if err := at("catterick").Run(context.Background()); err != nil || !restarted {
		t.Fatalf("on the old node: %v, restarted %v", err, restarted)
	}
	if len(ran) != 1 || !strings.Contains(ran[0], `patch machineconfig --mode staged`) || !strings.Contains(ran[0], `"hostname":"tidworth"`) {
		t.Errorf("Talos was told: %v", ran)
	}
	ran, restarted = nil, false
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := at("tidworth").Run(ctx); err != nil || restarted {
		t.Errorf("on the new node: %v, restarted %v", err, restarted)
	}
	for _, c := range ran {
		if !strings.Contains(c, "delete pods --all-namespaces --field-selector spec.nodeName=catterick --force") {
			t.Errorf("on the new node: %s", c)
		}
	}
	if len(ran) < 2 {
		t.Error("it looked only once")
	}
	if err := at("aldershot").Run(context.Background()); err == nil {
		t.Error("another machine was renamed")
	}
}
