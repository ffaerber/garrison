package health

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetrics(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		if args[1] == "ingresses" {
			return []byte(`{"items":[
 {"kind":"Ingress","metadata":{"name":"web","namespace":"app-todo","labels":{"garrison.unit":"todo","garrison.app":"todo","garrison.environment":"main","garrison.io/stack":"todo"}},
  "spec":{"rules":[{"host":"todo.example.com","http":{"paths":[{"backend":{"service":{"name":"web","port":{"name":"http"}}}}]}}]}},
 {"kind":"Ingress","metadata":{"name":"keycloak","namespace":"garrison","labels":{"garrison.io/stack":"keycloak"}},
  "spec":{"rules":[{"http":{"paths":[{"backend":{"service":{"name":"keycloak","port":{"name":"http"}}}}]}}]}}
]}`), nil
		}
		if args[1] == "pods" {
			return []byte(`{"items":[
 {"metadata":{"name":"web-1","namespace":"app-quotes","labels":{"app":"web"}},"status":{"phase":"Running","containerStatuses":[
   {"ready":false,"lastState":{"terminated":{"exitCode":1,"finishedAt":"2026-11-14T11:59:40Z"}}}]}},
 {"metadata":{"name":"web-2","namespace":"app-quotes","labels":{"app":"web"}},"status":{"phase":"Pending","containerStatuses":[
   {"ready":false,"state":{"terminated":{"exitCode":2,"finishedAt":"2026-11-14T11:58:00Z"}}}]}},
 {"metadata":{"name":"web-3","namespace":"app-quotes","labels":{"app":"web"}},"status":{"phase":"Running","containerStatuses":[
   {"ready":false,"lastState":{"terminated":{"exitCode":1,"finishedAt":"2026-11-14T11:00:00Z"}}}]}},
 {"metadata":{"name":"keycloak-x","namespace":"garrison","labels":{"app":"keycloak"}},"status":{"phase":"Running","containerStatuses":[{"ready":true}]}},
 {"metadata":{"name":"web-before-the-restart","namespace":"app-quotes","labels":{"app":"web"}},"status":{"phase":"Failed","reason":"Terminated","containerStatuses":[
   {"name":"web","ready":false,"state":{"terminated":{"exitCode":137,"reason":"Error","finishedAt":"2026-11-14T11:59:40Z"}}}]}},
 {"metadata":{"name":"web-elsewhere","namespace":"garrison","labels":{"app":"web"}},"status":{"phase":"Running","containerStatuses":[{"ready":true}]}},
 {"metadata":{"name":"garrison-agent-1","namespace":"garrison-sandboxes","labels":{"garrison.sandbox":"true","garrison.agent":"todo_developer"},
   "annotations":{"garrison.unit":"todo","garrison.agent":"todo/developer","garrison.person":"bob","garrison.chat":"channel:abc"}},"status":{"phase":"Running"}}
]}`), nil
		}
		return []byte(`{"items":[
 {"kind":"Deployment","metadata":{"name":"web","namespace":"app-quotes","labels":{"garrison.unit":"todo","garrison.app":"quotes","garrison.environment":"main","garrison.io/stack":"quotes"}},
  "spec":{"replicas":3,"selector":{"matchLabels":{"app":"web"}}}},
 {"kind":"Deployment","metadata":{"name":"keycloak","namespace":"garrison","labels":{"garrison.io/stack":"keycloak"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"app":"keycloak"}}}},
 {"kind":"Deployment","metadata":{"name":"coredns","namespace":"kube-system","labels":{"k8s-app":"kube-dns"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"k8s-app":"kube-dns"}}}}
]}`), nil
	}
	k := &Kubernetes{Run: run, Now: func() time.Time { return now }}
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	for _, want := range []string{
		"garrison_cluster_up 1",
		`garrison_service_replicas_desired{unit="todo",app="quotes",environment="main",stack="quotes",service="quotes_web"} 3`,
		`garrison_service_replicas_running{unit="todo",app="quotes",environment="main",stack="quotes",service="quotes_web"} 0`,
		`garrison_service_failed_tasks{unit="todo",app="quotes",environment="main",stack="quotes",service="quotes_web"} 2`,
		`garrison_service_replicas_running{unit="garrison",app="keycloak",environment="main",stack="keycloak",service="keycloak"} 1`,
		`garrison_pod_info{namespace="garrison",pod="keycloak-x",unit="garrison",app="keycloak",environment="main",stack="keycloak",service="keycloak"} 1`,
		`garrison_route_info{service="app-todo-web-http@kubernetes",unit="todo",app="todo",environment="main",stack="todo"} 1`,
		`garrison_sandbox_info{namespace="garrison-sandboxes",pod="garrison-agent-1",unit="todo",agent="todo/developer",person="bob",chat="channel:abc"} 1`,
		`garrison_pod_info{namespace="app-quotes",pod="web-2",unit="todo",app="quotes",environment="main",stack="quotes",service="quotes_web"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in\n%s", want, body)
		}
	}
	if strings.Contains(body, "coredns") {
		t.Errorf("Kubernetes's own workloads are counted:\n%s", body)
	}
}

// A container that keeps failing restarts in the same pod, which shows only
// its last exit: each restart after an error counts, while within Window.
func TestRestartsInTheSamePodCount(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	restarts := 1
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		switch args[1] {
		case "pods":
			return []byte(`{"items":[{"metadata":{"name":"db-1","namespace":"app-crash","labels":{"app":"db"}},"status":{"phase":"Running","containerStatuses":[
 {"name":"db","ready":false,"restartCount":` + fmt.Sprint(restarts) + `,"lastState":{"terminated":{"exitCode":1,"finishedAt":"` + now.Add(-5*time.Second).Format(time.RFC3339) + `"}}}]}}]}`), nil
		case "ingresses":
			return []byte(`{"items":[]}`), nil
		}
		return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"db","namespace":"app-crash","labels":{"garrison.unit":"todo","garrison.app":"crash","garrison.environment":"main","garrison.io/stack":"crash"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"app":"db"}}}}]}`), nil
	}
	k := &Kubernetes{Run: run, Now: func() time.Time { return now }}
	failed := func() int {
		svcs, err := k.Services(context.Background())
		if err != nil || len(svcs) != 1 {
			t.Fatal(svcs, err)
		}
		return svcs[0].Failed
	}
	if n := failed(); n != 1 {
		t.Errorf("first look: %d failed, want 1", n)
	}
	now, restarts = now.Add(time.Minute), 3
	if n := failed(); n != 3 {
		t.Errorf("two restarts later: %d failed, want 3", n)
	}
	if n := failed(); n != 3 {
		t.Errorf("looking again counts again: %d", n)
	}
	now = now.Add(Window)
	if n := failed(); n != 0 {
		t.Errorf("after the window: %d failed, want 0", n)
	}
}

