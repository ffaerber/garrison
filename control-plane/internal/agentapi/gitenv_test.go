package agentapi

import (
	"context"
	"fmt"
	"testing"

	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
)

// newGit is a Git server and the gateway's client of it, as the platform.
func newGit(t *testing.T) (*gittest.Env, *gateway.Gitea) {
	env := gittest.New(t)
	return env, &gateway.Gitea{Git: env.Git, User: gittest.Platform}
}

// unitGit is a Git server with unit ns: admins and members as given, its
// config's members.yaml saying so, and the repos named, each with a README.
func unitGit(t *testing.T, ns string, admins, members []string, repos ...string) (*gittest.Env, *gateway.Gitea) {
	env, g := newGit(t)
	addUnit(env, ns, admins, members, repos...)
	return env, g
}

// addUnit adds unit ns to env, as unitGit makes it.
func addUnit(env *gittest.Env, ns string, admins, members []string, repos ...string) {
	env.Unit(ns, admins, members)
	roster := fmt.Sprintf("admins: %s\n", list(admins))
	if len(members) > 0 {
		roster += fmt.Sprintf("members: %s\n", list(members))
	}
	env.Repo(ns, "config", map[string]string{"members.yaml": roster})
	for _, r := range repos {
		env.Repo(ns, r, map[string]string{"README.md": r + "\n"})
	}
}

func list(names []string) string {
	out := "["
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out + "]"
}

// push moves main of ns/repo with a commit of its own and returns it.
func push(env *gittest.Env, ns, repo string, files map[string]string) string {
	return env.Write(ns, repo, "main", fmt.Sprintf("Push %v", files), files)
}

// short is a commit as the routines name it.
func short(sha string) string { return fmt.Sprintf("%.12s", sha) }

// makeTag tags main of ns/repo.
func makeTag(t *testing.T, env *gittest.Env, ns, repo, name string) {
	t.Helper()
	if err := env.Git.MakeTag(context.Background(), ns, repo, name, "main"); err != nil {
		t.Fatal(err)
	}
}

// mainSHA is where main of ns/repo is.
func mainSHA(env *gittest.Env, ns, repo string) string {
	bs, _ := env.Git.Branches(context.Background(), ns, repo)
	for _, b := range bs {
		if b.Name == "main" {
			return b.SHA
		}
	}
	return ""
}

var _ gitserver.BranchOut
