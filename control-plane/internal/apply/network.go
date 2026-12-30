package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"

	"garrison/control-plane/internal/render"
)

// Network reads the machines' addresses from Kubernetes, for the rules on
// outgoing traffic (render.Outgoing).
func Network(ctx context.Context, run Runner) (render.Network, error) {
	var n render.Network
	out, err := run(ctx, nil, nil, "kubectl", "get", "nodes", "--output", "json")
	if err != nil {
		return n, fmt.Errorf("the machines' addresses: %w", err)
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return n, nil
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				PodCIDR string `json:"podCIDR"`
			} `json:"spec"`
			Status struct {
				Addresses []struct{ Type, Address string } `json:"addresses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return n, fmt.Errorf("the machines' addresses: %w", err)
	}
	for _, m := range list.Items {
		_, main := m.Metadata.Labels[MainNodeLabel]
		for _, a := range m.Status.Addresses {
			ip, err := netip.ParseAddr(a.Address)
			if err != nil || !ip.Is4() {
				continue // its name, or IPv6, which pods have none of
			}
			if !slices.Contains(n.Machines, ip) {
				n.Machines = append(n.Machines, ip)
			}
			if main && a.Type == "InternalIP" && !n.Main.IsValid() {
				n.Main = ip
			}
		}
		if p, err := netip.ParsePrefix(m.Spec.PodCIDR); main && err == nil && p.Addr().Is4() {
			n.Gateway = p.Masked().Addr().Next()
		}
	}
	slices.SortFunc(n.Machines, netip.Addr.Compare)
	return n, nil
}