// A container that ended because its machine went down (a reboot: reason
// Unknown) did not fail: after a reboot no pod raises an alert.
func TestARebootIsNoFailure(t *testing.T) {
	now := time.Date(2026, 12, 3, 8, 22, 0, 0, time.UTC)
	reason := "Unknown"
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		switch args[1] {
		case "pods":
			var cs []string
			for _, c := range []string{"a", "b", "c", "d", "e"} {
				cs = append(cs, `{"name":"`+c+`","ready":true,"restartCount":4,"lastState":{"terminated":{"exitCode":255,"reason":"`+reason+`","finishedAt":"`+now.Add(-time.Minute).Format(time.RFC3339)+`"}}}`)
			}
			return []byte(`{"items":[{"metadata":{"name":"ctl-1","namespace":"garrison","labels":{"app":"ctl"}},"status":{"phase":"Running","containerStatuses":[` + strings.Join(cs, ",") + `]}}]}`), nil
		case "ingresses":
			return []byte(`{"items":[]}`), nil
		}
		return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"ctl","namespace":"garrison","labels":{"garrison.io/stack":"openebs"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"app":"ctl"}}}}]}`), nil
	}
	k := &Kubernetes{Run: run, Now: func() time.Time { return now }}
	svcs, err := k.Services(context.Background())
	if err != nil || len(svcs) != 1 || svcs[0].Failed != 0 {
		t.Fatalf("after a reboot: %+v %v", svcs, err)
	}
	// The same, but in an error of its own: five failures.
	reason = "Error"
	k = &Kubernetes{Run: run, Now: func() time.Time { return now }}
	if svcs, _ := k.Services(context.Background()); len(svcs) != 1 || svcs[0].Failed != 5 {
		t.Errorf("errors of their own: %+v", svcs)
	}
}

// In a machine's first minutes after it became ready, containers that fail
// on the way up (OpenEBS's sidecars before its plugin) do not count; once
// one fails after them, it keeps failing, and they count with the later.
func TestTheFirstMinutesAfterABootDoNotCount(t *testing.T) {
	up := time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)
	now, restarts := up.Add(2*time.Minute), 3
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		switch args[1] {
		case "nodes":
			return []byte(`{"items":[{"metadata":{"name":"main"},"status":{"conditions":[{"type":"Ready","status":"True","lastTransitionTime":"` + up.Format(time.RFC3339) + `"}]}}]}`), nil
		case "pods":
			return []byte(`{"items":[{"metadata":{"name":"ctl-1","namespace":"garrison","labels":{"app":"ctl"}},"spec":{"nodeName":"main"},"status":{"phase":"Running","containerStatuses":[
 {"name":"csi-provisioner","ready":true,"restartCount":` + fmt.Sprint(restarts) + `,"lastState":{"terminated":{"exitCode":2,"reason":"Error","finishedAt":"` + now.Add(-30*time.Second).Format(time.RFC3339) + `"}}}]}}]}`), nil
		case "ingresses":
			return []byte(`{"items":[]}`), nil
		}
		return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"ctl","namespace":"garrison","labels":{"garrison.io/stack":"openebs"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"app":"ctl"}}}}]}`), nil
	}
	k := &Kubernetes{Run: run, Now: func() time.Time { return now }}
	failed := func() int {
		svcs, err := k.Services(context.Background())
		if err != nil || len(svcs) != 1 {
			t.Fatal(svcs, err)
		}
		return svcs[0].Failed
	}
	if n := failed(); n != 0 {
		t.Errorf("right after the boot: %d failed, want 0", n)
	}
	now = up.Add(Settle + time.Minute)
	if n := failed(); n != 0 {
		t.Errorf("settled, with only the boot's failures: %d failed, want 0", n)
	}
	now, restarts = now.Add(time.Minute), 5
	// It keeps failing: the boot's failure within Window counts again.
	if n := failed(); n != 3 {
		t.Errorf("two failures after settling: %d, want 3 with the boot's", n)
	}
	// Past Window, only the later ones.
	now = now.Add(Window - time.Minute)
	if n := failed(); n != 2 {
		t.Errorf("the boot's failure past Window: %d, want 2", n)
	}
}

