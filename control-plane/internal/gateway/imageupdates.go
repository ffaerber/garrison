package gateway

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/system"
)

// What an agent may merge by itself into a system stack that updates
// itself (updates with merge: auto in its .garrison/upkeep.yaml): newer
// releases of the images it already runs, within their major version, and
// nothing else. The gateway reads it from the files, not from what the
// agent or the pull request says.

// onlyImageUpdates refuses pr of org/repo unless it is only that.
func (t *Tools) onlyImageUpdates(ctx context.Context, org, repo string, pr *gitserver.ChangeOut) error {
	why := func(s string) error {
		return refused{fmt.Sprintf("%s/%s merges by itself only newer releases of the images it runs, and %s: leave it open for a root admin, and give its link", org, repo, s)}
	}
	files, err := t.Git.pullFiles(ctx, org, repo, int(pr.Number))
	if err != nil {
		return err
	}
	if len(files) != 1 || files[0] != system.Manifest {
		return why("this changes " + strings.Join(files, ", "))
	}
	before, ok, err := t.Git.raw(ctx, "", org, repo, system.Manifest, pr.Base)
	if err != nil {
		return err
	}
	after, found, err := t.Git.raw(ctx, "", org, repo, system.Manifest, pr.HeadSHA)
	if err != nil {
		return err
	}
	if !ok || !found {
		return why(system.Manifest + " is missing on one side")
	}
	if err := imageUpdates(before, after); err != nil {
		return why(err.Error())
	}
	return nil
}

var (
	imageLine = regexp.MustCompile(`^(\s*(?:- )?image:\s*)["']?([^\s"'#]+)["']?(\s*(?:#.*)?)$`)
	// v13.4.0-alpine: what is before the numbers, the numbers, the variant.
	imageTag = regexp.MustCompile(`^(v?)(\d+(?:\.\d+)*)(.*)$`)
	// A build's commit, which every release has another of: -8394d4f5b.
	buildSuffix = regexp.MustCompile(`^-[0-9a-f]{7,40}$`)
)

// imageUpdates tells whether after differs from before only in image:
// lines, each moved to a newer release of the same image, variant and major
// version; if not, the error says what else it does.
func imageUpdates(before, after string) error {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	if len(a) != len(b) {
		return fmt.Errorf("this adds or removes lines, or main has moved since")
	}
	moved := 0
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		x, y := imageLine.FindStringSubmatch(a[i]), imageLine.FindStringSubmatch(b[i])
		if x == nil || y == nil || x[1] != y[1] || x[3] != y[3] {
			return fmt.Errorf("line %d changes something else", i+1)
		}
		if err := newerImage(x[2], y[2]); err != nil {
			return err
		}
		moved++
	}
	if moved == 0 {
		return fmt.Errorf("this moves no image")
	}
	return nil
}

// newerImage tells whether to is a newer release of the image from, of the
// same variant and major version. A tag that begins with a year is a date:
// a new year is no major version.
func newerImage(from, to string) error {
	name, old := splitImage(from)
	name2, tag := splitImage(to)
	if name != name2 {
		return fmt.Errorf("%s is another image than %s", to, from)
	}
	x, y := imageTag.FindStringSubmatch(old), imageTag.FindStringSubmatch(tag)
	if x == nil || y == nil {
		return fmt.Errorf("%s to %s is not from one release's number to another's", from, tag)
	}
	if x[1] != y[1] || (x[3] != y[3] && !(buildSuffix.MatchString(x[3]) && buildSuffix.MatchString(y[3]))) {
		return fmt.Errorf("%s to %s is another variant, or no plain release", from, tag)
	}
	m, n := strings.Split(x[2], "."), strings.Split(y[2], ".")
	if len(m) != len(n) {
		return fmt.Errorf("%s to %s names the release less or more exactly", from, tag)
	}
	for i := range m {
		p, err1 := strconv.Atoi(m[i])
		q, err2 := strconv.Atoi(n[i])
		switch {
		case err1 != nil || err2 != nil:
			return fmt.Errorf("%s to %s: a number is too long", from, tag)
		case q == p:
			continue
		case q < p:
			return fmt.Errorf("%s to %s goes back", from, tag)
		case i == 0 && !(p >= 2000 && p < 2100 && q < 2100):
			return fmt.Errorf("%s to %s is a new major version", from, tag)
		}
		return nil
	}
	return fmt.Errorf("%s to %s is no newer release", from, tag)
}

// splitImage parts an image into its name and tag; one pinned by its digest
// keeps that in the tag, which then is no release's number.
func splitImage(image string) (name, tag string) {
	i := strings.LastIndex(image, ":")
	if i < 0 || strings.Contains(image[i:], "/") {
		return image, ""
	}
	if at := strings.Index(image, "@"); at >= 0 {
		return image[:at], image[at:]
	}
	return image[:i], image[i+1:]
}
