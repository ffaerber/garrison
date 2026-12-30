package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"garrison/control-plane/internal/render"
)

// Job is a build as the engine runs it: its steps one after another, each
// in its image, in a work folder they share.
type Job struct {
	Name   string
	Labels map[string]string
	Steps  []JobStep
}

// JobStep is one step: Script, run by sh, with Env.
type JobStep struct {
	Image, Script string
	Env           map[string]string
}

// Engine runs jobs.
type Engine interface {
	// Start begins the job; one of its name left from before goes first.
	Start(ctx context.Context, j Job) error
	// Step follows step i (from 0) to its end, its output to out; an error
	// if it failed.
	Step(ctx context.Context, name string, i int, out io.Writer) error
	// Remove ends the job and removes what it left.
	Remove(ctx context.Context, name string) error
}

// Pods runs each job as a pod in Namespace, with kubectl as the runner's
// service account, which may do nothing else there. Kubernetes runs a pod's
// init containers one after another and stops at the first that fails, which
// is what a build's steps want: all but the last are init containers, after
// one that waits for the network's rules (render.WaitForRules). The
// namespace's admission policy (garrison/platform) refuses a pod that asks
// for more than a build needs: privileges, the host's folders or network, a
// token of the API.
type Pods struct {
	Namespace string
	Node      string // the machine the pods run on; "": any
	Memory    string // limit of each step, e.g. 4Gi; "": none
	Kubectl   string // default kubectl
	// Poll is how often a pod is looked at; a second if unset.
	Poll time.Duration
	// PullPatience is how long a step's image may fail to be pulled before
	// the step does; two minutes if unset.
	PullPatience time.Duration
}

