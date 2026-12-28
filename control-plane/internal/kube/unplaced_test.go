package kube

import (
	"strings"
	"testing"
)

func TestUnplaced(t *testing.T) {
	got := Unplaced([]Condition{{Type: "PodScheduled", Status: "False", Message: "0/1 nodes are available: 1 Insufficient memory. preemption: 0/1 nodes are available: 1 No preemption victims found for incoming pod."}})
	if !strings.Contains(got, "as much memory free") || !strings.HasSuffix(got, "1 Insufficient memory.") {
		t.Errorf("%q", got)
	}
	if got := Unplaced([]Condition{{Type: "PodScheduled", Status: "True"}, {Type: "Ready", Status: "False", Message: "containers not ready"}}); got != "" {
		t.Errorf("a pod with a machine: %q", got)
	}
}
