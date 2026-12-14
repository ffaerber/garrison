package gitops

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// renameMachines carries out garrison/config's rename requests,
// machines/renames/*.yaml: each sync takes each one a step on
// (apply.RenameMachine) until the machine has its new name. The feed
// records its start, its end and what went wrong, each once.
func (c *Config) renameMachines(ctx context.Context, cfgDir string) {
	files, _ := filepath.Glob(filepath.Join(cfgDir, stack.RenameDir, "*.yaml"))
	for _, file := range files {
		rel := stack.RenameDir + "/" + filepath.Base(file)
		data, err := os.ReadFile(file)
		var r *stack.Rename
		if err == nil {
			r, err = stack.ParseRename(data)
		}
		id, _ := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", rel)
		key := "rename:" + rel + "@" + id
		if c.renamed[key] {
			continue
		}
		ev := events.Event{Kind: events.KindRename, Unit: c.Org, Commit: id, Key: key}
		if err != nil {
			c.renameFailed(ctx, ev, key, fmt.Errorf("%s/config/%s: %w", c.Org, rel, err))
			continue
		}
		step, err := apply.RenameMachine(ctx, c.Run, r.From, r.To, time.Now())
		if err != nil {
			ev.Title = fmt.Sprintf("%s was not renamed %s", r.From, r.To)
			c.renameFailed(ctx, ev, key, err)
			continue
		}
		switch step {
		case apply.RenameStarted:
			log.Printf("machines: renaming %s to %s, as %s asks", r.From, r.To, rel)
			ev.Status = events.StatusRunning
			ev.Title = fmt.Sprintf("renaming the machine %s to %s, as %s asks: what runs there stops for a minute or two", r.From, r.To, rel)
			c.record(ctx, ev)
		case apply.RenameDone:
			log.Printf("machines: %s is %s now", r.From, r.To)
			if c.renamed == nil {
				c.renamed = map[string]bool{}
			}
			c.renamed[key] = true
			ev.Status = events.StatusOK
			ev.Title = fmt.Sprintf("renamed the machine %s to %s", r.From, r.To)
			if b, err := os.ReadFile(filepath.Join(cfgDir, stack.CopiesFile)); err == nil && strings.Contains(string(b), r.From) {
				ev.Detail = fmt.Sprintf("%s still names %s: change it to %s.", stack.CopiesFile, r.From, r.To)
			}
			c.record(ctx, ev)
		}
	}
}

// renameFailed records a rename's failure in the feed once per reason.
func (c *Config) renameFailed(ctx context.Context, ev events.Event, key string, err error) {
	log.Printf("machines: %v", err)
	if c.renameErr == nil {
		c.renameErr = map[string]string{}
	}
	if c.renameErr[key] == err.Error() {
		return
	}
	c.renameErr[key] = err.Error()
	ev.Status, ev.Detail = events.StatusFailed, err.Error()
	if ev.Title == "" {
		ev.Title = "a rename of a machine could not be read"
	}
	ev.Key = key + ":failed"
	c.record(ctx, ev)
}
