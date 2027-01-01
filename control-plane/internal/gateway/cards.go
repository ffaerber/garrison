package gateway

import (
	"context"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"slices"
	"sync"

	"garrison/control-plane/internal/changes"
)

// The app's cards: changes in plain words, with what the person can do
// about them. Everything is read and done as the person, so the Git
// server's own rules decide what they see and may approve or merge; the
// app adds no right of its own.

// Card is one change as person sees it; ErrForbidden if they may not read
// the repo, an error with status 404 if there is none.
func (g *Git) Card(ctx context.Context, person, ns, repo string, n int) (changes.Card, error) {
	if err := validOrg(ns); err != nil {
		return changes.Card{}, err
	}
	if err := validRepo(repo); err != nil {
		return changes.Card{}, err
	}
	git := g.as(person)
	p, err := git.Change(ctx, ns, repo, int64(n))
	if err != nil {
		return changes.Card{}, cardErr(err)
	}
	c := changes.Card{Unit: ns, Repo: repo, Number: int(p.Number), Title: p.Title, Body: p.Body, Author: p.Author,
		Base: p.Base, URL: p.URL, Created: p.Created, Merged: p.State == gitserver.Merged, Closed: p.State == gitserver.Closed,
		Mine: p.Author == person, Via: p.Via}
	files, err := git.ChangeFiles(ctx, ns, repo, p.Number)
	if err != nil {
		return c, cardErr(err)
	}
	for _, f := range files {
		c.Files = append(c.Files, changes.File{Path: f.Path, Status: f.Status})
	}
	if c.Open() {
		// Asked as the platform: people may not read the rules.
		r, err := g.Git.Repo(ctx, ns, repo)
		if err != nil {
			return c, err
		}
		c.NoApproval = true
		for _, rule := range r.Rules {
			if rule.Branch == c.Base && rule.Approvals > 0 {
				c.NoApproval = false
			}
		}
	}
	if p.Auto != nil && c.Open() {
		c.Auto = p.Auto.By
	}
	c.Building = slices.Contains(p.Status.Why, gitserver.NotEnded)
	c.Approvals = p.Status.Approvers
	for _, a := range c.Approvals {
		if a == person {
			c.Approved = true
		}
	}
	for _, k := range p.Status.Checks {
		if k.Context == gitserver.ReviewContext {
			c.Review = k.State
		}
		c.Checks = append(c.Checks, changes.Check{Name: k.Context, State: k.State, Detail: k.Description})
	}
	return c, nil
}

// cardErr keeps the "404" that callers look for in a change not found.
func cardErr(err error) error {
	if notFound(err) {
		return fmt.Errorf("git: 404 %w", err)
	}
	return gerr(err)
}

// Diff is the change's diff, as Git writes it, read as person:
// ErrForbidden if they may not read the repo.
func (g *Git) Diff(ctx context.Context, person, ns, repo string, n int) (string, error) {
	if err := validOrg(ns); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	raw, err := g.as(person).Diff(ctx, ns, repo, int64(n))
	return raw, cardErr(err)
}

// Waiting lists the open changes person could act on: theirs, and others'
// in the units they are an admin of that they have not approved yet; at
// most limit.
func (g *Git) Waiting(ctx context.Context, person string, limit int) ([]changes.Card, error) {
	open, err := g.as(person).OpenChanges(ctx, 100)
	if err != nil {
		return nil, gerr(err)
	}
	// Which of them are theirs to act on: their own, and others' where
	// they are an admin.
	type pick struct {
		ns, repo string
		n        int
	}
	roles := map[string]string{}
	var picks []pick
	for _, is := range open {
		if is.Author != person {
			role, seen := roles[is.Unit]
			if !seen {
				r, err := g.Role(ctx, is.Unit, person)
				if err != nil {
					return nil, err
				}
				roles[is.Unit], role = r, r
			}
			if role != "admin" {
				continue
			}
		}
		picks = append(picks, pick{is.Unit, is.Repo, int(is.Number)})
		if len(picks) >= 2*limit {
			break // enough, even with some approved already
		}
	}
	// Their cards, a few at a time: the app waits for them.
	cards := make([]changes.Card, len(picks))
	errs := make([]error, len(picks))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, p := range picks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			cards[i], errs[i] = g.Card(ctx, person, p.ns, p.repo, p.n)
		}()
	}
	wg.Wait()
	var out []changes.Card
	for i, c := range cards {
		if len(out) >= limit {
			break
		}
		if errs[i] != nil {
			return out, errs[i]
		}
		if !c.Mine && c.Approved {
			continue // done their part
		}
		out = append(out, c)
	}
	return out, nil
}

// Approve approves a change as person.
func (g *Git) Approve(ctx context.Context, person, ns, repo string, n int) error {
	if err := validOrg(ns); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	_, err := g.as(person).Review(ctx, ns, repo, int64(n), gitserver.ReviewIn{State: gitserver.Approved, Body: "Approved in the app."})
	return gerr(err)
}

// WhenGreen has a change merged for person as soon as it may be, or with on
// false not any more.
func (g *Git) WhenGreen(ctx context.Context, person, ns, repo string, n int, on bool) error {
	if err := validOrg(ns); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	_, err := g.as(person).EditChange(ctx, ns, repo, int64(n), gitserver.ChangeEdit{Auto: &on})
	return gerr(err)
}

// Merge merges a change as person. Its branch goes with it, unless an app
// deploys from that branch (dev).
func (g *Git) Merge(ctx context.Context, person, ns, repo string, n int) error {
	if err := validOrg(ns); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	git := g.as(person)
	pr, err := git.Change(ctx, ns, repo, int64(n))
	if err != nil {
		return gerr(err)
	}
	keep := false
	if envs, err := g.environments(ctx, ns); err != nil {
		keep = true // not knowing, keep it
	} else {
		for _, e := range envs {
			if e.Repo == repo && e.Branch == pr.Head {
				keep = true
			}
		}
	}
	_, err = git.Merge(ctx, ns, repo, int64(n), gitserver.MergeIn{KeepBranch: &keep})
	return gerr(err)
}
