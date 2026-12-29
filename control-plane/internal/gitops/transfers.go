package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
)

// transfers carries out the transfer requests of every unit's config,
// transfers/*.yaml: an app moves to another unit (docs/ontology.md,
// Research and development). Each runs once per commit until the deployer
// restarts, and takes itself out of the config when it is done. They run
// before the units' apps are synced, which then take the old environments
// down and deploy the new ones, on the data the transfer renamed.
func (c *Config) transfers(ctx context.Context, units []string, deployed map[string]App) {
	for _, ns := range units {
		cfgDir := filepath.Join(c.WorkDir, "apps", ns, "config", "@main")
		files, _ := filepath.Glob(filepath.Join(cfgDir, stack.TransferDir, "*.yaml"))
		if len(files) == 0 {
			continue
		}
		for _, file := range files {
			rel := stack.TransferDir + "/" + filepath.Base(file)
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			t, err := stack.ParseTransfer(data, ns)
			if err != nil {
				continue // the approval check said so; the deployer does nothing
			}
			id, err := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", rel)
			if err != nil || id == "" {
				continue
			}
			key := ns + "/" + rel + "@" + id
			if c.transferTried == nil {
				c.transferTried = map[string]bool{}
			}
			if c.transferTried[key] {
				continue
			}
			c.transferTried[key] = true
			log.Printf("apps: transferring %s of %s to %s, as %s asks", t.What(), ns, t.To, rel)
			ev := events.Event{Kind: events.KindTransfer, Status: events.StatusRunning, Unit: ns, Commit: id, Repo: t.Repo,
				Title: fmt.Sprintf("moving %s from %s to %s, as %s asks", t.What(), ns, t.To, rel), Key: "transfer:" + key}
			c.record(ctx, ev)
			started := time.Now()
			err = c.transfer(ctx, ns, cfgDir, rel, t, deployed)
			if err != nil {
				log.Printf("apps: %s/config/%s: %v", ns, rel, err)
				ev.Status, ev.Detail = events.StatusFailed, err.Error()
				ev.Title = fmt.Sprintf("%s did not move from %s to %s", t.What(), ns, t.To)
			} else {
				ev.Status = events.StatusOK
				ev.Title = fmt.Sprintf("moved %s from %s to %s in %s", t.What(), ns, t.To, time.Since(started).Round(time.Second))
				if t.Stack != "" {
					ev.Link = "https://" + stack.Short(t.Named(t.Stack)+"."+t.To) + "." + c.Domain
				}
			}
			c.record(ctx, ev)
		}
	}
}

