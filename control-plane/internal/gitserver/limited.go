package gitserver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A limited token (docs/git.md, "A program of yours") is for a program that
// works on a person's repos from outside, such as a coding agent on their
// computer. It reads the repos it names and proposes changes to them
// (ForPrefix), until a day it ends by itself, and can do nothing else: not
// push a branch, merge, approve, make another token or see another repo. So
// what the program is talked into, or whoever finds the token, does no more
// than a proposal, which a person merges.

// MaxTokenDays is how long a token with an end may last.
const MaxTokenDays = 365

// limited tells whether the caller showed a limited token.
func (c *Caller) limited() bool { return c.Token != nil && len(c.Token.RepoIDs) > 0 }

// inScope tells whether the caller's token, if it is limited, is for the repo.
func (c *Caller) inScope(repo int64) bool {
	return !c.limited() || slices.Contains(c.Token.RepoIDs, repo)
}

// via names the program behind a limited token; "" for anyone else.
func (c *Caller) via() string {
	if c.limited() {
		return c.Token.Name
	}
	return ""
}

// mayAsk says why a limited token may not make the API request r, if so: it
// only reads its repos, and their builds (buildFor looks whose).
func (s *Server) mayAsk(c *Caller, r *http.Request) error {
	if !c.limited() {
		return nil
	}
	refused := fmt.Errorf("%w: this token only reads its repos and proposes changes to them, with git push origin HEAD:%smain", ErrForbidden, ForPrefix)
	if r.Method != http.MethodGet {
		return refused
	}
	if unit, name := r.PathValue("unit"), r.PathValue("repo"); unit != "" && name != "" {
		var repo *Repo
		if err := s.Store.View(func(tx *Tx) (err error) { repo, err = tx.Repo(unit, name); return }); err != nil || !c.inScope(repo.ID) {
			return ErrNotFound
		}
		return nil
	}
	if strings.HasPrefix(r.URL.Path, "/v1/builds/") {
		return nil
	}
	return refused
}

// limit makes tok what in asks for: when it ends, and the repos of account a
// it is for.
func (t *Tx) limit(tok *Token, a *Account, in TokenIn) error {
	if in.Days < 0 || in.Days > MaxTokenDays {
		return fmt.Errorf("%w: a token lasts 1 to %d days", ErrInvalid, MaxTokenDays)
	}
	if in.Days > 0 {
		end := time.Now().UTC().Add(time.Duration(in.Days) * 24 * time.Hour)
		tok.Expires = &end
	}
	if len(in.Repos) == 0 {
		return nil
	}
	if in.Days == 0 || a.Kind != KindPerson || len(in.Repos) > 50 {
		return fmt.Errorf("%w: a token for some repos is a person's, for at most 50 repos, and ends some day", ErrInvalid)
	}
	for _, full := range in.Repos {
		unit, name, _ := strings.Cut(full, "/")
		repo, err := t.Repo(unit, name)
		if err != nil {
			return fmt.Errorf("%w: there is no repo %s", ErrInvalid, full)
		}
		u, err := t.Unit(repo.Unit)
		if err != nil {
			return err
		}
		if LevelOf(a, u, repo) < Write {
			return fmt.Errorf("%w: %s may not write to %s", ErrInvalid, a.Name, full)
		}
		if !slices.Contains(tok.RepoIDs, repo.ID) {
			tok.RepoIDs, tok.Repos = append(tok.RepoIDs, repo.ID), append(tok.Repos, repo.Full())
		}
	}
	return nil
}
