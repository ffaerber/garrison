// Package health tells Prometheus how the workloads are doing, which the
// kubelet's container metrics cannot: they see only running containers, so
// an app that exits at start hardly shows. Its metrics come from the
// Kubernetes API, per Deployment, StatefulSet and DaemonSet, with the unit,
// app and environment the deployer labels each app with; the platform's
// own workloads, in the namespace garrison, count as the unit garrison.
package health

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/system"
)

// Kubernetes reads workloads and pods with kubectl, as the deployer's
// service account.
type Kubernetes struct {
	Run apply.Runner
	Now func() time.Time

	mu       sync.Mutex
	restarts map[string]*restarts // by namespace/pod/container
	// More, if set, gives more lines for /metrics, in Prometheus's text
	// format: the deployer's upkeep freshness.
	More func() string
}

// restarts is what is known of one container's failures. Kubernetes
// restarts a failing container in the same pod and keeps only its last
// exit, so the failures are counted as its restart count grows.
type restarts struct {
	count  int         // its restart count, when last seen
	failed []time.Time // its failures within Window
}

// Window is how far back failed containers count.
const Window = 10 * time.Minute

// Settle is how long after a machine became ready, or its kubelet started
// (a quick reboot leaves Ready alone), its containers' failures
// do not count: after a boot, some start before what they need (OpenEBS's
// sidecars before its plugin's socket) and fail a few times on the way up.
// A reboot is no failure (docs/stories.md, S6), and raises no alert.
const Settle = 5 * time.Minute

// Service is one workload's health. The names are those Swarm's had:
// Desired and Running are pods, Failed the containers that ended in an
// error within Window.
type Service struct {
	Unit, App, Environment, Stack, Service string
	Desired, Running, Failed               int
	Namespace                              string
	Pods                                   []string // their names
	Images                                 []string // its containers' images
}

