package apply

import (
	"context"
	"testing"
)

func TestTheMachinesAddresses(t *testing.T) {
	run := func(context.Context, []string, []byte, string, ...string) ([]byte, error) {
		return []byte(`{"items":[
 {"metadata":{"labels":{}},"spec":{"podCIDR":"10.42.1.0/24"},"status":{"addresses":[{"type":"InternalIP","address":"192.168.1.12"},{"type":"Hostname","address":"tidworth"}]}},
 {"metadata":{"labels":{"node-role.kubernetes.io/control-plane":""}},"spec":{"podCIDR":"10.42.0.0/24"},"status":{"addresses":[{"type":"InternalIP","address":"192.168.1.11"},{"type":"InternalIP","address":"fd00::1"},{"type":"ExternalIP","address":"203.0.113.9"}]}}]}`), nil
	}
	n, err := Network(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if n.Main.String() != "192.168.1.11" || n.Gateway.String() != "10.42.0.1" || len(n.Machines) != 3 {
		t.Errorf("%+v", n)
	}
}
