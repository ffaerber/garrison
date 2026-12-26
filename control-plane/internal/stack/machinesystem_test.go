package stack

import (
	"strings"
	"testing"
	"time"
)

func TestParseMachineSystem(t *testing.T) {
	m, err := ParseMachineSystem([]byte("talos: v1.15.1\nat: 2027-01-02T03:00:00+02:00\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Talos != "v1.15.1" || !m.At.Equal(time.Date(2027, 1, 2, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("read %+v", m)
	}
	if _, err := ParseMachineSystem([]byte("talos: v1.15.1\nschematic: " + strings.Repeat("0a", 32) + "\n")); err != nil {
		t.Errorf("a schematic is refused: %v", err)
	}
	for name, bad := range map[string]string{
		"no version":       "at: 2027-01-02T03:00:00Z\n",
		"a pre-release":    "talos: v1.16.0-alpha.1\n",
		"no v":             "talos: 1.15.1\n",
		"an image's name":  "talos: v1.15.1\nschematic: ../../other/image\n",
		"an unknown field": "talos: v1.15.1\nimage: example.org/x\n",
		"at is not a time": "talos: v1.15.1\nat: tonight\n",
		"nothing in there": "",
	} {
		if _, err := ParseMachineSystem([]byte(bad)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