type object struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		// Of a workload: its pods' containers.
		Template struct {
			Spec struct {
				Containers []struct {
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
		// Of a pod: the machine it runs on.
		NodeName string `json:"nodeName"`
		// Of an Ingress:
		Rules []struct {
			Host string `json:"host"`
			HTTP struct {
				Paths []struct {
					Backend struct {
						Service struct {
							Name string `json:"name"`
							Port struct {
								Name   string `json:"name"`
								Number int    `json:"number"`
							} `json:"port"`
						} `json:"service"`
					} `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
		Replicas *int `json:"replicas"`
		Selector struct {
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"selector"`
	} `json:"spec"`
	Status struct {
		// Of a node: Ready's last change is when it came up.
		Conditions []struct {
			Type               string    `json:"type"`
			Status             string    `json:"status"`
			LastTransitionTime time.Time `json:"lastTransitionTime"`
		} `json:"conditions"`
		DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		// Of a pod:
		Phase             string `json:"phase"`
		Reason            string `json:"reason"`
		ContainerStatuses []struct {
			Name         string `json:"name"`
			Ready        bool   `json:"ready"`
			RestartCount int    `json:"restartCount"`
			LastState    struct {
				Terminated *struct {
					ExitCode   int       `json:"exitCode"`
					Reason     string    `json:"reason"`
					FinishedAt time.Time `json:"finishedAt"`
				} `json:"terminated"`
			} `json:"lastState"`
			State struct {
				Terminated *struct {
					ExitCode   int       `json:"exitCode"`
					Reason     string    `json:"reason"`
					FinishedAt time.Time `json:"finishedAt"`
				} `json:"terminated"`
			} `json:"state"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

func (k *Kubernetes) list(ctx context.Context, kinds string) ([]object, error) {
	out, err := k.Run(ctx, nil, nil, "kubectl", "get", kinds, "--all-namespaces", "--output", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []object `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("kubectl get %s: %w", kinds, err)
	}
	return l.Items, nil
}

// kubeletStarts is when each machine's kubelet last started ("Starting",
// an event of the kubelet on its Node, kept an hour), by machine; none if
// they cannot be read.
func (k *Kubernetes) kubeletStarts(ctx context.Context) map[string]time.Time {
	out, err := k.Run(ctx, nil, nil, "kubectl", "get", "events", "--namespace", "default",
		"--field-selector", "involvedObject.kind=Node,reason=Starting", "--output", "json")
	if err != nil {
		return nil
	}
	var l struct {
		Items []struct {
			InvolvedObject struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"involvedObject"`
			Reason string `json:"reason"`
			Source struct {
				Component string `json:"component"`
			} `json:"source"`
			LastTimestamp time.Time `json:"lastTimestamp"`
		} `json:"items"`
	}
	if json.Unmarshal(out, &l) != nil {
		return nil
	}
	starts := map[string]time.Time{}
	for _, e := range l.Items {
		if e.InvolvedObject.Kind == "Node" && e.Reason == "Starting" && e.Source.Component == "kubelet" && e.LastTimestamp.After(starts[e.InvolvedObject.Name]) {
			starts[e.InvolvedObject.Name] = e.LastTimestamp
		}
	}
	return starts
}

// Sandbox is an agent's sandbox, a pod of its own (garrison.sandbox), and
// whom it works for: its annotations, which keep what labels cannot hold.
type Sandbox struct {
	Namespace, Pod, Unit, Agent, Person, Chat string
}

// Route is how Traefik names the service of an app's Ingress in its
// metrics (<namespace>-<service>-<port>@kubernetes), and whose app it is.
type Route struct {
	Traefik, Unit, App, Environment, Stack string
}

// Services reads every workload's health.
func (k *Kubernetes) Services(ctx context.Context) ([]Service, error) {
	svcs, _, err := k.collect(ctx)
	return svcs, err
}

// routes lists the apps' routes, from their Ingress objects.
func (k *Kubernetes) routes(ctx context.Context) ([]Route, error) {
	ingresses, err := k.list(ctx, "ingresses")
	if err != nil {
		return nil, err
	}
	var out []Route
	for _, in := range ingresses {
		l := in.Metadata.Labels
		if l[render.LabelUnit] == "" {
			continue // the platform's own
		}
		for _, r := range in.Spec.Rules {
			for _, p := range r.HTTP.Paths {
				b := p.Backend.Service
				port := b.Port.Name
				if port == "" {
					port = fmt.Sprint(b.Port.Number)
				}
				out = append(out, Route{Traefik: in.Metadata.Namespace + "-" + b.Name + "-" + port + "@kubernetes",
					Unit: l[render.LabelUnit], App: l[render.LabelApp], Environment: l[render.LabelEnvironment], Stack: l[system.StackLabel]})
			}
		}
	}
	return out, nil
}

// collect reads every workload's health, and the sandboxes.
func (k *Kubernetes) collect(ctx context.Context) ([]Service, []Sandbox, error) {
	workloads, err := k.list(ctx, "deployments,statefulsets,daemonsets")
	if err != nil {
		return nil, nil, err
	}
	// When each machine became ready; without them, every failure counts.
	nodeReady := map[string]time.Time{}
	if nodes, err := k.list(ctx, "nodes"); err == nil {
		for _, n := range nodes {
			for _, c := range n.Status.Conditions {
				if c.Type == "Ready" && c.Status == "True" {
					nodeReady[n.Metadata.Name] = c.LastTransitionTime
				}
			}
		}
	}
	// A reboot quicker than Kubernetes notices leaves Ready true all along,
	// from long before: the kubelet's own start, an event on its node, is
	// when it came up again.
	for name, at := range k.kubeletStarts(ctx) {
		if at.After(nodeReady[name]) {
			nodeReady[name] = at
		}
	}
	pods, err := k.list(ctx, "pods")
	if err != nil {
		return nil, nil, err
	}
	var sandboxes []Sandbox
	for _, p := range pods {
		if p.Metadata.Labels["garrison.sandbox"] != "true" || p.Status.Phase != "Running" {
			continue
		}
		a := p.Metadata.Annotations
		sandboxes = append(sandboxes, Sandbox{Namespace: p.Metadata.Namespace, Pod: p.Metadata.Name,
			Unit: a["garrison.unit"], Agent: a["garrison.agent"], Person: a["garrison.person"], Chat: a["garrison.chat"]})
	}
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	seen := map[string]bool{}
	var res []Service
	for _, w := range workloads {
		l := w.Metadata.Labels
		stack := l[system.StackLabel]
		if stack == "" && l[render.LabelUnit] == "" {
			continue // Kubernetes's own, such as CoreDNS
		}
		h := Service{Unit: l[render.LabelUnit], App: l[render.LabelApp], Environment: l[render.LabelEnvironment], Stack: stack,
			Service: w.Metadata.Name, Namespace: w.Metadata.Namespace}
		if h.Unit == "" {
			// The platform's own stacks: postgres, keycloak, control-plane ...
			h.Unit, h.App, h.Environment = agents.PlatformUnit, stack, "main"
		} else {
			// An app's service is <stack>_<service>, as the gateway's tools,
			// the alerts and the feed name it: each environment is a
			// namespace, so the name alone says nothing of whose it is.
			h.Service = stack + "_" + w.Metadata.Name
		}
		for _, c := range w.Spec.Template.Spec.Containers {
			h.Images = append(h.Images, c.Image)
		}
		h.Desired = 1
		if w.Spec.Replicas != nil {
			h.Desired = *w.Spec.Replicas
		}
		if w.Kind == "DaemonSet" {
			h.Desired = w.Status.DesiredNumberScheduled
		}
		for _, p := range pods {
			if p.Metadata.Namespace != w.Metadata.Namespace || !selects(w.Spec.Selector.MatchLabels, p.Metadata.Labels) {
				continue
			}
			// Ended as its machine restarted (Talos) and replaced since; it
			// stays listed, and is no failure.
			if p.Status.Phase == "Failed" && p.Status.Reason == "Terminated" {
				continue
			}
			h.Pods = append(h.Pods, p.Metadata.Name)
			ready := p.Status.Phase == "Running" && len(p.Status.ContainerStatuses) > 0
			for _, c := range p.Status.ContainerStatuses {
				ready = ready && c.Ready
				h.Failed += k.failures(p.Metadata.Namespace+"/"+p.Metadata.Name+"/"+c.Name, c.RestartCount,
					c.LastState.Terminated, c.State.Terminated, now, nodeReady[p.Spec.NodeName].Add(Settle), seen)
			}
			if ready {
				h.Running++
			}
		}
		res = append(res, h)
	}
	k.forget(seen)
	sort.Slice(res, func(i, j int) bool { return res[i].Service < res[j].Service })
	return res, sandboxes, nil
}

// terminated is how a container last ended.
type terminated = struct {
	ExitCode   int       `json:"exitCode"`
	Reason     string    `json:"reason"`
	FinishedAt time.Time `json:"finishedAt"`
}

// failedEnd tells whether t is an end in an error of the container's own:
// one that ended because its machine went down (a reboot) has the reason
// Unknown, and is none, or every pod would raise an alert after a reboot.
func failedEnd(t *terminated) bool {
	return t != nil && t.ExitCode != 0 && t.Reason != "Unknown"
}

// failures counts the container key's failures within Window, from what
// it shows now (restartCount, its last and current termination) and what
// was seen of it before. The first time, only the terminations it shows
// count; after that, each restart after an error counts, at the time it is
// seen, so none is lost between two looks. Failures before settled (its
// machine's first minutes, Settle) count only once it fails after them
// too: one that comes up with its machine is no failure, but one that
// keeps failing is, and Kubernetes's growing wait between restarts (up
// to five minutes) would otherwise leave too few failures after them to
// raise ServiceFailing for a quarter of an hour.
func (k *Kubernetes) failures(key string, count int, last, current *terminated, now, settled time.Time, seen map[string]bool) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.restarts == nil {
		k.restarts = map[string]*restarts{}
	}
	seen[key] = true
	r, known := k.restarts[key]
	if !known {
		r = &restarts{count: count}
		k.restarts[key] = r
		for _, t := range []*terminated{last, current} {
			if failedEnd(t) {
				r.failed = append(r.failed, t.FinishedAt)
			}
		}
	} else {
		if count > r.count && failedEnd(last) {
			for i := r.count; i < count; i++ {
				r.failed = append(r.failed, now)
			}
		}
		r.count = count
	}
	kept, later := r.failed[:0], false
	for _, t := range r.failed {
		if now.Sub(t) < Window {
			kept = append(kept, t)
			later = later || !t.Before(settled)
		}
	}
	r.failed = kept
	if !later {
		return 0
	}
	return len(kept)
}

// forget drops the containers not seen this time: their pods are gone.
func (k *Kubernetes) forget(seen map[string]bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key := range k.restarts {
		if !seen[key] {
			delete(k.restarts, key)
		}
	}
}

// selects tells whether a selector's labels are all among labels.
func selects(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// Handler serves the metrics in Prometheus's text format.
func (k *Kubernetes) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svcs, sandboxes, err := k.collect(r.Context())
		var routes []Route
		if err == nil {
			routes, err = k.routes(r.Context())
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		var b strings.Builder
		up := 1
		if err != nil {
			up = 0
			fmt.Fprintf(&b, "# %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		}
		b.WriteString("# HELP garrison_cluster_up Whether the Kubernetes API answered.\n# TYPE garrison_cluster_up gauge\n")
		fmt.Fprintf(&b, "garrison_cluster_up %d\n", up)
		if k.More != nil {
			b.WriteString(k.More())
		}
		for _, m := range []struct {
			name, help string
			v          func(Service) int
		}{
			{"garrison_service_replicas_desired", "Pods the workload wants.", func(s Service) int { return s.Desired }},
			{"garrison_service_replicas_running", "Pods that are running and ready.", func(s Service) int { return s.Running }},
			{"garrison_service_failed_tasks", fmt.Sprintf("Containers that ended in an error in the last %s.", Window), func(s Service) int { return s.Failed }},
		} {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", m.name, m.help, m.name)
			for _, s := range svcs {
				fmt.Fprintf(&b, "%s{unit=%q,app=%q,environment=%q,stack=%q,service=%q} %d\n",
					m.name, s.Unit, s.App, s.Environment, s.Stack, s.Service, m.v(s))
			}
		}
		// The kubelet's container metrics name only namespace and pod; joined
		// with this (* on (namespace, pod) group_left (stack, service) ...),
		// they get the unit, stack and service a pod belongs to.
		b.WriteString("# HELP garrison_pod_info A workload's pod, by namespace and name; always 1.\n# TYPE garrison_pod_info gauge\n")
		for _, s := range svcs {
			for _, p := range s.Pods {
				fmt.Fprintf(&b, "garrison_pod_info{namespace=%q,pod=%q,unit=%q,app=%q,environment=%q,stack=%q,service=%q} 1\n",
					s.Namespace, p, s.Unit, s.App, s.Environment, s.Stack, s.Service)
			}
		}
		// Traefik's metrics name a route's service as Traefik does; joined
		// with this (* on (service) group_left (stack, unit, app, environment)),
		// they name its app. The alert HighErrorRate does so.
		b.WriteString("# HELP garrison_route_info An app's route, as Traefik names its service; always 1.\n# TYPE garrison_route_info gauge\n")
		for _, r := range routes {
			fmt.Fprintf(&b, "garrison_route_info{service=%q,unit=%q,app=%q,environment=%q,stack=%q} 1\n", r.Traefik, r.Unit, r.App, r.Environment, r.Stack)
		}
		// Joined the same way, a sandbox's metrics name its agent and person.
		b.WriteString("# HELP garrison_sandbox_info An agent's sandbox, by namespace and pod; always 1.\n# TYPE garrison_sandbox_info gauge\n")
		for _, s := range sandboxes {
			fmt.Fprintf(&b, "garrison_sandbox_info{namespace=%q,pod=%q,unit=%q,agent=%q,person=%q,chat=%q} 1\n",
				s.Namespace, s.Pod, s.Unit, s.Agent, s.Person, s.Chat)
		}
		io.WriteString(w, b.String())
	})
}