// transfer carries out one transfer request, rel of ns's config at
// cfgDir. Each step can be run again: a transfer that failed half way
// resumes where it stopped on its next try.
func (c *Config) transfer(ctx context.Context, ns, cfgDir, rel string, t *stack.Transfer, deployed map[string]App) error {
	if _, err := c.Git.Unit(ctx, t.To); err != nil {
		return fmt.Errorf("there is no unit %s: %w", t.To, err)
	}
	files := map[string][]byte{} // for the new unit's config
	gone := map[string][]byte{}  // out of the old unit's config: nil each
	// The stack, read as each unit has it, and its environments' data.
	if t.Stack != "" {
		path := stack.Dir + "/" + t.Stack + ".yaml"
		data, err := os.ReadFile(filepath.Join(cfgDir, path))
		switch {
		case errors.Is(err, os.ErrNotExist):
			// Moved already: a transfer resumed.
		case err != nil:
			return err
		default:
			from, err := stack.ParseIn(data, ns, t.Stack)
			if err != nil {
				return err
			}
			// Its images of the registry are named after the unit: the
			// stack names them after the new one.
			data = renameRepo(renameImages(data, c.Domain, ns, t.To), c.Domain, t)
			to, err := stack.ParseIn(data, t.To, t.Named(t.Stack))
			if err != nil {
				return err
			}
			for _, env := range from.EnvironmentNames() {
				app, ok := deployed[appKey(ns, t.Stack, env)]
				if !ok || stack.IsPreview(env) {
					continue
				}
				if err := c.copyImages(ctx, from, to, app.Commit); err != nil {
					return fmt.Errorf("the images of %s: %w", app.Stack, err)
				}
				if err := apply.TransferEnv(ctx, c.Run, "", from, to, env); err != nil {
					return fmt.Errorf("the data of %s: %w", app.Stack, err)
				}
			}
			files[stack.Dir+"/"+t.Named(t.Stack)+".yaml"], gone[path] = data, nil
		}
	}
	// The repo, with its history: the Git server moves it, and
	// redirects the old address.
	if t.Repo != "" {
		if _, err := c.Git.Repo(ctx, ns, t.Repo); err == nil {
			if _, err := c.Git.MoveRepo(ctx, ns, t.Repo, t.To, t.Named(t.Repo)); err != nil {
				return err
			}
		} else if _, err := c.Git.Repo(ctx, t.To, t.Named(t.Repo)); err != nil {
			return fmt.Errorf("the repo %s is neither in %s nor in %s", t.Repo, ns, t.To)
		}
	}
	// Its routines.
	if len(t.Routines) > 0 {
		data, err := os.ReadFile(filepath.Join(cfgDir, routinesFile))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		taken, kept, ok := stack.SplitRoutines(data, t.Routines)
		if !ok {
			return fmt.Errorf("%s is not a list of routines", routinesFile)
		}
		if taken != "" {
			if is := t.Named(t.Repo); is != t.Repo {
				taken = regexp.MustCompile(`\brepo: *`+regexp.QuoteMeta(t.Repo)+`\b`).ReplaceAllString(taken, "repo: "+is)
			}
			have, err := c.file(ctx, t.To, routinesFile)
			if err != nil {
				return err
			}
			names := stack.RoutineNames([]byte(have))
			if clash := slices.DeleteFunc(slices.Clone(t.Routines), func(r string) bool { return !slices.Contains(names, r) }); len(clash) > 0 {
				return fmt.Errorf("%s has routines called %s already", t.To, strings.Join(clash, ", "))
			}
			merged, ok := stack.AppendRoutines([]byte(have), taken)
			if !ok {
				return fmt.Errorf("%s's %s is not a list of routines", t.To, routinesFile)
			}
			files[routinesFile] = []byte(merged)
			gone[routinesFile] = []byte(kept)
			if kept == "" {
				gone[routinesFile] = nil
			}
		}
	}
	// Its secrets, encrypted again with the new unit's key.
	if len(t.Secrets) > 0 {
		if c.Keys == nil {
			return errors.New("the deployer holds no keys, so it cannot move secrets")
		}
		recipients, err := c.Keys.Recipients(ctx, t.To)
		if err != nil {
			return fmt.Errorf("the keys of %s: %w", t.To, err)
		}
		for _, name := range t.Secrets {
			path := secrets.Path(name)
			data, err := os.ReadFile(filepath.Join(cfgDir, path))
			if errors.Is(err, os.ErrNotExist) {
				continue // moved already
			}
			if err != nil {
				return err
			}
			value, err := c.Keys.Decrypt(ctx, ns, data)
			if err != nil {
				return fmt.Errorf("the secret %s: %w", name, err)
			}
			enc, err := secrets.Encrypt(ctx, secrets.Runner(c.Run), recipients, value)
			if err != nil {
				return fmt.Errorf("the secret %s: %w", name, err)
			}
			files[path], gone[path] = enc, nil
		}
		want := secrets.SOPSFile(c.Domain, recipients)
		if have, err := c.file(ctx, t.To, secrets.SOPSConfig); err != nil {
			return err
		} else if have != want {
			files[secrets.SOPSConfig] = []byte(want)
		}
	}
	// First the new unit's config, then the old one's, with the request
	// itself: until the second commit, a resumed transfer finds the files
	// written already and writes them again unchanged.
	msg := fmt.Sprintf("%s comes from %s (%s/config/%s, approved by both units' admins)", stack.Capital(t.What()), ns, ns, rel)
	if err := c.commit(ctx, t.To, msg, files); err != nil {
		return fmt.Errorf("writing %s/config: %w", t.To, err)
	}
	gone[rel] = nil
	msg = fmt.Sprintf("%s went to %s, as %s asked", stack.Capital(t.What()), t.To, rel)
	if err := c.commit(ctx, ns, msg, gone); err != nil {
		return fmt.Errorf("writing %s/config: %w", ns, err)
	}
	return nil
}

