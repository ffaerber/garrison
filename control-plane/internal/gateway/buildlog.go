package gateway

import (
	"context"
	"fmt"
	"strings"

	"garrison/control-plane/internal/gitserver"
)

// buildLog is how the newest build of a change, or of a branch, went, with
// the end of its log, as the person may read it. An agent whose build
// failed could only run the tests again in its own workspace, where they
// passed, and never saw the line that said what the image lacked.
func (t *Tools) buildLog(ctx context.Context, p Person, a args) (string, error) {
	if err := validOrg(a.Unit); err != nil {
		return "", err
	}
	if err := validRepo(a.Repo); err != nil {
		return "", err
	}
	n := a.Lines
	if n <= 0 || n > 500 {
		n = 100
	}
	branch := a.Branch
	if branch == "" {
		branch = "main"
	}
	what := fmt.Sprintf("the branch %s of %s/%s", branch, a.Unit, a.Repo)
	var list []gitserver.Build
	var err error
	if a.Number > 0 {
		what = fmt.Sprintf("%s/%s#%d", a.Unit, a.Repo, a.Number)
		list, err = t.Git.ChangeBuilds(ctx, p.Name, a.Unit, a.Repo, a.Number)
	} else {
		list, err = t.Git.BranchBuilds(ctx, p.Name, a.Unit, a.Repo, branch)
	}
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "No build of " + what + " yet. A repo is built when it has .garrison/build.yaml, a few seconds after a push.", nil
	}
	b, text, err := t.Git.BuildWithLog(ctx, p.Name, a.Unit, a.Repo, list[0].ID)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	left := ""
	if len(lines) > n {
		left = fmt.Sprintf("[%d older lines left out]\n", len(lines)-n)
		lines = lines[len(lines)-n:]
	}
	return fmt.Sprintf("%s%s\nbuild %d of %s, %.12s: %s\n", left, strings.Join(lines, "\n"), b.ID, what, b.SHA, b.State), nil
}
