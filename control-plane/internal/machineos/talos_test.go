package machineos

import (
	"reflect"
	"testing"
)

func TestVariables(t *testing.T) {
	for _, v := range []string{"Talos-v1.15.0~4.efi", ""} {
		got, err := decode(encode(v))
		if err != nil || got != v {
			t.Errorf("%q came back as %q, %v", v, got, err)
		}
	}
	if string(encode("a")) != "\x07\x00\x00\x00a\x00\x00\x00" {
		t.Errorf("%q", encode("a"))
	}
	if _, err := decode([]byte{7, 0, 0}); err == nil {
		t.Error("half a variable is taken")
	}
}

func TestRestartsAfterPanic(t *testing.T) {
	for cmdline, want := range map[string]bool{
		"talos.platform=metal console=tty0": false, "a=b panic=10\n": true, "panic=10 panic=0": false, "kernel.panic=10": false,
	} {
		if restartsAfterPanic(cmdline) != want {
			t.Errorf("%q: want %v", cmdline, want)
		}
	}
}

func TestStates(t *testing.T) {
	got, err := states([]byte(`{"items":[
	 {"kind":"Deployment","metadata":{"namespace":"garrison","name":"git","generation":2},"spec":{"replicas":1},"status":{"observedGeneration":2,"readyReplicas":1}},
	 {"kind":"Deployment","metadata":{"namespace":"garrison","name":"api","generation":3},"spec":{"replicas":1},"status":{"observedGeneration":2,"readyReplicas":1}},
	 {"kind":"StatefulSet","metadata":{"namespace":"app-x","name":"db","generation":1},"spec":{"replicas":1},"status":{"observedGeneration":1}},
	 {"kind":"Deployment","metadata":{"namespace":"app-x","name":"stopped","generation":1},"spec":{"replicas":0},"status":{"observedGeneration":1}},
	 {"kind":"DaemonSet","metadata":{"namespace":"garrison","name":"zfs","generation":1},"status":{"observedGeneration":1,"desiredNumberScheduled":1,"numberReady":1}},
	 {"kind":"DaemonSet","metadata":{"namespace":"garrison","name":"nvidia","generation":1},"status":{"observedGeneration":1}},
	 {"kind":"Node","metadata":{"name":"catterick"},"status":{"conditions":[{"type":"DiskPressure","status":"False"},{"type":"Ready","status":"True"}]}}]}`))
	want := map[string]bool{"garrison/Deployment/git": true, "garrison/Deployment/api": false, "app-x/StatefulSet/db": false, "garrison/DaemonSet/zfs": true, "/Node/catterick": true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

func TestVersions(t *testing.T) {
	if v := Running("Talos (v1.15.0)"); v != "v1.15.0" {
		t.Errorf("runs %q", v)
	}
	if v := Running("Ubuntu 26.04 LTS"); v != "" {
		t.Errorf("Ubuntu is taken for Talos %q", v)
	}
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"v1.15.0", "v1.15.3", true}, {"v1.15.3", "v1.16.0", true}, {"v1.15.3", "v1.15.2", true}, {"v1.15.0", "v1.15.0", true},
		{"v1.15.3", "v1.17.0", false}, {"v1.15.3", "v1.14.9", false}, {"v1.15.3", "v2.0.0", false}, {"v1.15.0-dirty", "v1.15.1", false},
	} {
		if err := Follows(c.from, c.to); (err == nil) != c.ok {
			t.Errorf("%s to %s: %v", c.from, c.to, err)
		}
	}
	all := []Release{{Version: "v1.17.0"}, {Version: "v1.16.10"}, {Version: "v1.16.9"}, {Version: "v1.16.0-beta.1"}, {Version: "v1.15.2"}, {Version: "v1.15.1"}, {Version: "v1.14.12"}}
	names := func(running string) (out []string) {
		for _, r := range Offers(running, all) {
			out = append(out, r.Version)
		}
		return
	}
	if got := names("v1.15.0"); !reflect.DeepEqual(got, []string{"v1.15.2", "v1.16.10"}) {
		t.Errorf("offers %v", got)
	}
	if got := names("v1.17.0"); got != nil {
		t.Errorf("offers %v to the latest", got)
	}
}
