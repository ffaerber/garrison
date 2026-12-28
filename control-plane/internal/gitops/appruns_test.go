package gitops

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// appPods is an app of a Deployment web and one pod of it, whose container
// state is as given, as kubectl prints them.
func appPods(available int, container string) string {
	return fmt.Sprintf(`{"items": [
  {"kind": "Deployment", "metadata": {"name": "web", "generation": 2}, "spec": {"replicas": 1}, "status": {"observedGeneration": 2, "replicas": 1, "updatedReplicas": 1, "availableReplicas": %d}},
  {"kind": "Pod", "metadata": {"name": "job-1", "ownerReferences": [{"kind": "Job"}]}, "status": {"phase": "Failed"}},
  {"kind": "Pod", "metadata": {"name": "web-1"}, "status": {"phase": "Running", "containerStatuses": [%s]}}]}`, available, container)
}

func upSince(t time.Time) string {
	return `{"name": "web", "ready": true, "state": {"running": {"startedAt": "` + t.UTC().Format(time.RFC3339) + `"}}}`
}

const (
	crashing = `{"name": "web", "ready": false, "restartCount": 5, "state": {"waiting": {"reason": "CrashLoopBackOff", "message": "back-off"}}, "lastState": {"terminated": {"exitCode": 1, "reason": "Error"}}}`
	noImage  = `{"name": "web", "ready": false, "state": {"waiting": {"reason": "ImagePullBackOff", "message": "no such image"}}}`
)

// An app is told of once it stays up, or once as not running, with the end
// of its log, and again when it runs after all.
func TestAnAppIsDeployedOnceItRuns(t *testing.T) {
	now := time.Now()
	c, _ := setup(t)
	seen := &feed{}
	c.Events = seen
	pods := ""
	c.Run = func(_ context.Context, _ []string, _ []byte, _ string, args ...string) ([]byte, error) {
		if args[0] == "logs" {
			if args[len(args)-1] != "--previous" {
				return []byte("unable to retrieve container logs for containerd://0f6e"), nil
			}
			return []byte("no password\n"), nil
		}
		return []byte(pods), nil
	}
	apps := map[string]App{"lab/web@main": {Unit: "lab", Stack: "web.lab", Commit: "abcdef0123", Starting: &Starting{Since: now, How: "deployed"}}}
	look := func(at time.Time, list string, want int) events.Event {
		t.Helper()
		pods = list
		c.lookApps(context.Background(), apps, at)
		if len(seen.events) != want {
			t.Fatalf("%d events, want %d: %+v", len(seen.events), want, seen.events)
		}
		if want == 0 {
			return events.Event{}
		}
		return seen.events[want-1]
	}
	look(now, appPods(1, upSince(now.Add(-2*time.Second))), 0) // up a moment
	look(now, appPods(0, strings.Replace(crashing, ": 5", ": 2", 1)), 0)
	look(now, appPods(0, noImage), 0)
	if e := look(now, appPods(0, crashing), 1); e.Status != events.StatusFailed || e.Title != "deployed lab/web@main at abcdef0, but it does not run" ||
		!strings.HasPrefix(e.Detail, "web does not stay up: it ended 5 times, the last time with exit code 1.") || !strings.Contains(e.Detail, "no password") {
		t.Errorf("crashing: %+v", e)
	}
	look(now.Add(time.Hour), appPods(0, crashing), 1) // told once
	if e := look(now, appPods(1, upSince(now.Add(-time.Minute))), 2); e.Status != events.StatusOK || e.Title != "deployed lab/web@main at abcdef0 as web.lab" || e.Link == "" {
		t.Errorf("runs: %+v", e)
	}
	look(now, appPods(0, crashing), 2) // from here on it is the alerts'

	apps["lab/web@main"] = App{Unit: "lab", Stack: "web.lab", Commit: "abcdef0123", Starting: &Starting{Since: now.Add(-appGivesUp), How: "deployed"}}
	if e := look(now, appPods(0, noImage), 3); !strings.Contains(e.Detail, "web did not start: ImagePullBackOff, no such image.") {
		t.Errorf("no image: %+v", e)
	}
}

// The pods a restart of the machine ended stay listed on Talos beside those
// that took their place; they say nothing of the app.
func TestAnAppRunsBesideThePodsOfBeforeARestart(t *testing.T) {
	now := time.Now()
	list := appPods(1, upSince(now.Add(-time.Minute)))
	dead := `{"kind": "Pod", "metadata": {"name": "web-old", "ownerReferences": [{"kind": "ReplicaSet"}]}, "status": {"phase": "Failed", "reason": "Terminated",
		"containerStatuses": [{"name": "web", "ready": false, "state": {"terminated": {"exitCode": 137, "reason": "Error"}}}]}}`
	i := strings.LastIndex(list, "]")
	if runs, broken, err := appRuns([]byte(list[:i]+", "+dead+list[i:]), now); err != nil || !runs {
		t.Errorf("runs=%t, broken=%+v, %v", runs, broken, err)
	}
}

// An app that no machine has the memory for says so, and soon: it waited ten
// minutes and then only "not all of its services came up".
func TestAnAppNoMachineTakes(t *testing.T) {
	list := `{"items": [
  {"kind": "Deployment", "metadata": {"name": "web", "generation": 1}, "spec": {"replicas": 1}, "status": {"observedGeneration": 1, "replicas": 1, "updatedReplicas": 1}},
  {"kind": "Pod", "metadata": {"name": "web-1"}, "status": {"phase": "Pending", "conditions": [{"type": "PodScheduled", "status": "False", "message": "0/1 nodes are available: 1 Insufficient memory. preemption: none."}]}}]}`
	runs, broken, err := appRuns([]byte(list), time.Now())
	if err != nil || runs || !strings.Contains(broken.String(), "as much memory free as it asks for") {
		t.Errorf("runs=%t, %q, %v", runs, broken, err)
	}
}
