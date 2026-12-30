package render

import (
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/stack"
)

func text(t *testing.T, v any) string {
	t.Helper()
	b, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAnAppReachesTheInternetAndNotTheHome(t *testing.T) {
	n := Network{Main: netip.MustParseAddr("192.168.1.11"), Gateway: netip.MustParseAddr("10.42.0.1"),
		Machines: []netip.Addr{netip.MustParseAddr("192.168.1.11"), netip.MustParseAddr("203.0.113.9")}}
	got := text(t, Outgoing("app-house-web", nil, n, nil))
	for _, want := range []string{"192.168.1.11/32", "192.168.0.0/16", "10.0.0.0/8", "203.0.113.9/32", "kube-dns"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	if strings.Contains(got, "10.42.0.1/32") {
		t.Error("an app reaches the pods' gateway")
	}
	// Machines unknown: still nothing of the home.
	if got := text(t, Outgoing("x", nil, Network{}, nil)); !strings.Contains(got, "192.168.0.0/16") {
		t.Errorf("without the machines:\n%s", got)
	}
}

func TestADeviceThatWasAllowed(t *testing.T) {
	n := Network{Main: netip.MustParseAddr("192.168.1.11"), Machines: []netip.Addr{netip.MustParseAddr("192.168.1.11")}}
	rules := func(d ...stack.Device) []object {
		return Outgoing("x", nil, n, d)["spec"].(object)["egress"].([]object)
	}
	none := len(rules())
	one := rules(stack.Device{Net: netip.MustParsePrefix("192.168.1.40/32"), Port: 1883})
	if len(one) != none+1 {
		t.Fatalf("%d rules, %d without it", len(one), none)
	}
	if got := text(t, one[none]); !strings.Contains(got, "192.168.1.40/32") || !strings.Contains(got, "port: 1883") {
		t.Errorf("%s", got)
	}
	// A range with a machine of Garrison in it leaves that out, and the
	// machine alone cannot be had at all.
	if got := text(t, rules(stack.Device{Net: netip.MustParsePrefix("192.168.1.0/24")})[none]); !strings.Contains(got, "except:") || !strings.Contains(got, "192.168.1.11/32") {
		t.Errorf("%s", got)
	}
	if got := rules(stack.Device{Net: netip.MustParsePrefix("192.168.1.11/32")}); len(got) != none {
		t.Errorf("an app may reach the machine: %s", text(t, got[none]))
	}
}

func TestBuildsReachWhatTheyNeed(t *testing.T) {
	got := text(t, BuildsOutgoing("garrison-builds", Network{Main: netip.MustParseAddr("192.168.1.11"), Gateway: netip.MustParseAddr("10.42.0.1")}))
	for _, want := range []string{"10.42.0.1/32", "port: 3000", "port: 1234", "192.168.0.0/16", "buildkit-outgoing"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
}

// Nothing of an app starts before the rules hold; the image that waits is
// one every machine has.
func TestPodsWaitForTheRules(t *testing.T) {
	c := WaitForRules(time.Minute, true)
	script := strings.ReplaceAll(c["command"].([]string)[2], "$$", "$")
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Errorf("%v: %s\n%s", err, out, script)
	}
	if !strings.Contains(script, "+ 60)") || !strings.Contains(script, "exit 0;") {
		t.Errorf("%s", script)
	}
	if s := text(t, WaitForRules(time.Minute, false)); !strings.Contains(s, "exit 1;") {
		t.Errorf("a build goes on without the rules:\n%s", s)
	}
	stacks, err := os.ReadFile("../../../garrison/openebs/kubernetes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stacks), "image: "+WaitImage+"\n") {
		t.Errorf("no DaemonSet of garrison/openebs has %s", WaitImage)
	}
}
