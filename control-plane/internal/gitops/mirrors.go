package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
)

// pushMirror is one of a repo's push mirrors in Gitea.
type pushMirror struct {
	RemoteName    string `json:"remote_name"`
	RemoteAddress string `json:"remote_address"`
	LastError     string `json:"last_error"`
}

// syncMirrors makes each unit's repos' push mirrors in Gitea what its
// mirrors.yaml says: one per entry, with the token from the unit's secret,
// pushing after every push and every so often; and none else. Gitea keeps
// the token; it is never shown. The feed records each mirror made or
// removed, and an error Gitea reports for one.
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
	path := fmt.Sprintf("/repos/%s/%s/push_mirrors", ns, repo)
	var have []pushMirror
	if err := c.get(ctx, path, &have); err != nil {
		return err
	}
	mine := map[string]bool{}
	for _, m := range want {
		if m.Repo != repo {
			continue
		}
		mine[m.To] = true
		if i := indexMirror(have, m.To); i >= 0 {
			if e := have[i].LastError; e != "" && c.mirrorErr[ns+"/"+repo+" "+m.To] != e {
				c.mirrorErr[ns+"/"+repo+" "+m.To] = e
				c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusFailed, Unit: ns, Repo: repo,
					Title: fmt.Sprintf("%s/%s was not pushed to %s", ns, repo, m.To), Detail: e, Key: "mirror:" + ns + "/" + repo + " " + m.To + ":" + e})
			}
			continue
		}
		token, err := secretValue(ctx, keys, ns, cfg, m.Token)
		if err != nil {
			return err
		}
		body, _ := json.Marshal(map[string]any{"remote_address": m.To, "remote_username": m.Username, "remote_password": strings.TrimSpace(token),
			"interval": m.Every.String(), "sync_on_commit": true})
		if err := c.send(ctx, http.MethodPost, path, body); err != nil {
			return fmt.Errorf("to %s: %w", m.To, err)
		}
		c.mirrored[ns+"/"+repo] = true
		log.Printf("mirrors: %s/%s pushes to %s", ns, repo, m.To)
		c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusOK, Unit: ns, Repo: repo,
			Title: fmt.Sprintf("%s/%s is copied to %s after every push", ns, repo, m.To), Key: "mirror:" + ns + "/" + repo + " " + m.To})
	}
	for _, h := range have {
		if mine[h.RemoteAddress] {
			continue
		}
		if err := c.send(ctx, http.MethodDelete, path+"/"+h.RemoteName, nil); err != nil {
			return err
		}
		log.Printf("mirrors: %s/%s no longer pushes to %s", ns, repo, h.RemoteAddress)
		c.record(ctx, events.Event{Kind: events.KindMirror, Status: events.StatusOK, Unit: ns, Repo: repo,
			Title: fmt.Sprintf("%s/%s is no longer copied to %s", ns, repo, h.RemoteAddress), Key: "mirror-gone:" + ns + "/" + repo + " " + h.RemoteAddress + ":" + h.RemoteName})
	}
	if len(mine) == 0 {
		delete(c.mirrored, ns+"/"+repo)
	}
	return nil
}

func indexMirror(have []pushMirror, to string) int {
	for i, h := range have {
		if h.RemoteAddress == to {
			return i
		}
	}
	return -1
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

// send calls the Gitea API with body, as the deployer's account.
func (c *Config) send(ctx context.Context, method, path string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, method, c.giteaURL()+"/api/v1"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.User, c.password)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("gitea %s %s: %s %s", method, path, resp.Status, e.Message)
	}
	return nil
}
