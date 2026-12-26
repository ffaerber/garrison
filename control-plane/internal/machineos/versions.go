package machineos

import (
	"fmt"
	"regexp"
	"strconv"
)

// PullSecret is the platform's pull secret, which the updater's namespace
// gets a copy of.
const PullSecret = "registry-pull"

var (
	versionRe = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
	osImageRe = regexp.MustCompile(`^Talos \((v\d+\.\d+\.\d+[^)]*)\)$`)
)

// Running is the version of Talos in a node's osImage, "Talos (v1.15.0)";
// "" if it runs something else.
func Running(osImage string) string {
	if m := osImageRe.FindStringSubmatch(osImage); m != nil {
		return m[1]
	}
	return ""
}

func parse(v string) (n [3]int, ok bool) {
	m := versionRe.FindStringSubmatch(v)
	if m == nil {
		return n, false
	}
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	return n, true
}

// Follows is nil if Talos may be updated from one version to the other:
// forward, and one minor version at a time, as Talos supports it. A version
// may also be put back over an earlier patch of the same minor version.
func Follows(from, to string) error {
	a, ok := parse(from)
	b, ok2 := parse(to)
	switch {
	case !ok || !ok2:
		return fmt.Errorf("%s and %s cannot be compared", from, to)
	case a[0] != b[0]:
		return fmt.Errorf("Talos %s is another major version than %s, which runs", to, from)
	case b[1] < a[1]:
		return fmt.Errorf("Talos %s is older than %s, which runs: Kubernetes's data would not go back with it", to, from)
	case b[1] > a[1]+1:
		return fmt.Errorf("Talos goes one minor version at a time: v%d.%d comes before %s", a[0], a[1]+1, to)
	}
	return nil
}

// Release is a version of Talos.
type Release struct {
	Version   string `json:"version"`
	Published string `json:"published"` // 2026-12-15
	Notes     string `json:"notes"`     // where its release notes are
}

// Offers are the releases to go to from running: the latest patch of its
// own minor version, and the latest of the next.
func Offers(running string, all []Release) []Release {
	a, ok := parse(running)
	if !ok {
		return nil
	}
	var out []Release
	for _, minor := range []int{a[1], a[1] + 1} {
		best, patch := -1, -1
		if minor == a[1] {
			patch = a[2]
		}
		for i, r := range all {
			if b, ok := parse(r.Version); ok && b[0] == a[0] && b[1] == minor && b[2] > patch {
				best, patch = i, b[2]
			}
		}
		if best >= 0 {
			out = append(out, all[best])
		}
	}
	return out
}
