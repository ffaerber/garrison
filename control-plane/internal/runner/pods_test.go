package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheBuildsPod(t *testing.T) {
	p := &Pods{Namespace: "garrison-builds", Node: "catterick", Memory: "4Gi"}
	data, err := json.Marshal(p.pod(Job{Name: "garrison-build-7", Steps: []JobStep{
		{Image: "alpine:3.25", Script: "echo one"},
		{Image: "moby/buildkit", Script: `x=$(date) y=$$ z=$HOME`, Env: map[string]string{"P": "a$(B)c"}},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	type container struct {
		Name, Image string
		Command     []string
		Env         []struct{ Name, Value string }
		Resources   struct{ Limits map[string]string }
	}
	var pod struct {
		Spec struct {
			InitContainers, Containers   []container
			AutomountServiceAccountToken *bool
			RestartPolicy                string
			NodeSelector                 map[string]string
		}
	}
	if err := json.Unmarshal(data, &pod); err != nil {
		t.Fatal(err)
	}
	s := pod.Spec
	if len(s.InitContainers) != 2 || len(s.Containers) != 1 || s.InitContainers[0].Name != "rules" || s.InitContainers[1].Name != "step-1" || s.Containers[0].Name != "step-2" {
		t.Fatalf("the steps are not in order: %s", data)
	}
	if s.AutomountServiceAccountToken == nil || *s.AutomountServiceAccountToken || s.RestartPolicy != "Never" || s.NodeSelector["kubernetes.io/hostname"] != "catterick" {
		t.Errorf("pod: %s", data)
	}
	if got := s.Containers[0].Command[2]; got != `x=$$(date) y=$$$$ z=$$HOME` {
		t.Errorf("Kubernetes would change the script: %s", got)
	}
	if got := s.Containers[0].Env[0].Value; got != "a$$(B)c" {
		t.Errorf("and the environment: %s", got)
	}
	if s.InitContainers[1].Resources.Limits["memory"] != "4Gi" {
		t.Error("no memory limit")
	}
}

// kubectlScript answers "get" with the files pod0, pod1, ... beside it, one
// a call and the last from then on, and "logs" with "said".
const kubectlScript = `#!/bin/sh
cd "$(dirname "$0")" || exit 1
case $3 in
  logs) echo said ;;
  get)
    n=$(cat count)
    [ -f "pod$n" ] || n=$((n - 1))
    cat "pod$n"
    echo $((n + 1)) > count ;;
esac
`

func fakeKubectl(t *testing.T, pods ...string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"kubectl": kubectlScript, "count": "0"}
	for i, p := range pods {
		files[fmt.Sprintf("pod%d", i)] = p
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "kubectl")
}

func podWith(state string) string {
	return `{"status":{"phase":"Pending","initContainerStatuses":[{"name":"step-1","state":` + state + `}],"containerStatuses":[{"name":"step-2","state":{"waiting":{"reason":"PodInitializing"}}}]}}`
}

func TestFollowingAStep(t *testing.T) {
	waiting, running := podWith(`{"waiting":{"reason":"PodInitializing"}}`), podWith(`{"running":{}}`)
	well := podWith(`{"terminated":{"exitCode":0,"reason":"Completed"}}`)
	for _, c := range []struct {
		name string
		pods []string
		says string // in the error; "": none
		log  string
	}{
		{"well", []string{waiting, running, well}, "", "said\n"},
		{"over before it was looked at", []string{well}, "", "said\n"},
		{"failed", []string{running, podWith(`{"terminated":{"exitCode":3,"reason":"Error"}}`)}, "exit status 3", "said\n"},
		{"out of memory", []string{running, podWith(`{"terminated":{"exitCode":137,"reason":"OOMKilled"}}`)}, "out of memory", "said\n"},
		{"no image", []string{waiting, podWith(`{"waiting":{"reason":"ImagePullBackOff","message":"no such image"}}`)}, "no such image", ""},
		{"evicted", []string{`{"status":{"phase":"Failed","reason":"Evicted","message":"the disk is full"}}`}, "the disk is full", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &Pods{Namespace: "b", Kubectl: fakeKubectl(t, c.pods...), Poll: time.Millisecond, PullPatience: 20 * time.Millisecond}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var out bytes.Buffer
			err := p.Step(ctx, "garrison-build-1", 0, &out)
			if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
				t.Errorf("error %v, want one saying %q", err, c.says)
			}
			if out.String() != c.log {
				t.Errorf("log %q, want %q", out.String(), c.log)
			}
		})
	}
}
