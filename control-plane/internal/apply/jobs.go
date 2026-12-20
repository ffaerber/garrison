package apply

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// Jobs are how Deploy runs a stack's jobs (stack.Job): First is an
// environment's first deploy; Report hears of each job that ran.
type Jobs struct {
	First  bool
	Report func(JobRun)
}

// JobRun is what a job did: its name, before or after the rollout, how
// long it took, the end of its log, and its error if it failed.
type JobRun struct {
	Name, When string
	Took       time.Duration
	Log        string
	Err        error
}

// JobError is a job that failed; one before the rollout stopped it.
type JobError struct {
	Name, When string
	Err        error
}

func (e *JobError) Error() string { return fmt.Sprintf("job %s (%s): %v", e.Name, e.When, e.Err) }
func (e *JobError) Unwrap() error { return e.Err }

// AfterError is a Deploy's error after the new version rolled out: it is
// running, and what failed was its waiting to be ready or a job after it.
type AfterError struct{ Err error }

func (e *AfterError) Error() string { return e.Err.Error() }
func (e *AfterError) Unwrap() error { return e.Err }

// Deploy applies an environment of a stack as Stack does, with its jobs:
// those before the rollout once its secrets and volumes are there, and
// before the new version is applied, so a failing one leaves the old
// version running (on a first deploy, once the stack is applied, as its
// database must run for them); those after once every service rolled out.
// An error after the rollout is an AfterError.
func Deploy(ctx context.Context, run Runner, s *stack.Stack, o render.Options, jobs Jobs) error {
	return stackWith(ctx, run, s, o, &jobs)
}

// run runs the stack's jobs before (after false) or after the rollout, in
// name order, stopping at the first that fails.
func (j *Jobs) run(ctx context.Context, run Runner, s *stack.Stack, o render.Options, after bool, tries int) error {
	when := stack.JobBefore
	if after {
		when = stack.JobAfter
	}
	for _, name := range s.JobNames(after) {
		started := time.Now()
		log, err := RunJob(ctx, run, s, o, name, s.Jobs[name], tries)
		if j.Report != nil {
			j.Report(JobRun{Name: name, When: when, Took: time.Since(started), Log: log, Err: err})
		}
		if err != nil {
			return &JobError{Name: name, When: when, Err: err}
		}
	}
	return nil
}

// JobPoll is how often RunJob looks at its Job.
var JobPoll = 3 * time.Second

// RunJob runs a job in an environment of s once, as a Kubernetes Job made
// anew, and waits for it to succeed or fail, at most its deadline (and a
// minute for its pod to be made). It returns the end of its log.
func RunJob(ctx context.Context, run Runner, s *stack.Stack, o render.Options, name string, j stack.Job, tries int) (string, error) {
	manifest, err := render.Job(s, o, name, j, tries)
	if err != nil {
		return "", err
	}
	ns, job := render.Namespace(s, o.Environment), render.JobName(name)
	// A Job cannot be changed: the last run's goes first, with its pods.
	if _, err := run(ctx, nil, nil, "kubectl", "delete", "job", job, "--namespace", ns, "--ignore-not-found", "--wait=true"); err != nil {
		return "", err
	}
	if _, err := run(ctx, nil, manifest, "kubectl", "apply", "--namespace", ns, "--filename", "-"); err != nil {
		return "", err
	}
	logs := func() string {
		out, _ := run(ctx, nil, nil, "kubectl", "logs", "job/"+job, "--namespace", ns, "--tail", "50")
		return strings.TrimSpace(string(out))
	}
	deadline := time.Now().Add(j.Deadline() + time.Minute)
	for {
		out, err := run(ctx, nil, nil, "kubectl", "get", "job", job, "--namespace", ns, "--output",
			`jsonpath={.status.succeeded}|{range .status.conditions[*]}{.type}={.status}:{.reason};{end}`)
		if err == nil {
			succeeded, conditions, _ := strings.Cut(strings.TrimSpace(string(out)), "|")
			switch {
			case succeeded != "" && succeeded != "0":
				return logs(), nil
			case strings.Contains(conditions, "Failed=True"):
				why := "it failed"
				if i := strings.Index(conditions, "Failed=True:"); i >= 0 {
					reason, _, _ := strings.Cut(conditions[i+len("Failed=True:"):], ";")
					if reason == "DeadlineExceeded" {
						why = "it took longer than " + j.Deadline().String()
					} else if reason != "" {
						why = "it failed (" + reason + ")"
					}
				}
				return logs(), errors.New(why)
			}
		}
		if time.Now().After(deadline) {
			return logs(), fmt.Errorf("it did not end within %s", j.Deadline()+time.Minute)
		}
		select {
		case <-ctx.Done():
			return logs(), ctx.Err()
		case <-time.After(JobPoll):
		}
	}
}

// rolledOut waits until every Deployment of the stack's environment has
// rolled out, its copies of the new version ready.
func rolledOut(ctx context.Context, run Runner, s *stack.Stack, ns string) error {
	for _, name := range s.ServiceNames() {
		if s.Services[name].VM != nil {
			continue
		}
		if out, err := run(ctx, nil, nil, "kubectl", "rollout", "status", "deployment/"+name, "--namespace", ns, "--timeout", "10m"); err != nil {
			return fmt.Errorf("%s: %v %s", name, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