func (p *Pods) command(ctx context.Context, args ...string) *exec.Cmd {
	bin := p.Kubectl
	if bin == "" {
		bin = "kubectl"
	}
	cmd := exec.CommandContext(ctx, bin, append([]string{"--namespace", p.Namespace}, args...)...)
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

func (p *Pods) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := p.command(ctx, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("kubectl %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// literal keeps Kubernetes from reading v, an environment variable's value or
// a command's argument: it fills in $(NAME) there, and takes $$ for a $.
func literal(v string) string { return strings.ReplaceAll(v, "$", "$$") }

func container(i int) string { return fmt.Sprintf("step-%d", i+1) }

// pod is j as a pod.
func (p *Pods) pod(j Job) map[string]any {
	var cs []any
	for i, s := range j.Steps {
		env := []map[string]string{}
		for k, v := range s.Env {
			env = append(env, map[string]string{"name": k, "value": literal(v)})
		}
		c := map[string]any{
			"name": container(i), "image": s.Image, "env": env,
			// The step's script, whatever the image's own entrypoint.
			"command": []string{"sh", "-ec", literal(s.Script)}, "workingDir": "/work",
			"volumeMounts": []map[string]string{{"name": "work", "mountPath": "/work"}},
			"resources":    map[string]any{"requests": map[string]string{"memory": "64Mi", "cpu": "50m"}},
		}
		if p.Memory != "" {
			c["resources"].(map[string]any)["limits"] = map[string]string{"memory": p.Memory}
		}
		cs = append(cs, c)
	}
	last := len(cs) - 1
	spec := map[string]any{
		"containers":    cs[last:],
		"volumes":       []map[string]any{{"name": "work", "emptyDir": map[string]any{}}},
		"restartPolicy": "Never", "automountServiceAccountToken": false, "enableServiceLinks": false,
		// A step cut off has nothing to finish.
		"terminationGracePeriodSeconds": 2,
	}
	// The steps are the units' code: not before the rules on what a build
	// reaches hold. The deployer sets them within minutes of an install.
	spec["initContainers"] = append([]any{render.WaitForRules(10*time.Minute, false)}, cs[:last]...)
	if p.Node != "" {
		spec["nodeSelector"] = map[string]string{"kubernetes.io/hostname": p.Node}
	}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": j.Name, "labels": j.Labels}, "spec": spec}
}

func (p *Pods) Start(ctx context.Context, j Job) error {
	if err := p.Remove(ctx, j.Name); err != nil {
		return err
	}
	data, err := json.Marshal(p.pod(j))
	if err != nil {
		return err
	}
	_, err = p.run(ctx, data, "create", "--filename", "-")
	return err
}

func (p *Pods) Remove(ctx context.Context, name string) error {
	_, err := p.run(ctx, nil, "delete", "pod", name, "--ignore-not-found", "--wait")
	return err
}

// status is how a step's container stands.
type status struct {
	Running    bool
	Done       bool
	Exit       int
	Why        string // of a container that waits, or ended badly
	Detail     string
	PodOver    bool   // the pod ended, whatever its containers say
	PodMessage string // why, or why it is not placed yet
}

func (p *Pods) status(ctx context.Context, name string, i int) (status, error) {
	out, err := p.run(ctx, nil, "get", "pod", name, "--output", "json")
	if err != nil {
		return status{}, err
	}
	type cstate struct {
		Name  string `json:"name"`
		State struct {
			Waiting    *struct{ Reason, Message string } `json:"waiting"`
			Running    *struct{}                         `json:"running"`
			Terminated *struct {
				ExitCode int    `json:"exitCode"`
				Reason   string `json:"reason"`
				Message  string `json:"message"`
			} `json:"terminated"`
		} `json:"state"`
	}
	var pod struct {
		Status struct {
			Phase, Reason, Message string
			Conditions             []struct{ Type, Status, Message string }
			InitContainerStatuses  []cstate `json:"initContainerStatuses"`
			ContainerStatuses      []cstate `json:"containerStatuses"`
		} `json:"status"`
	}
	if err := json.Unmarshal(out, &pod); err != nil {
		return status{}, err
	}
	var s status
	s.PodOver = pod.Status.Phase == "Failed" || pod.Status.Phase == "Succeeded"
	s.PodMessage = strings.TrimSpace(pod.Status.Reason + " " + pod.Status.Message)
	for _, c := range pod.Status.Conditions {
		if c.Type == "PodScheduled" && c.Status == "False" && s.PodMessage == "" {
			s.PodMessage = c.Message
		}
	}
	for _, c := range append(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses...) {
		if c.Name != container(i) {
			continue
		}
		switch {
		case c.State.Terminated != nil:
			s.Done, s.Exit, s.Why, s.Detail = true, c.State.Terminated.ExitCode, c.State.Terminated.Reason, c.State.Terminated.Message
		case c.State.Running != nil:
			s.Running = true
		case c.State.Waiting != nil:
			s.Why, s.Detail = c.State.Waiting.Reason, c.State.Waiting.Message
		}
	}
	return s, nil
}

// ended is a finished step's error, nil if it went well.
func (s status) ended() error {
	switch {
	case s.Exit == 0:
		return nil
	case s.Why == "OOMKilled":
		return errors.New("it ran out of memory")
	case s.Why != "" && s.Why != "Error":
		return fmt.Errorf("exit status %d: %s", s.Exit, strings.TrimSpace(s.Why+" "+s.Detail))
	}
	return fmt.Errorf("exit status %d", s.Exit)
}

// counter counts what goes to w.
type counter struct {
	w io.Writer
	n int
}

func (c *counter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += n
	return n, err
}

func (p *Pods) Step(ctx context.Context, name string, i int, out io.Writer) error {
	poll, patience := p.Poll, p.PullPatience
	if poll <= 0 {
		poll = time.Second
	}
	if patience <= 0 {
		patience = 2 * time.Minute
	}
	begun, told := time.Now(), false
	var badSince time.Time // of an image that cannot be pulled
	misses := 0
	read := false // its output was followed to the end
	seen := &counter{w: out}
	for {
		s, err := p.status(ctx, name, i)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			// The API may be away for a moment; a pod that is gone stays so.
			if misses++; misses > 10 {
				return err
			}
		case s.Done || s.Running:
			misses = 0
			if !read {
				args := []string{"logs", name, "--container", container(i), "--follow"}
				if seen.n > 0 {
					// The stream broke off while the step runs on: from here.
					args = append(args, "--since", "1s")
				}
				cmd := p.command(ctx, args...)
				cmd.Stdout = seen
				read = cmd.Run() == nil
			}
			if s.Done {
				return s.ended()
			}
		case s.PodOver:
			return fmt.Errorf("the build's pod ended before it: %s", s.PodMessage)
		case s.Why == "InvalidImageName" || s.Why == "CreateContainerConfigError" || s.Why == "CreateContainerError":
			return fmt.Errorf("%s: %s", s.Why, s.Detail)
		case s.Why == "ErrImagePull" || s.Why == "ImagePullBackOff":
			misses = 0
			if badSince.IsZero() {
				badSince = time.Now()
			}
			if time.Since(badSince) > patience {
				return fmt.Errorf("its image cannot be pulled: %s", s.Detail)
			}
		default:
			misses = 0
			if !told && time.Since(begun) > time.Minute && s.PodMessage != "" {
				told = true
				fmt.Fprintf(out, "waiting for a place to run: %s\n", s.PodMessage)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}
