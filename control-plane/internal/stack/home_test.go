package stack

import (
	"strings"
	"testing"
)

func TestTheAppsThatMayReachTheHome(t *testing.T) {
	h, err := ParseHome([]byte(`home:
  - app: house/homeassistant
    to: [192.168.1.40, "192.168.1.41:1883", 192.168.1.32/28]
    why: reads the heating
`))
	if err != nil {
		t.Fatal(err)
	}
	to := h.Of("house", "homeassistant")
	if len(to) != 3 || to[0].Net.String() != "192.168.1.40/32" || to[0].Port != 0 || to[1].Port != 1883 || to[2].Net.String() != "192.168.1.32/28" {
		t.Errorf("%+v", to)
	}
	if h.Of("house", "web") != nil || (*Home)(nil).Of("a", "b") != nil {
		t.Error("an app that is not listed may reach something")
	}
	if _, err := ParseHome([]byte("# nobody\n")); err != nil {
		t.Errorf("a file with only a comment: %v", err)
	}
	for entry, want := range map[string]string{
		`{app: house, to: [192.168.1.40], why: x}`:                "<unit>/<app>",
		`{app: a/b, to: [192.168.1.40]}`:                          "why says",
		`{app: a/b, why: x}`:                                      "to lists",
		`{app: a/b, to: [192.168.0.0/16], why: x}`:                "at most 256",
		`{app: a/b, to: [192.168.1.5/24], why: x}`:                "begins at",
		`{app: a/b, to: [0.0.0.0/0], why: x}`:                     "at most 256",
		`{app: a/b, to: [1.1.1.1], why: x}`:                       "internet needs no entry",
		`{app: a/b, to: [10.43.0.1], why: x}`:                     "cluster's own",
		`{app: a/b, to: [127.0.0.1], why: x}`:                     "not an address of a home",
		`{app: a/b, to: ["192.168.1.40:0"], why: x}`:              "port",
		`{app: a/b, to: [printer.lan], why: x}`:                   "IPv4 address",
		`{app: a/b, to: [192.168.1.40], why: x, everything: yes}`: "everything",
	} {
		if _, err := ParseHome([]byte("home:\n  - " + entry + "\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", entry, err, want)
		}
	}
}
