package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/vms"
)

// The agents' throwaway VMs (internal/vms): an agent whose agent.yaml lists
// these tools starts a VM, runs commands in it and stops it, in its turns
// for one person.
const (
	VMStart = "vm_start"
	VMRun   = "vm_run"
	VMStop  = "vm_stop"
)

var vmStartSpec = toolSpec{
	Name: VMStart,
	Description: "Starts a virtual machine of your own, for work your sandbox cannot do: a kernel module, Docker, systemd services, an installer, another Linux. " +
		"It is fresh each time and keeps nothing: when it stops, everything in it is gone. It reaches the internet as your sandbox does, during your turns. " +
		"Answers its name once it takes commands (vm_run), within a few minutes. Stop it with vm_stop when the work is done; it stops by itself after minutes.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"image":   map[string]any{"type": "string", "enum": vms.ImageNames(), "description": "the system: ubuntu (26.04), debian (13), fedora (44)"},
			"cpus":    map[string]any{"type": "integer", "minimum": 1, "maximum": vms.MaxCPUs, "description": "1 unless more are needed"},
			"memory":  map[string]any{"type": "integer", "minimum": 2, "maximum": vms.MaxMemoryGi, "description": "GiB, 2 unless more are needed"},
			"minutes": map[string]any{"type": "integer", "minimum": 5, "maximum": vms.MaxMinutes, "description": fmt.Sprintf("when it stops by itself, %d unless the work takes longer", vms.DefaultMinutes)},
		},
		"required":             []string{"image"},
		"additionalProperties": false,
	},
}

var vmRunSpec = toolSpec{
	Name: VMRun,
	Description: "Runs a shell command in your VM (vm_start), as its user, who may use sudo without a password, and answers its output (stdout and stderr, the end of it if long) and exit status. " +
		"Each command starts in the user's home in a new shell: chain steps with && or cd in the same command.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"vm":      map[string]any{"type": "string", "description": "its name, as vm_start answered"},
			"command": map[string]any{"type": "string", "description": "a shell command, e.g. sudo apt-get install -y build-essential && gcc --version"},
			"timeout": map[string]any{"type": "integer", "minimum": 5, "maximum": 1800, "description": "seconds to wait for it, 300 unless it takes longer"},
		},
		"required":             []string{"vm", "command"},
		"additionalProperties": false,
	},
}

var vmStopSpec = toolSpec{
	Name:        VMStop,
	Description: "Stops your VM: it is gone, with everything in it.",
	InputSchema: map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"vm": map[string]any{"type": "string", "description": "its name, as vm_start answered"}},
		"required":             []string{"vm"},
		"additionalProperties": false,
	},
}

// vmSpecs are the VM tools the sandbox of c gets: those its agent.yaml
// lists, where the installation runs VMs, in turns for a person.
func (s *Server) vmSpecs(ctx context.Context, c sandbox.Caller) []toolSpec {
	if s.VMs == nil || c.Person == "" {
		return nil
	}
	a, ok, err := s.Agents.Get(ctx, c.Agent)
	if err != nil || !ok {
		return nil
	}
	var out []toolSpec
	for _, t := range []toolSpec{vmStartSpec, vmRunSpec, vmStopSpec} {
		if slices.Contains(a.Tools, t.Name) {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) mayVM(ctx context.Context, c sandbox.Caller, tool string) bool {
	for _, t := range s.vmSpecs(ctx, c) {
		if t.Name == tool {
			return true
		}
	}
	return false
}

// vmTool runs one of the VM tools for the sandbox of c.
func (s *Server) vmTool(ctx context.Context, c sandbox.Caller, tool string, raw json.RawMessage) (string, bool) {
	if !s.mayVM(ctx, c, tool) {
		return "not allowed: " + tool + " needs the tool in your agent.yaml, and an installation that runs VMs", true
	}
	var in struct {
		Image   string `json:"image"`
		CPUs    int    `json:"cpus"`
		Memory  int    `json:"memory"`
		Minutes int    `json:"minutes"`
		VM      string `json:"vm"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "error: " + err.Error(), true
	}
	o := vms.Owner{Agent: c.Agent, Person: c.Person}
	switch tool {
	case VMStart:
		log.Printf("agents: %s: %s: vm_start %s", c.Person, c.Agent, in.Image)
		v, err := s.VMs.Start(ctx, o, in.Image, in.CPUs, in.Memory, in.Minutes)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return fmt.Sprintf("Your VM %s (%s) takes commands now: vm_run with vm %q. Its user is %s, who may sudo. It stops by itself at %s UTC; stop it with vm_stop once the work is done.",
			v.Name, vms.Images[v.Image].Name, v.Name, vms.Images[v.Image].User, v.Ends.Format("15:04")), false
	case VMRun:
		if strings.TrimSpace(in.Command) == "" {
			return "error: vm_run needs a command", true
		}
		timeout := 300 * time.Second
		if in.Timeout > 0 {
			timeout = time.Duration(min(in.Timeout, 1800)) * time.Second
		}
		log.Printf("agents: %s: %s: vm_run %s: %s", c.Person, c.Agent, in.VM, oneLine(in.Command, 200))
		r, err := s.VMs.Exec(ctx, o, in.VM, in.Command, s.vmProxy(c), timeout)
		if err != nil {
			return "error: " + err.Error(), true
		}
		if r.Exit < 0 {
			return fmt.Sprintf("It did not end within %s and was stopped. Its output so far:\n%s", timeout, r.Output), true
		}
		return fmt.Sprintf("Exit status %d, after %s. Output:\n%s", r.Exit, r.Duration.Round(time.Second), r.Output), r.Exit != 0
	case VMStop:
		if err := s.VMs.Stop(ctx, o, in.VM); err != nil {
			return "error: " + err.Error(), true
		}
		log.Printf("agents: %s: %s: vm_stop %s", c.Person, c.Agent, in.VM)
		return fmt.Sprintf("%s is stopped, and gone with everything in it.", in.VM), false
	}
	return "error: unknown tool " + tool, true
}

// vmProxy is the environment that sends a VM's commands to the internet
// through this service's proxy, as the sandbox of c: its token counts only
// during the turn, so the VM reaches the internet only while the agent
// works, and only what its agent.yaml allows.
func (s *Server) vmProxy(c sandbox.Caller) []string {
	if s.VMProxy == "" || c.Sandbox == "" {
		return nil
	}
	u, err := url.Parse(s.VMProxy)
	if err != nil {
		return nil
	}
	u.User = url.UserPassword("sandbox", c.Sandbox)
	var env []string
	for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
		env = append(env, k+"="+u.String())
	}
	return env
}
