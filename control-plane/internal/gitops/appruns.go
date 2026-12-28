package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/kube"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/textcut"
)

// An app counts as deployed once it runs, not once Kubernetes took it: a
// database without its password ended again and again, and its person was
// told that the app is live. Each sync looks at the apps deployed last,
// without holding up the rest. The feed gets the deploy when all of an
// app's containers stay up, or that it does not run, with the end of the
// failing one's log; when it runs after all, the feed gets that too.

const (
	// appStays is how long a container must have run to count: one that
	// ends as it starts is up for a moment each time.
	appStays = 10 * time.Second
	// appEnds is how often a container may end before the app does not run:
	// one that starts before its database is ready ends a few times.
	appEnds = 5
	// appGivesUp is how long an app may take: a large image is pulled, or
	// a machine boots.
	appGivesUp = 10 * time.Minute
	// appUnplaced is how long no machine may take its pod: its volumes are
	// made meanwhile, and the version before makes room.
	appUnplaced = 2 * time.Minute
)

// Starting is an app whose last deploy is not known to run yet.
type Starting struct {
	Since time.Time `json:"since"`
	How   string    `json:"how"`            // deployed, redeployed...
	Told  bool      `json:"told,omitempty"` // that it does not run
}

// lookApps looks once at each app of apps that is still starting.
func (c *Config) lookApps(ctx context.Context, apps map[string]App, now time.Time) {
	for key, a := range apps {
		if a.Starting == nil || a.Held != "" {
			continue
		}
		ns := render.NamespaceOf(a.Stack)
		out, err := c.Run(ctx, nil, nil, "kubectl", "get", "deployments,pods", "--namespace", ns, "--output", "json")
		if err != nil {
			log.Printf("apps: %s: does it run: %v", key, err)
			continue
		}
		runs, broken, err := appRuns(out, now)
		if err != nil {
			log.Printf("apps: %s: does it run: %v", key, err)
			continue
		}
		ev := events.Event{Kind: events.KindDeploy, Unit: a.Unit, Repo: a.Source, Commit: a.Commit,
			Link: "https://" + stack.Short(a.Stack) + "." + c.Domain, Key: "deploy:" + key + "@" + a.Commit + ":" + a.Spec}
		switch {
		case runs:
			ev.Status = events.StatusOK
			ev.Title = fmt.Sprintf("%s %s at %.7s as %s", a.Starting.How, key, a.Commit, a.Stack)
			log.Printf("apps: %s runs at %.12s", key, a.Commit)
			a.Starting = nil
		case a.Starting.Told:
			continue
		case broken.ends >= appEnds || (broken.unplaced != "" && broken.container == "" && now.Sub(a.Starting.Since) >= appUnplaced) || now.Sub(a.Starting.Since) >= appGivesUp:
			ev.Status = events.StatusFailed
			ev.Title = fmt.Sprintf("%s %s at %.7s, but it does not run", a.Starting.How, key, a.Commit)
			ev.Detail = broken.String()
			if broken.ends > 0 {
				if s := c.lastLog(ctx, ns, broken); s != "" {
					ev.Detail += "\n\nThe end of its log:\n" + textcut.To(s, 3000)
				}
			}
			log.Printf("apps: %s does not run at %.12s: %s", key, a.Commit, broken)
			a.Starting = &Starting{Since: a.Starting.Since, How: a.Starting.How, Told: true}
		default:
			continue
		}
		apps[key] = a
		c.record(ctx, ev)
	}
}

// lastLog is the end of the log of b's last run, or of the one before when
// it has just begun again; "" when neither is kept. Kubernetes soon drops the
// one before, and kubectl then says so in the log's place, without an error.
func (c *Config) lastLog(ctx context.Context, ns string, b brokenContainer) string {
	args := []string{"logs", b.pod, "--container", b.container, "--namespace", ns, "--tail", "20"}
	for _, more := range [][]string{nil, {"--previous"}} {
		out, err := c.Run(ctx, nil, nil, "kubectl", append(slices.Clone(args), more...)...)
		if s := strings.TrimSpace(string(out)); err == nil && s != "" && !strings.HasPrefix(s, "unable to retrieve container logs") {
			return s
		}
	}
	return ""
}

// brokenContainer is what keeps an app from running, the container that
// ended most often first.
type brokenContainer struct {
	pod, container string
	ends           int
	why            string
	unplaced       string // why no machine takes the pod
}

