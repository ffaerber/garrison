package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// HomeFile is garrison/config's file of the apps that may reach devices on
// the home's network, which root admins change (docs/kubernetes.md, Apps).
// It is there and not in the unit's own config, so that no unit, nor its
// agents, can allow it to itself.
const HomeFile = "network/home.yaml"

// Home is network/home.yaml.
type Home struct {
	Home []HomeApp `yaml:"home"`
}

// HomeApp lets the main environment of one app reach devices of the home.
type HomeApp struct {
	App string   `yaml:"app"` // <unit>/<app>
	Raw []string `yaml:"to"`  // 192.168.1.40, 192.168.1.40:1883, 192.168.1.32/28
	Why string   `yaml:"why"` // what for, for who approves it
	To  []Device `yaml:"-"`
}

// Device is an address, or a small range, an app may reach; at one port if
// Port is set.
type Device struct {
	Net  netip.Prefix
	Port int
}

var homeApp = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?/[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// widest is the largest range an app may be let reach: 256 addresses.
const widest = 24

// clusterNets are the pods' and the services' addresses, 10.42 and 10.43.
var clusterNets = netip.MustParsePrefix("10.42.0.0/15")

// ParseHome reads network/home.yaml and checks it.
func ParseHome(data []byte) (*Home, error) {
	var h Home
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&h); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("not a list of apps that may reach the home's network: %w", err)
	}
	var why []error
	seen := map[string]bool{}
	for i := range h.Home {
		a := &h.Home[i]
		at := fmt.Sprintf("home[%d]", i)
		if !homeApp.MatchString(a.App) {
			why = append(why, fmt.Errorf("%s: app is <unit>/<app>, e.g. house/homeassistant", at))
		}
		if seen[a.App] {
			why = append(why, fmt.Errorf("%s: %s is listed twice", at, a.App))
		}
		seen[a.App] = true
		if strings.TrimSpace(a.Why) == "" {
			why = append(why, fmt.Errorf("%s: why says what the app does with the devices", at))
		}
		if len(a.Raw) == 0 {
			why = append(why, fmt.Errorf("%s: to lists the devices' addresses", at))
		}
		for _, raw := range a.Raw {
			d, err := parseDevice(raw)
			if err != nil {
				why = append(why, fmt.Errorf("%s: %w", at, err))
				continue
			}
			a.To = append(a.To, d)
		}
	}
	return &h, errors.Join(why...)
}

func parseDevice(raw string) (Device, error) {
	addr, port, withPort := strings.Cut(raw, ":")
	var d Device
	if withPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return d, fmt.Errorf("%q: an IPv4 address, with a port of 1 to 65535 after a colon if it is only that one", raw)
		}
		d.Port = n
	}
	if !strings.Contains(addr, "/") {
		addr += "/32"
	}
	p, err := netip.ParsePrefix(addr)
	switch {
	case err != nil || !p.Addr().Is4():
		return d, fmt.Errorf("%q: an IPv4 address like 192.168.1.40, or a range like 192.168.1.32/28", raw)
	case p != p.Masked():
		return d, fmt.Errorf("%q: the range begins at %s", raw, p.Masked())
	case p.Bits() < widest:
		return d, fmt.Errorf("%q: a range of at most 256 addresses (/%d)", raw, widest)
	case !p.Addr().IsPrivate():
		return d, fmt.Errorf("%q: not an address of a home's network; the internet needs no entry", raw)
	case p.Overlaps(clusterNets):
		return d, fmt.Errorf("%q: the cluster's own addresses (10.42 and 10.43)", raw)
	}
	d.Net = p
	return d, nil
}

// Of are the devices the main environment of unit's app may reach.
func (h *Home) Of(unit, app string) []Device {
	if h == nil {
		return nil
	}
	for _, a := range h.Home {
		if a.App == unit+"/"+app {
			return a.To
		}
	}
	return nil
}
