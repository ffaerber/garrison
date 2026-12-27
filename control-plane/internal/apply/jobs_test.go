package apply

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// jobsFake is fake with Jobs: status is what `kubectl get job` prints of
// each, by Job name; rollout fails the rollout's wait.
type jobsFake struct {
	*fake
	status  map[string]string
	rollout error
}

func (f *jobsFake) run(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
	out, err := f.fake.run(ctx, env, stdin, name, args...)
	call := name + " " + strings.Join(args, " ")
	switch {
	case strings.HasPrefix(call, "kubectl get job "):
		return []byte(f.status[args[2]]), nil
	case strings.HasPrefix(call, "kubectl logs job/"):
		return []byte("log of " + strings.TrimPrefix(args[1], "job/")), nil
	case strings.HasPrefix(call, "kubectl rollout status"):
		return nil, f.rollout
	}
	return out, err
}

func webapp(t *testing.T) *stack.Stack {
	t.Helper()
	data, err := os.ReadFile("../stack/testdata/webapp.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// index of the first call that starts with prefix, -1 if none.
func indexOf(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

const (
	done   = "1|Complete=True:;"
	failed = "|Failed=True:BackoffLimitExceeded;"
)

// TestDeployRunsTheJobsAroundTheRollout: on a redeploy the job before runs
// before the new version is applied, the one after once it rolled out; a
// job that fails before stops the deploy, and nothing is applied.
func TestDeployRunsTheJobsAroundTheRollout(t *testing.T) {
	JobPoll = time.Millisecond
	s := webapp(t)
	o := render.Options{Environment: "main", Domain: "example.com", Commit: "0123456789abcdef"}
	f := &jobsFake{fake: &fake{have: map[string]bool{}, secrets: map[string]string{}, stdin: map[string]string{}},
		status: map[string]string{"job-schema": done, "job-reindex": done}}
	var ran []JobRun
	if err := Deploy(context.Background(), f.run, s, o, Jobs{Report: func(r JobRun) { ran = append(ran, r) }}); err != nil {
		t.Fatal(err)
	}
	apply := indexOf(f.calls, "kubectl apply --namespace app-bakery-shop --filename - --prune")
	rollout := indexOf(f.calls, "kubectl rollout status deployment/api --namespace app-bakery-shop")
	reindex := indexOf(f.calls, "kubectl delete job job-reindex")
	before := indexOf(f.calls, "kubectl delete job job-schema --namespace app-bakery-shop --ignore-not-found")
	if before < 0 || apply < 0 || rollout < 0 || reindex < 0 || !(before < apply && apply < rollout && rollout < reindex) {
		t.Errorf("not in the order schema, apply, rollout, reindex (%d %d %d %d):\n%s", before, apply, rollout, reindex, strings.Join(f.calls, "\n"))
	}
	if len(ran) != 2 || ran[0].Name != "schema" || ran[0].When != "before" || ran[1].Name != "reindex" || ran[1].When != "after" ||
		ran[0].Log != "log of job-schema" || ran[0].Err != nil {
		t.Errorf("reported %+v", ran)
	}
	// The Job runs the new version's image, with the job's command.
	manifest := ""
	for i, c := range f.calls {
		if c == "kubectl apply --namespace app-bakery-shop --filename -" && strings.Contains(f.stdins[i], "job-schema") {
			manifest = f.stdins[i]
		}
	}
	for _, want := range []string{"kind: Job", "image: git.garrison.example.com/bakery/shop-api:0123456789ab", "- migrate", "restartPolicy: Never", "backoffLimit: 1", "activeDeadlineSeconds: 600"} {
		if !strings.Contains(manifest, want) {
			t.Errorf("the job's manifest lacks %q:\n%s", want, manifest)
		}
	}

	// The job before fails: the new version is not applied; its log is told.
	f = &jobsFake{fake: &fake{have: map[string]bool{}, secrets: map[string]string{}, stdin: map[string]string{}},
		status: map[string]string{"job-schema": failed}}
	ran = nil
	err := Deploy(context.Background(), f.run, s, o, Jobs{Report: func(r JobRun) { ran = append(ran, r) }})
	var jobErr *JobError
	if !errors.As(err, &jobErr) || jobErr.Name != "schema" {
		t.Fatalf("err = %v, want the job schema's", err)
	}
	if indexOf(f.calls, "kubectl apply --namespace app-bakery-shop --filename - --prune") >= 0 {
		t.Errorf("the new version was applied after its job failed:\n%s", strings.Join(f.calls, "\n"))
	}
	if len(ran) != 1 || ran[0].Err == nil || ran[0].Log != "log of job-schema" {
		t.Errorf("reported %+v", ran)
	}

	// The version rolled out, the job after fails: an AfterError.
	f = &jobsFake{fake: &fake{have: map[string]bool{}, secrets: map[string]string{}, stdin: map[string]string{}},
		status: map[string]string{"job-schema": done, "job-reindex": failed}}
	var after *AfterError
	if err := Deploy(context.Background(), f.run, s, o, Jobs{}); !errors.As(err, &after) {
		t.Errorf("err = %v, want an AfterError", err)
	}
}

// TestAFirstDeployStartsTheStackBeforeItsJob: on an environment's first
// deploy, its database must run for the job before, which may try again
// while it starts.
func TestAFirstDeployStartsTheStackBeforeItsJob(t *testing.T) {
	JobPoll = time.Millisecond
	s := webapp(t)
	o := render.Options{Environment: "main", Domain: "example.com", Commit: "0123456789abcdef"}
	f := &jobsFake{fake: &fake{have: map[string]bool{}, secrets: map[string]string{}, stdin: map[string]string{}},
		status: map[string]string{"job-schema": done, "job-reindex": done}}
	if err := Deploy(context.Background(), f.run, s, o, Jobs{First: true}); err != nil {
		t.Fatal(err)
	}
	apply := indexOf(f.calls, "kubectl apply --namespace app-bakery-shop --filename - --prune")
	before := indexOf(f.calls, "kubectl delete job job-schema")
	if apply < 0 || before < apply {
		t.Errorf("the job ran before the stack was applied:\n%s", strings.Join(f.calls, "\n"))
	}
	for i, c := range f.calls {
		if c == "kubectl apply --namespace app-bakery-shop --filename -" && strings.Contains(f.stdins[i], "job-schema") && !strings.Contains(f.stdins[i], "backoffLimit: 5") {
			t.Errorf("a first deploy's job does not try again:\n%s", f.stdins[i])
		}
	}
	// Stack, as a restore or a move deploys, runs no job.
	f = &jobsFake{fake: &fake{have: map[string]bool{}, secrets: map[string]string{}, stdin: map[string]string{}}, status: map[string]string{}}
	if err := Stack(context.Background(), f.run, s, o); err != nil {
		t.Fatal(err)
	}
	if i := indexOf(f.calls, "kubectl delete job"); i >= 0 {
		t.Errorf("Stack ran a job: %s", f.calls[i])
	}
}
