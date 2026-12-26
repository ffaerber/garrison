package gitops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// offsiteState is the deployer's file of when each off-site backup last
// succeeded.
const offsiteState = "offsite.json"

// offsite is when each off-site backup last succeeded, and which runs.
type offsite struct {
	mu      sync.Mutex
	last    map[string]time.Time
	running map[string]bool
	loaded  bool
}

// Restic runs restic with env, stdin and the args; tests replace it.
type Restic func(ctx context.Context, env []string, stdin io.Reader, args ...string) ([]byte, error)

func execRestic(ctx context.Context, env []string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "restic", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("restic %s: %v: %s", args[0], err, strings.TrimSpace(lastLine(errb.String())))
	}
	return out.Bytes(), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// backUpOffsite starts the off-site backups storage/offsite.yaml of
// garrison's config asks for that are due (docs/storage.md, Copies and
// backups): for each, every machine's data (garrison/ns and garrison/system)
// as one replication stream each (zfs send -R of a fresh snapshot) into
// the restic repository, encrypted by restic with the repository's
// password, then restic's forget by keep. Each runs beside the syncs; the
// feed records it.
func (c *Config) backUpOffsite(ctx context.Context, cfgDir string) {
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.OffsiteFile))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var o *stack.Offsite
	if err == nil {
		o, err = stack.ParseOffsite(data)
	}
	if err != nil {
		log.Printf("offsite: %s/config/%s: %v", c.Org, stack.OffsiteFile, err)
		return
	}
	st := &c.offsite
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded {
		st.last, st.running, st.loaded = map[string]time.Time{}, map[string]bool{}, true
		if b, err := os.ReadFile(filepath.Join(c.WorkDir, offsiteState)); err == nil {
			json.Unmarshal(b, &st.last)
		}
	}
	now := time.Now()
	for _, b := range o.Offsite {
		key := b.To
		if st.running[key] || now.Sub(st.last[key]) < b.Every {
			continue
		}
		env, err := c.resticEnv(ctx, cfgDir, b)
		if err != nil {
			log.Printf("offsite: %s: %v", b.To, err)
			c.record(ctx, events.Event{Kind: events.KindOffsite, Status: events.StatusFailed, Unit: c.Org,
				Title: "no off-site backup to " + redact(b.To), Detail: err.Error(), Key: "offsite:" + b.To + "@" + now.UTC().Format("2006010215")})
			continue
		}
		st.running[key] = true
		go c.backUpOne(ctx, key, b, env)
	}
}

// resticEnv is restic's environment for b: the repository and its
// password, and the credentials, from garrison's secrets.
func (c *Config) resticEnv(ctx context.Context, cfgDir string, b stack.Backup) ([]string, error) {
	if c.Keys == nil {
		return nil, errors.New("the deployer has no keys to read the secrets with")
	}
	pw, err := secretValue(ctx, c.Keys, c.Org, cfgDir, b.Password)
	if err != nil {
		return nil, err
	}
	env := []string{"RESTIC_REPOSITORY=" + b.To, "RESTIC_PASSWORD=" + strings.TrimSpace(pw), "RESTIC_CACHE_DIR=" + filepath.Join(c.WorkDir, "restic-cache")}
	if b.Env != "" {
		more, err := secretValue(ctx, c.Keys, c.Org, cfgDir, b.Env)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(strings.NewReader(more))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if k, _, ok := strings.Cut(line, "="); ok && k != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(k, "RESTIC_PASSWORD") {
				env = append(env, line)
			}
		}
	}
	return env, nil
}

// backUpOne sends every machine's data to b's repository.
func (c *Config) backUpOne(ctx context.Context, key string, b stack.Backup, env []string) {
	st := &c.offsite
	started := time.Now()
	restic := c.Restic
	if restic == nil {
		restic = execRestic
	}
	source := c.Source
	if source == nil {
		source = apply.NodeSource(c.Run)
	}
	stamp := apply.SnapshotStamp(started)
	ev := events.Event{Kind: events.KindOffsite, Status: events.StatusRunning, Unit: c.Org,
		Title: "backing up every machine's data off-site, to " + redact(b.To), Key: "offsite:" + key + "@" + stamp}
	c.record(ctx, ev)
	err := c.backUp(ctx, restic, source, env, b, stamp)
	if err != nil {
		log.Printf("offsite: %s: %v", redact(b.To), err)
		ev.Status, ev.Detail, ev.Title = events.StatusFailed, err.Error(), "the off-site backup to "+redact(b.To)+" failed"
	} else {
		ev.Status, ev.Title = events.StatusOK, fmt.Sprintf("backed up every machine's data off-site, to %s, in %s", redact(b.To), time.Since(started).Round(time.Second))
	}
	c.record(ctx, ev)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.running[key] = false
	if err == nil {
		st.last[key] = started
		if js, err := json.Marshal(st.last); err == nil {
			durable.Write(filepath.Join(c.WorkDir, offsiteState), js, 0o600)
		}
	}
}

func (c *Config) backUp(ctx context.Context, restic Restic, source apply.Source, env []string, b stack.Backup, stamp string) error {
	// A new repository is made first; one that exists answers cat config.
	if _, err := restic(ctx, env, nil, "cat", "config"); err != nil {
		if _, ierr := restic(ctx, env, nil, "init"); ierr != nil {
			return fmt.Errorf("the repository cannot be opened (%v) nor made: %w", err, ierr)
		}
	}
	nodes, err := apply.Nodes(ctx, c.Run)
	if err != nil {
		return err
	}
	var errs []error
	for _, node := range nodes {
		for _, ds := range apply.Offsite(ctx, c.Run, node) {
			snap, err := apply.SnapshotForOffsite(ctx, c.Run, node, ds, stamp)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			name := "/" + node + "/" + path.Base(ds) + ".zfs"
			err = source(ctx, node, []string{"zfs", "send", "-R", snap}, func(r io.Reader) error {
				_, err := restic(ctx, env, r, "backup", "--stdin", "--stdin-filename", name, "--host", node, "--tag", "garrison")
				return err
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("%s of %s: %w", ds, node, err))
			}
		}
	}
	keep := []string{"forget", "--tag", "garrison", "--group-by", "host,paths", "--prune"}
	for flag, n := range map[string]int{"--keep-daily": b.Keep.Daily, "--keep-weekly": b.Keep.Weekly, "--keep-monthly": b.Keep.Monthly} {
		if n > 0 {
			keep = append(keep, flag, strconv.Itoa(n))
		}
	}
	if len(errs) == 0 {
		if _, err := restic(ctx, env, nil, keep...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// redact is a repository's address without what may be secret in it.
func redact(to string) string {
	kind, rest, _ := strings.Cut(to, ":")
	if i := strings.Index(rest, "@"); i >= 0 {
		if j := strings.Index(rest, "://"); j >= 0 && j < i {
			rest = rest[:j+3] + "…" + rest[i:]
		}
	}
	return kind + ":" + rest
}
