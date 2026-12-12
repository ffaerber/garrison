package agentapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/vms"
)

// The VM tools are offered to an agent whose agent.yaml lists them, in a
// person's turns, where the installation runs VMs; a VM's commands go out
// through the internet proxy with the sandbox's token.
func TestTheVMTools(t *testing.T) {
	s, _, _ := setup(t)
	s.Agents = fakeAgents{
		{Unit: "garrison", Name: "operator", Prompt: "Run.", Tools: []string{VMStart, VMRun, VMStop}},
		{Unit: "garrison", Name: "scout", Prompt: "Look.", Tools: []string{WebSearch}},
	}
	ctx := context.Background()
	op := sandbox.Caller{Agent: "garrison/operator", Person: "alice", Sandbox: "tok"}
	if got := s.vmSpecs(ctx, op); got != nil {
		t.Errorf("offered without VMs: %v", got)
	}
	s.VMs, s.VMProxy = &vms.Manager{Run: func(context.Context, []string, []byte, string, ...string) ([]byte, error) {
		return []byte(`{"items":[]}`), nil
	}},
		"http://agents.garrison.svc.cluster.local:8072"
	if got := s.vmSpecs(ctx, op); len(got) != 3 {
		t.Errorf("the operator is offered %v", got)
	}
	for _, c := range []sandbox.Caller{{Agent: "garrison/scout", Person: "alice"}, {Agent: "garrison/operator"}} {
		if got := s.vmSpecs(ctx, c); len(got) != 0 {
			t.Errorf("%+v is offered %v", c, got)
		}
		if got, isErr := s.callTool(ctx, c, VMStart, json.RawMessage(`{"image":"ubuntu"}`)); !isErr || !strings.Contains(got, "not allowed") {
			t.Errorf("%+v starts a VM: %s", c, got)
		}
	}
	if got, isErr := s.callTool(ctx, op, VMRun, json.RawMessage(`{"vm":"vm-abcdef","command":"id"}`)); !isErr || !strings.Contains(got, "no VM vm-abcdef") {
		t.Errorf("a VM that is not there: %s", got)
	}
	env := strings.Join(s.vmProxy(op), " ")
	if !strings.Contains(env, "https_proxy=http://sandbox:tok@agents.garrison.svc.cluster.local:8072") || !strings.Contains(env, "HTTP_PROXY=") {
		t.Errorf("proxy: %s", env)
	}
}
