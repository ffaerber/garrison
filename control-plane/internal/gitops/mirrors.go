package gitops

import (
	"context"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
)

// syncMirrors makes each unit's repos' mirrors in the Git server what its
// mirrors.yaml says: one per entry, with the token from the unit's secret,
// pushed after every push; and none else. The Git server keeps the token;
// it is never shown. The feed records each mirror made or removed, and an
// error the Git server reports for one.
func (c *Config) syncMirrors(ctx context.Context, keys Decrypter, cfgDirs map[string]string) error {
	if c.mirrorErr == nil {
		c.mirrorErr = map[string]string{}
	}
	var errs []error
	for ns, cfg := range cfgDirs {
		if ns == c.Org {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cfg, stack.MirrorsFile))
		want := &stack.Mirrors{}
		if err == nil {
			if want, err = stack.ParseMirrors(data); err != nil {
				errs = append(errs, fmt.Errorf("%s/config/%s: %w", ns, stack.MirrorsFile, err))
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		repos := map[string]bool{}
		for _, m := range want.Mirrors {
			repos[m.Repo] = true
		}
		// Repos that had mirrors keep being looked at, so a mirror taken
		// out of the file goes.
		if c.mirrored == nil {
			c.mirrored = map[string]bool{}
		}
		for k := range c.mirrored {
			if unit, repo, _ := strings.Cut(k, "/"); unit == ns {
				repos[repo] = true
			}
		}
		for repo := range repos {
			if err := c.syncRepoMirrors(ctx, keys, ns, cfg, repo, want.Mirrors); err != nil {
				errs = append(errs, fmt.Errorf("mirrors of %s/%s: %w", ns, repo, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (c *Config) syncRepoMirrors(ctx context.Context, keys Decrypter, ns, cfg, repo string, want []stack.Mirror) error {
	r, err := c.Git.Repo(ctx, ns, repo)
	if err != nil {
		return err
	}
	have := map[string]gitserver.Mirror{}
	for _, m := range r.Mirrors {
		have[m.URL] = m
	}
	var mine []stack.Mirror
	for _, m := range want {
		if m.Repo == repo {
			mine = append(mine, m)
		}
	}
	same := len(mine) == len(have)
	for _, m := range mine {
		h, ok := have[m.To]
		same = same && ok && h.Username == m.Username
	}
	if same {
		for _, m := range mine {
			if e := have[m.To].LastError; e != "" && c.mirrorErr[ns+"/"+repo+" "+m.To] != e {
				c.mirrorErr[ns+"/"+repo+" "+m.To] = e
				c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusFailed, Unit: ns, Repo: repo,
					Title: fmt.Sprintf("%s/%s was not pushed to %s", ns, repo, m.To), Detail: e, Key: "mirror:" + ns + "/" + repo + " " + m.To + ":" + e})
			}
		}
		if len(mine) == 0 {
			delete(c.mirrored, ns+"/"+repo)
		}
		return nil
	}
	// Set anew, every token with it: the Git server shows none back.
	var put []gitserver.Mirror
	for _, m := range mine {
		token, err := secretValue(ctx, keys, ns, cfg, m.Token)
		if err != nil {
			return err
		}
		put = append(put, gitserver.Mirror{URL: m.To, Username: m.Username, Password: strings.TrimSpace(token)})
	}
	if err := c.Git.PutMirrors(ctx, ns, repo, put); err != nil {
		return err
	}
	for _, m := range mine {
		if _, ok := have[m.To]; ok {
			continue
		}
		c.mirrored[ns+"/"+repo] = true
		log.Printf("mirrors: %s/%s pushes to %s", ns, repo, m.To)
		c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusOK, Unit: ns, Repo: repo,
			Title: fmt.Sprintf("%s/%s is copied to %s after every push", ns, repo, m.To), Key: "mirror:" + ns + "/" + repo + " " + m.To})
	}
	for to := range have {
		if slices.ContainsFunc(mine, func(m stack.Mirror) bool { return m.To == to }) {
			continue
		}
		log.Printf("mirrors: %s/%s no longer pushes to %s", ns, repo, to)
		c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusOK, Unit: ns, Repo: repo,
			Title: fmt.Sprintf("%s/%s is no longer copied to %s", ns, repo, to), Key: "mirror-gone:" + ns + "/" + repo + " " + to + ":" + time.Now().UTC().Format(time.RFC3339)})
	}
	if len(mine) == 0 {
		delete(c.mirrored, ns+"/"+repo)
	}
	return nil
}

// secretValue is the unit ns's secret name, decrypted.
func secretValue(ctx context.Context, keys Decrypter, ns, cfg, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(cfg, secrets.Dir, name+".yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s has no secret %s: an admin sets it on the dashboard's Secrets page", ns, name)
	}
	if err != nil {
		return "", err
	}
	return keys.Decrypt(ctx, ns, data)
}