func (b brokenContainer) String() string {
	switch {
	case b.container == "" && b.unplaced != "":
		return "It cannot start: " + b.unplaced
	case b.container == "":
		return "Not all of its services came up."
	case b.ends > 0:
		return fmt.Sprintf("%s does not stay up: it ended %d times, the last time with %s.", b.container, b.ends, b.why)
	case b.why != "":
		return fmt.Sprintf("%s did not start: %s.", b.container, b.why)
	}
	return b.container + " started, but is not ready."
}

// appRuns reads list, an app's Deployments and pods as kubectl's JSON, and
// tells whether all of it runs and stays up, and else what does not.
func appRuns(list []byte, now time.Time) (bool, brokenContainer, error) {
	var l struct {
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name            string     `json:"name"`
				Generation      int64      `json:"generation"`
				Deletion        *time.Time `json:"deletionTimestamp"`
				OwnerReferences []struct {
					Kind string `json:"kind"`
				} `json:"ownerReferences"`
			} `json:"metadata"`
			Spec struct {
				Replicas *int `json:"replicas"`
			} `json:"spec"`
			Status struct {
				ObservedGeneration int64            `json:"observedGeneration"`
				Replicas           int              `json:"replicas"`
				Updated            int              `json:"updatedReplicas"`
				Available          int              `json:"availableReplicas"`
				Phase              string           `json:"phase"`
				Conditions         []kube.Condition `json:"conditions"`
				Containers         []struct {
					Name     string `json:"name"`
					Ready    bool   `json:"ready"`
					Restarts int    `json:"restartCount"`
					State    struct {
						Running *struct {
							StartedAt time.Time `json:"startedAt"`
						} `json:"running"`
						Waiting *struct {
							Reason  string `json:"reason"`
							Message string `json:"message"`
						} `json:"waiting"`
						Terminated *ended `json:"terminated"`
					} `json:"state"`
					Last struct {
						Terminated *ended `json:"terminated"`
					} `json:"lastState"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(list, &l); err != nil {
		return false, brokenContainer{}, fmt.Errorf("kubectl get deployments,pods: %w", err)
	}
	runs, seen := true, false
	var worst brokenContainer
	for _, i := range l.Items {
		if i.Kind == "Deployment" {
			seen = true
			want := 1
			if i.Spec.Replicas != nil {
				want = *i.Spec.Replicas
			}
			runs = runs && i.Status.ObservedGeneration >= i.Metadata.Generation && i.Status.Updated >= want && i.Status.Available >= want && i.Status.Replicas <= want
			continue
		}
		// A job's pods end, and the ones an update replaces go. One that failed
		// is over for good, such as those of before the machine restarted: its
		// Deployment makes another, and counts it above.
		if i.Metadata.Deletion != nil || i.Status.Phase == "Succeeded" || i.Status.Phase == "Failed" || slices.ContainsFunc(i.Metadata.OwnerReferences, func(o struct {
			Kind string `json:"kind"`
		}) bool {
			return o.Kind == "Job"
		}) {
			continue
		}
		seen = true
		if len(i.Status.Containers) == 0 {
			runs = false
			if why := kube.Unplaced(i.Status.Conditions); why != "" && worst.container == "" {
				worst.pod, worst.unplaced = i.Metadata.Name, why
			}
		}
		for _, s := range i.Status.Containers {
			if s.Ready && s.State.Running != nil && now.Sub(s.State.Running.StartedAt) >= appStays {
				continue
			}
			runs = false
			b := brokenContainer{pod: i.Metadata.Name, container: s.Name}
			last := s.Last.Terminated
			if s.State.Terminated != nil {
				last = s.State.Terminated
			}
			switch {
			case last != nil:
				b.ends = max(s.Restarts, 1)
				b.why = fmt.Sprintf("exit code %d", last.ExitCode)
				if last.Reason == "OOMKilled" {
					b.why = "more memory than it may use (OOMKilled)"
				}
			case s.State.Waiting != nil:
				b.why = s.State.Waiting.Reason
				if m := strings.TrimSpace(s.State.Waiting.Message); m != "" {
					b.why += ", " + textcut.To(m, 300)
				}
			}
			if worst.container == "" || b.ends > worst.ends {
				worst = b
			}
		}
	}
	return runs && seen, worst, nil
}

type ended struct {
	ExitCode int    `json:"exitCode"`
	Reason   string `json:"reason"`
}