// routinesFile is a unit's routines, in its config (agents.RoutinesFile).
const routinesFile = "routines.yaml"

// copyImages copies the images of the installation's registry that the
// environment at commit runs, from the old unit's names to the new one's.
func (c *Config) copyImages(ctx context.Context, from, to *stack.Stack, commit string) error {
	prefix := render.Registry(c.Domain) + "/"
	for _, name := range from.ServiceNames() {
		was, ok1 := strings.CutPrefix(render.Image(from.Services[name].Image, c.Domain, commit), prefix)
		is, ok2 := strings.CutPrefix(render.Image(to.Services[name].Image, c.Domain, commit), prefix)
		if !ok1 || !ok2 || was == is || strings.Contains(was, "{{") {
			// The same name, or another repo's image ({{commit:<repo>}}):
			// not copied, so the environment waits for that repo's next
			// build in the new unit.
			continue
		}
		oldPath, tag, _ := strings.Cut(was, ":")
		newPath, _, _ := strings.Cut(is, ":")
		if tag == "" {
			tag = "latest"
		}
		if err := c.copyImage(ctx, oldPath, newPath, tag); err != nil {
			return err
		}
	}
	return nil
}

// file is a file of a unit's config on main, "" if it does not exist.
func (c *Config) file(ctx context.Context, ns, path string) (string, error) {
	return c.repoFile(ctx, ns, "config", path)
}

// commit writes files (nil: deletes) to the main branch of a unit's
// config in one commit, as the platform's account, which alone may push
// there (the members sync protects it): the transfer was approved as a
// change, and this carries out what it says. Files as they are already
// are left out; nothing to write, no commit.
func (c *Config) commit(ctx context.Context, ns, message string, files map[string][]byte) error {
	var ops []gitserver.FileChange
	for _, path := range slices.Sorted(maps.Keys(files)) {
		have, err := c.Git.Read(ctx, ns, "config", path, "main")
		there := err == nil
		if err != nil && !errors.Is(err, gitserver.ErrNotFound) {
			return err
		}
		want := files[path]
		switch {
		case want == nil && !there:
			continue
		case want == nil:
			ops = append(ops, gitserver.FileChange{Path: path, Delete: true})
		case there && bytes.Equal(have, want):
			continue
		default:
			ops = append(ops, gitserver.FileChange{Path: path, Content: want})
		}
	}
	if len(ops) == 0 {
		return nil
	}
	_, err := c.Git.Commit(ctx, ns, "config", gitserver.CommitIn{Branch: "main", Message: message, Files: ops})
	return err
}

// renameImages names a stack file's images of the installation's registry
// after the unit to instead of from: {{registry}}/<from>/... and
// <registry>/<from>/... Other images stay.
func renameImages(data []byte, domain, from, to string) []byte {
	r := strings.NewReplacer("{{registry}}/"+from+"/", "{{registry}}/"+to+"/", render.Registry(domain)+"/"+from+"/", render.Registry(domain)+"/"+to+"/")
	return []byte(r.Replace(string(data)))
}

// renameRepo has a stack file, whose images are the new unit's already
// (renameImages), name its repo as it is called there (Transfer.Named).
func renameRepo(data []byte, domain string, t *stack.Transfer) []byte {
	is := t.Named(t.Repo)
	if t.Repo == "" || is == t.Repo {
		return data
	}
	out := regexp.MustCompile(`(?m)^source: *["']?`+regexp.QuoteMeta(t.Repo)+`["']? *$`).ReplaceAllString(string(data), "source: "+is)
	for _, registry := range []string{"{{registry}}", render.Registry(domain)} {
		out = strings.ReplaceAll(out, registry+"/"+t.To+"/"+t.Repo+":", registry+"/"+t.To+"/"+is+":")
	}
	return []byte(out)
}