// A reboot quicker than Kubernetes notices leaves the node's Ready true, last
// changed long before: the kubelet's start (its event Starting) is when the
// machine came up, and the failures of its first minutes do not count.
func TestAQuickRebootLeavesReadyAloneAndStillSettles(t *testing.T) {
	long := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	up := time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)
	now := up.Add(2 * time.Minute)
	run := func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		switch args[1] {
		case "nodes":
			return []byte(`{"items":[{"metadata":{"name":"main"},"status":{"conditions":[{"type":"Ready","status":"True","lastTransitionTime":"` + long.Format(time.RFC3339) + `"}]}}]}`), nil
		case "events":
			return []byte(`{"items":[
 {"involvedObject":{"kind":"Node","name":"main"},"reason":"Starting","source":{"component":"kubelet"},"lastTimestamp":"` + long.Format(time.RFC3339) + `"},
 {"involvedObject":{"kind":"Node","name":"main"},"reason":"Starting","source":{"component":"kubelet"},"lastTimestamp":"` + up.Format(time.RFC3339) + `"},
 {"involvedObject":{"kind":"Node","name":"main"},"reason":"Starting","source":{},"lastTimestamp":null}]}`), nil
		case "pods":
			return []byte(`{"items":[{"metadata":{"name":"web-1","namespace":"app-todo-todo","labels":{"app":"web"}},"spec":{"nodeName":"main"},"status":{"phase":"Running","containerStatuses":[
 {"name":"web","ready":true,"restartCount":3,"lastState":{"terminated":{"exitCode":1,"reason":"Error","finishedAt":"` + now.Add(-30*time.Second).Format(time.RFC3339) + `"}}}]}}]}`), nil
		case "ingresses":
			return []byte(`{"items":[]}`), nil
		}
		return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"web","namespace":"app-todo-todo","labels":{"garrison.io/stack":"todo.todo"}},
  "spec":{"replicas":1,"selector":{"matchLabels":{"app":"web"}}}}]}`), nil
	}
	k := &Kubernetes{Run: run, Now: func() time.Time { return now }}
	svcs, err := k.Services(context.Background())
	if err != nil || len(svcs) != 1 || svcs[0].Failed != 0 {
		t.Errorf("right after a quick reboot: %+v %v, want no failures", svcs, err)
	}
}
