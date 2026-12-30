package render

import (
	"fmt"
	"net/netip"
	"time"

	"garrison/control-plane/internal/stack"
)

// Network is what the rules on outgoing traffic need to know of the
// machines. Unset, they are the stricter for it: nothing reaches Traefik.
type Network struct {
	Main     netip.Addr   // the main machine's address, where Traefik answers
	Gateway  netip.Addr   // the main machine's, as the pods on it see it
	Machines []netip.Addr // every machine's addresses
}

// OutgoingPolicy is the name of the NetworkPolicy on outgoing traffic.
const OutgoingPolicy = "outgoing"

// notPublic are the addresses that are not the internet: the home's
// network, the machines, the pods and services, and what is no single
// host's.
var notPublic = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3"}

// outgoing are the rules every pod with people's code gets: the cluster's
// DNS, Garrison's and the apps' own addresses (Traefik), and the internet.
// Not the home's network, nor a machine's other ports (Kubernetes, Talos).
func outgoing(n Network) []object {
	rules := []object{{
		"to": []object{{
			"namespaceSelector": object{"matchLabels": object{"kubernetes.io/metadata.name": "kube-system"}},
			"podSelector":       object{"matchLabels": object{"k8s-app": "kube-dns"}},
		}},
		"ports": []object{{"port": 53, "protocol": "UDP"}, {"port": 53, "protocol": "TCP"}},
	}}
	if n.Main.IsValid() {
		rules = append(rules, traefikAt(n.Main))
	}
	except := append([]string{}, notPublic...)
	for _, m := range n.Machines {
		if m.Is4() && !inside(m, notPublic) {
			except = append(except, m.String()+"/32") // a machine with a public address
		}
	}
	return append(rules, object{"to": []object{{"ipBlock": object{"cidr": "0.0.0.0/0", "except": except}}}})
}

func traefikAt(a netip.Addr) object {
	return object{
		"to":    []object{{"ipBlock": object{"cidr": a.String() + "/32"}}},
		"ports": []object{{"port": 80, "protocol": "TCP"}, {"port": 443, "protocol": "TCP"}},
	}
}

func inside(a netip.Addr, nets []string) bool {
	for _, n := range nets {
		if netip.MustParsePrefix(n).Contains(a) {
			return true
		}
	}
	return false
}

func egress(name, ns string, labels map[string]string, pods object, rules []object) object {
	return object{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": meta(name, ns, labels, nil),
		"spec":     object{"podSelector": pods, "policyTypes": []string{"Egress"}, "egress": rules}}
}

// Outgoing is what the pods of an environment may reach: each other, what
// outgoing says, and the devices of the home a root admin allowed this app
// (stack.HomeFile), never a machine among them.
func Outgoing(ns string, labels map[string]string, n Network, devices []stack.Device) object {
	rules := append([]object{{"to": []object{{"podSelector": object{}}}}}, outgoing(n)...)
	for _, d := range devices {
		block := object{"cidr": d.Net.String()}
		var except []string
		for _, m := range n.Machines {
			if d.Net.Contains(m) {
				except = append(except, m.String()+"/32")
			}
		}
		if d.Net.IsSingleIP() && except != nil {
			continue // a machine of Garrison itself
		}
		if except != nil {
			block["except"] = except
		}
		rule := object{"to": []object{{"ipBlock": block}}}
		if d.Port > 0 {
			rule["ports"] = []object{{"port": d.Port, "protocol": "TCP"}, {"port": d.Port, "protocol": "UDP"}}
		}
		rules = append(rules, rule)
	}
	return egress(OutgoingPolicy, ns, labels, object{}, rules)
}

// BuildsOutgoing is what the repos' builds may reach, which run the apps'
// code too: what an app may, the Git server and BuildKit; and BuildKit
// itself, where a Dockerfile's steps run.
func BuildsOutgoing(builds string, n Network) []object {
	base := outgoing(n)
	if n.Gateway.IsValid() {
		// The build files name the registry at their pod's gateway.
		base = append(base, traefikAt(n.Gateway))
	}
	platform := func(app string, port int) object {
		return object{
			"to": []object{{
				"namespaceSelector": object{"matchLabels": object{"kubernetes.io/metadata.name": "garrison"}},
				"podSelector":       object{"matchLabels": object{"app": app}},
			}},
			"ports": []object{{"port": port, "protocol": "TCP"}},
		}
	}
	steps := append(append([]object{}, base...), platform("git", 3000), platform("garrison-buildkit", 1234))
	return []object{
		egress(OutgoingPolicy, builds, nil, object{}, steps),
		egress("buildkit-outgoing", "garrison", nil, object{"matchLabels": object{"app": "garrison-buildkit"}}, base),
	}
}

// WaitForRules is the init container that keeps people's code from starting
// before the rules on outgoing traffic hold for its pod. The machine's
// filter takes up a new pod only about two seconds after it starts, longer
// when the machine boots, and lets everything out until then. It tries what
// no pod may reach, the kubelet at the pod's gateway, and is done once that
// is shut, twice in a row. After most it gives up: with anyway the pod
// starts all the same, as an app must not stay down for a fault of the
// filter; without, it fails, as a build can be run again.
func WaitForRules(most time.Duration, anyway bool) map[string]any {
	code := 1
	if anyway {
		code = 0
	}
	script := fmt.Sprintf(`gw=$(ip route | awk '/^default/ { print $3; exit }'); end=$(($(date +%%s) + %d)); shut=0
while [ $shut -lt 2 ]; do
  if nc -z -w 1 "$gw" 10250 2>/dev/null; then shut=0; sleep 0.2; else shut=$((shut + 1)); fi
  [ "$(date +%%s)" -lt $end ] || { echo "the rules on outgoing traffic do not hold for this pod"; exit %d; }
done`, int(most.Seconds()), code)
	return object{"name": "rules", "image": WaitImage, "imagePullPolicy": "IfNotPresent",
		"command":   literal([]string{"sh", "-c", script}),
		"resources": object{"limits": object{"memory": "16Mi"}}}
}
