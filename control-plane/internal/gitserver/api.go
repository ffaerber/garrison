package gitserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The API's requests and answers. Client uses the same types.

// AccountIn makes or changes an account.
type AccountIn struct {
	Kind     string `json:"kind"`
	Email    string `json:"email,omitempty"`
	FullName string `json:"full_name,omitempty"`
	Root     bool   `json:"root,omitempty"`
	Reader   bool   `json:"reader,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
}

// TokenIn names a new token.
type TokenIn struct {
	Name string `json:"name"`
	// Days is how long it works; 0: until it is deleted.
	Days int `json:"days,omitempty"`
	// Repos, as <unit>/<repo>, make it a limited token (limited.go).
	Repos []string `json:"repos,omitempty"`
}

// TokenOut is a new token: its secret is shown only here.
type TokenOut struct {
	Token
	Secret string `json:"secret"`
}

// UnitIn makes or changes a unit.
type UnitIn struct {
	Description *string          `json:"description,omitempty"`
	Admins      []string         `json:"admins"`
	Members     []string         `json:"members"`
	Access      map[string]Level `json:"access,omitempty"`
}

// UnitOut is a unit, and what the caller may do in it.
type UnitOut struct {
	Unit
	Level Level `json:"level"`
}

// RepoIn makes or changes a repo; what is nil stays as it is.
type RepoIn struct {
	Description  *string           `json:"description,omitempty"`
	Private      *bool             `json:"private,omitempty"`
	Archived     *bool             `json:"archived,omitempty"`
	KeepBranches *bool             `json:"keep_branches,omitempty"`
	Access       *map[string]Level `json:"access,omitempty"` // the platform only
	Rules        *[]Rule           `json:"rules,omitempty"`  // the platform only
}

// RepoOut is a repo as the caller sees it.
type RepoOut struct {
	Repo
	Empty    bool   `json:"empty"`
	URL      string `json:"url"`
	CloneURL string `json:"clone_url"`
	Level    Level  `json:"level"`
}

// MoveIn moves a repo to another unit or name.
type MoveIn struct {
	Unit string `json:"unit"`
	Name string `json:"name"`
}

// FileOut is a file with its content, or a folder with its entries.
type FileOut struct {
	Entry
	Content []byte  `json:"content,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
	Commit  string  `json:"commit"`
}

// CommitIn makes a commit on Branch: of Files, or a Patch. With
// NewBranch, the commit starts from Branch and goes to NewBranch. Expect,
// if set, is the commit Branch must still be at.
type CommitIn struct {
	Branch     string       `json:"branch"`
	NewBranch  string       `json:"new_branch,omitempty"`
	Message    string       `json:"message"`
	Files      []FileChange `json:"files,omitempty"`
	Patch      string       `json:"patch,omitempty"`
	Expect     string       `json:"expect,omitempty"`
	AllowEmpty bool         `json:"allow_empty,omitempty"`
	// Author, for the platform only, is the account the commit is made
	// for: its author, where the platform writes what a person decided.
	Author string `json:"author,omitempty"`
}

// CommitOut is the commit made.
type CommitOut struct {
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
}

// BranchOut is a branch.
type BranchOut struct {
	Name      string `json:"name"`
	SHA       string `json:"sha"`
	Protected bool   `json:"protected"`
}

// BranchIn makes a branch from a ref.
type BranchIn struct {
	Name string `json:"name"`
	From string `json:"from"`
}

// TagIn makes a tag at a ref.
type TagIn struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
	// Message, if set, makes an annotated tag: a release's notes.
	Message string `json:"message,omitempty"`
}

// CompareOut is what head has that base has not.
type CompareOut struct {
	MergeBase string        `json:"merge_base"`
	Commits   []CommitInfo  `json:"commits"`
	Files     []ChangedFile `json:"files"`
}

// ChangeIn opens a change.
type ChangeIn struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Auto  bool   `json:"auto,omitempty"` // merge it when it is green
}

// ChangeOut is a change, with whether it may be merged.
type ChangeOut struct {
	Change
	Unit   string `json:"unit"`
	Repo   string `json:"repo"`
	URL    string `json:"url"`
	Status Status `json:"status"`
}

// ChangeEdit changes a change's title, text or state (open, closed).
type ChangeEdit struct {
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
	State *string `json:"state,omitempty"`
	// Auto: merge it, for the caller, as soon as it may be; or not any more.
	Auto *bool `json:"auto,omitempty"`
}

// ReviewIn approves (approved), asks for changes (changes) or comments.
type ReviewIn struct {
	State string `json:"state"`
	Body  string `json:"body,omitempty"`
	// Commit, if set, is the head the reviewer saw: refused if it moved.
	Commit string `json:"commit,omitempty"`
}

// CommentIn comments on a change.
type CommentIn struct {
	Body string `json:"body"`
}

// MergeIn merges a change.
type MergeIn struct {
	Message string `json:"message,omitempty"`
	// KeepBranch keeps the change's branch, which a merge deletes unless
	// the repo keeps branches.
	KeepBranch *bool `json:"keep_branch,omitempty"`
	// Head, if set, is the head that was approved: refused if it moved.
	Head string `json:"head,omitempty"`
}

// CheckIn sets a commit's status in a context.
type CheckIn struct {
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

type handler func(w http.ResponseWriter, r *http.Request, c *Caller) error

// api wraps h: the caller must be signed in.
func (s *Server) api(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.caller(r)
		if err != nil || c == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "sign in"})
			return
		}
		if err := s.mayAsk(c, r); err != nil {
			writeErr(w, r, err)
			return
		}
		if err := h(w, r, c); err != nil {
			writeErr(w, r, err)
		}
	}
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/accounts", s.api(s.listAccounts))
	mux.HandleFunc("GET /v1/accounts/{name}", s.api(s.getAccount))
	mux.HandleFunc("PUT /v1/accounts/{name}", s.api(s.putAccount))
	mux.HandleFunc("DELETE /v1/accounts/{name}", s.api(s.deleteAccount))
	mux.HandleFunc("GET /v1/accounts/{name}/tokens", s.api(s.listTokens))
	mux.HandleFunc("POST /v1/accounts/{name}/tokens", s.api(s.makeToken))
	mux.HandleFunc("DELETE /v1/accounts/{name}/tokens/{id}", s.api(s.deleteToken))

	mux.HandleFunc("GET /v1/units", s.api(s.listUnits))
	mux.HandleFunc("GET /v1/units/{unit}", s.api(s.getUnit))
	mux.HandleFunc("PUT /v1/units/{unit}", s.api(s.putUnit))
	mux.HandleFunc("DELETE /v1/units/{unit}", s.api(s.deleteUnit))
	mux.HandleFunc("GET /v1/units/{unit}/repos", s.api(s.listRepos))

	mux.HandleFunc("GET /v1/repos/{unit}/{repo}", s.api(s.getRepo))
	mux.HandleFunc("PUT /v1/repos/{unit}/{repo}", s.api(s.putRepo))
	mux.HandleFunc("DELETE /v1/repos/{unit}/{repo}", s.api(s.deleteRepo))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/move", s.api(s.moveRepo))
	mux.HandleFunc("PUT /v1/repos/{unit}/{repo}/mirrors", s.api(s.putMirrors))

	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/files/{path...}", s.api(s.getFile))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/raw/{path...}", s.api(s.getRaw))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/tree", s.api(s.getTree))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/commits", s.api(s.makeCommit))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/commits", s.api(s.listCommits))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/branches", s.api(s.listBranches))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/branches", s.api(s.makeBranch))
	mux.HandleFunc("DELETE /v1/repos/{unit}/{repo}/branches/{name...}", s.api(s.deleteBranch))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/tags", s.api(s.makeTag))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/tags", s.api(s.listTags))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/compare", s.api(s.compare))

	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/changes", s.api(s.openChange))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/changes", s.api(s.listChanges))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/changes/{n}", s.api(s.getChange))
	mux.HandleFunc("PATCH /v1/repos/{unit}/{repo}/changes/{n}", s.api(s.editChange))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/changes/{n}/diff", s.api(s.changeDiff))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/changes/{n}/files", s.api(s.changeFiles))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/changes/{n}/reviews", s.api(s.review))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/changes/{n}/comments", s.api(s.comment))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/changes/{n}/merge", s.api(s.merge))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/changes/{n}/update", s.api(s.updateChange))
	mux.HandleFunc("GET /v1/changes", s.api(s.openChanges))

	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/checks/{sha}", s.api(s.getChecks))
	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/checks/{sha}", s.api(s.setCheck))

	mux.HandleFunc("POST /v1/repos/{unit}/{repo}/builds", s.api(s.startBuild))
	mux.HandleFunc("GET /v1/repos/{unit}/{repo}/builds", s.api(s.listBuilds))
	mux.HandleFunc("GET /v1/builds/{id}", s.api(s.getBuild))
	mux.HandleFunc("PATCH /v1/builds/{id}", s.api(s.editBuild))
	mux.HandleFunc("GET /v1/builds/{id}/log", s.api(s.getLog))
	mux.HandleFunc("POST /v1/builds/{id}/log", s.api(s.appendLog))
	mux.HandleFunc("GET /v1/builds/{id}/stream", s.api(s.streamBuild))

	mux.HandleFunc("GET /v1/events", s.api(s.streamEvents))
	mux.HandleFunc("GET /registry/token", s.registryToken)
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) { writeErr(w, r, ErrNotFound) })
	mux.HandleFunc("/", s.gitHTTP)
}

// ---- accounts and tokens ----

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request, c *Caller) error {
	var out []Account
	if err := s.Store.View(func(tx *Tx) (err error) { out, err = tx.Accounts(); return }); err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request, c *Caller) error {
	var a *Account
	name := r.PathValue("name")
	err := s.Store.View(func(tx *Tx) (err error) { a, err = tx.Account(name); return })
	if errors.Is(err, ErrNotFound) && strings.EqualFold(name, s.platformAccount().Name) {
		// The platform's own account, a root admin, as whom its admin
		// signs in to the app too.
		a, err = s.platformAccount(), nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, a)
	return nil
}

func (s *Server) putAccount(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	name := r.PathValue("name")
	if err := ValidName(name); err != nil {
		return err
	}
	var in AccountIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	switch in.Kind {
	case KindPerson, KindAgent, KindBuild, KindService:
	default:
		return fmt.Errorf("%w: kind %q (person, agent, build or service)", ErrInvalid, in.Kind)
	}
	var a *Account
	err := s.Store.Update(func(tx *Tx) error {
		old, err := tx.Account(name)
		if err == nil {
			name = old.Name // keeps its case
			a = old
		} else {
			a = &Account{Name: name}
		}
		a.Kind, a.Email, a.FullName, a.Root, a.Reader, a.Locked = in.Kind, in.Email, in.FullName, in.Root, in.Reader, in.Locked
		return tx.PutAccount(a)
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, a)
	return nil
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	if err := s.Store.Update(func(tx *Tx) error { return tx.DeleteAccount(r.PathValue("name")) }); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// self: the platform, or the account itself.
func self(c *Caller, name string) bool {
	return c.Platform || (c.Account != nil && strings.EqualFold(c.Account.Name, name))
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, c *Caller) error {
	name := r.PathValue("name")
	if !self(c, name) {
		return ErrForbidden
	}
	var out []Token
	if err := s.Store.View(func(tx *Tx) (err error) { out, err = tx.Tokens(name); return }); err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

func (s *Server) makeToken(w http.ResponseWriter, r *http.Request, c *Caller) error {
	name := r.PathValue("name")
	if !self(c, name) {
		return ErrForbidden
	}
	var in TokenIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Name == "" || len(in.Name) > 100 {
		return fmt.Errorf("%w: a token needs a name", ErrInvalid)
	}
	secret := NewToken()
	tok := &Token{Name: in.Name, Hash: HashToken(secret), Last4: secret[len(secret)-4:]}
	err := s.Store.Update(func(tx *Tx) error {
		a, err := tx.Account(name)
		if err != nil {
			return err
		}
		tok.Account = a.Name
		if err := tx.limit(tok, a, in); err != nil {
			return err
		}
		return tx.PutToken(tok)
	})
	if err != nil {
		return err
	}
	writeJSON(w, 201, TokenOut{Token: *tok, Secret: secret})
	return nil
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request, c *Caller) error {
	name := r.PathValue("name")
	if !self(c, name) {
		return ErrForbidden
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return ErrNotFound
	}
	if err := s.Store.Update(func(tx *Tx) error { return tx.DeleteToken(name, id) }); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- units ----

func (s *Server) listUnits(w http.ResponseWriter, r *http.Request, c *Caller) error {
	var out []UnitOut
	err := s.Store.View(func(tx *Tx) error {
		units, err := tx.Units()
		for _, u := range units {
			out = append(out, UnitOut{Unit: u, Level: UnitLevel(c.Account, &u)})
		}
		return err
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

func (s *Server) getUnit(w http.ResponseWriter, r *http.Request, c *Caller) error {
	var u *Unit
	if err := s.Store.View(func(tx *Tx) (err error) { u, err = tx.Unit(r.PathValue("unit")); return }); err != nil {
		return err
	}
	writeJSON(w, 200, UnitOut{Unit: *u, Level: UnitLevel(c.Account, u)})
	return nil
}

func (s *Server) putUnit(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	name := r.PathValue("unit")
	if err := ValidName(name); err != nil {
		return err
	}
	var in UnitIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	var u *Unit
	created := false
	err := s.Store.Update(func(tx *Tx) error {
		old, err := tx.Unit(name)
		if err == nil {
			u = old
		} else {
			u, created = &Unit{Name: name}, true
		}
		if in.Description != nil {
			u.Description = *in.Description
		}
		u.Admins, u.Members = in.Admins, in.Members
		if in.Access != nil {
			u.Access = in.Access
		}
		return tx.PutUnit(u)
	})
	if err != nil {
		return err
	}
	if created {
		s.Events.Publish(Event{Kind: EvUnit, Unit: u.Name, State: "created"})
	}
	writeJSON(w, 200, u)
	return nil
}

func (s *Server) deleteUnit(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	if err := s.Store.Update(func(tx *Tx) error { return tx.DeleteUnit(r.PathValue("unit")) }); err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvUnit, Unit: r.PathValue("unit"), State: "deleted"})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- repos ----

// repoFor finds the request's repo and checks the caller may at least do
// need there; a repo the caller may not read is not found.
func (s *Server) repoFor(r *http.Request, c *Caller, need Level) (*Repo, *Unit, Level, error) {
	var repo *Repo
	var u *Unit
	err := s.Store.View(func(tx *Tx) (err error) {
		if repo, err = tx.Repo(r.PathValue("unit"), r.PathValue("repo")); err != nil {
			return err
		}
		u, err = tx.Unit(repo.Unit)
		return err
	})
	if err != nil {
		return nil, nil, None, err
	}
	l := Admin
	if !c.Platform {
		l = LevelOf(c.Account, u, repo)
	}
	if l < Read {
		return nil, nil, None, fmt.Errorf("repo %s/%s: %w", r.PathValue("unit"), r.PathValue("repo"), ErrNotFound)
	}
	if l < need {
		return nil, nil, l, fmt.Errorf("%w: you may %s %s, which needs %s", ErrForbidden, l, repo.Full(), need)
	}
	return repo, u, l, nil
}

func (s *Server) repoOut(ctx context.Context, repo *Repo, l Level) RepoOut {
	branches, _ := s.bare(repo).Branches(ctx)
	return RepoOut{Repo: *repo, Empty: len(branches) == 0, URL: s.URL + "/" + repo.Full(), CloneURL: s.URL + "/" + repo.Full() + ".git", Level: l}
}

func (s *Server) getRepo(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, l, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	out := s.repoOut(r.Context(), repo, l)
	if !c.Platform && l < Admin {
		out.Mirrors = nil
	}
	for i := range out.Mirrors {
		out.Mirrors[i].Password = ""
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request, c *Caller) error {
	var out []RepoOut
	err := s.Store.View(func(tx *Tx) error {
		u, err := tx.Unit(r.PathValue("unit"))
		if err != nil {
			return err
		}
		repos, err := tx.Repos(u.Name)
		for _, repo := range repos {
			l := Admin
			if !c.Platform {
				l = LevelOf(c.Account, u, &repo)
			}
			if l >= Read {
				o := s.repoOut(r.Context(), &repo, l)
				o.Mirrors = nil
				out = append(out, o)
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

// putRepo makes a repo (a unit's admins may) or changes one (its admins;
// its rights and rules only the platform).
func (s *Server) putRepo(w http.ResponseWriter, r *http.Request, c *Caller) error {
	unit, name := r.PathValue("unit"), r.PathValue("repo")
	if err := ValidName(name); err != nil {
		return err
	}
	var in RepoIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if (in.Access != nil || in.Rules != nil) && !c.Platform {
		return fmt.Errorf("%w: a repo's rights and rules are the platform's", ErrForbidden)
	}
	if in.Rules != nil {
		for _, rule := range *in.Rules {
			if err := ValidBranch(rule.Branch); err != nil {
				return err
			}
		}
	}
	var repo *Repo
	created := false
	err := s.Store.Update(func(tx *Tx) error {
		u, err := tx.Unit(unit)
		if err != nil {
			return err
		}
		old, err := tx.Repo(unit, name)
		switch {
		case err == nil:
			repo = old
			if !c.Platform && LevelOf(c.Account, u, repo) < Admin {
				return fmt.Errorf("%w: only the unit's admins change a repo", ErrForbidden)
			}
		case errors.Is(err, ErrNotFound):
			if !c.Platform && UnitLevel(c.Account, u) < Admin {
				return fmt.Errorf("%w: only the unit's admins make its repos", ErrForbidden)
			}
			repo, created = &Repo{Unit: u.Name, Name: name}, true
		default:
			return err
		}
		if in.Description != nil {
			repo.Description = *in.Description
		}
		if in.Private != nil {
			repo.Private = *in.Private
		}
		if in.Archived != nil {
			repo.Archived = *in.Archived
		}
		if in.KeepBranches != nil {
			repo.KeepBranches = *in.KeepBranches
		}
		if in.Access != nil {
			repo.Access = *in.Access
		}
		if in.Rules != nil {
			repo.Rules = *in.Rules
		}
		if err := tx.PutRepo(repo); err != nil {
			return err
		}
		if created {
			return s.bare(repo).Init(r.Context())
		}
		return nil
	})
	if err != nil {
		return err
	}
	status := 200
	if created {
		status = 201
		s.Events.Publish(Event{Kind: EvRepoCreated, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name()})
	}
	writeJSON(w, status, s.repoOut(r.Context(), repo, Admin))
	return nil
}

func (s *Server) deleteRepo(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Admin)
	if err != nil {
		return err
	}
	if err := s.Store.Update(func(tx *Tx) error { return tx.DeleteRepo(repo) }); err != nil {
		return err
	}
	os.RemoveAll(s.bare(repo).Dir)
	s.Events.Publish(Event{Kind: EvRepoDeleted, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name()})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// moveRepo moves a repo to another unit or name: the platform only (a
// transfer is approved in Git first).
func (s *Server) moveRepo(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	repo, _, _, err := s.repoFor(r, c, Admin)
	if err != nil {
		return err
	}
	var in MoveIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Name == "" {
		in.Name = repo.Name
	}
	if err := ValidName(in.Name); err != nil {
		return err
	}
	from := repo.Full()
	err = s.Store.Update(func(tx *Tx) error {
		u, err := tx.Unit(in.Unit)
		if err != nil {
			return err
		}
		return tx.MoveRepo(repo, u.Name, in.Name)
	})
	if err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvRepoMoved, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), From: from})
	writeJSON(w, 200, s.repoOut(r.Context(), repo, Admin))
	return nil
}

func (s *Server) putMirrors(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	repo, _, _, err := s.repoFor(r, c, Admin)
	if err != nil {
		return err
	}
	var in []Mirror
	if err := readJSON(r, &in); err != nil {
		return err
	}
	for _, m := range in {
		if !strings.HasPrefix(m.URL, "https://") {
			return fmt.Errorf("%w: a mirror is at an https:// address", ErrInvalid)
		}
	}
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		cur.Mirrors = in
		*repo = *cur
		return tx.PutRepo(cur)
	})
	if err != nil {
		return err
	}
	s.mirror(context.WithoutCancel(r.Context()), repo)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- files and commits ----

// ref is the request's ?ref=, else main.
func refOf(r *http.Request) string {
	if v := r.URL.Query().Get("ref"); v != "" {
		return v
	}
	return "main"
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	b := s.bare(repo)
	commit, err := b.Resolve(r.Context(), refOf(r))
	if err != nil {
		return err
	}
	p := strings.TrimSuffix(r.PathValue("path"), "/")
	if p != "" {
		if err := validPath(p); err != nil {
			return err
		}
	}
	e, err := b.Stat(r.Context(), commit, p)
	if err != nil {
		return err
	}
	out := FileOut{Entry: *e, Commit: commit}
	if e.Type == "dir" {
		if out.Entries, err = b.List(r.Context(), commit, p); err != nil {
			return err
		}
		out.Entries = nonNil(out.Entries)
	} else if out.Content, err = b.Blob(r.Context(), e.SHA); err != nil {
		return err
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) getRaw(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	b := s.bare(repo)
	commit, err := b.Resolve(r.Context(), refOf(r))
	if err != nil {
		return err
	}
	p := r.PathValue("path")
	if err := validPath(p); err != nil {
		return err
	}
	data, err := b.Read(r.Context(), commit, p)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Garrison-Commit", commit)
	w.Write(data)
	return nil
}

func (s *Server) getTree(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	b := s.bare(repo)
	commit, err := b.Resolve(r.Context(), refOf(r))
	if err != nil {
		return err
	}
	entries, err := b.Tree(r.Context(), commit)
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(entries))
	return nil
}

// author is who a commit by the caller is by.
func (s *Server) author(c *Caller) Ident {
	if c.Account != nil {
		return Ident{Name: c.Account.Name, Email: c.Account.Email}
	}
	return Ident{Name: c.Name()}
}

// mayPushTo says why the caller may not move branch directly, or "".
func mayPushTo(c *Caller, repo *Repo, branch string) string {
	rule := repo.Rule(branch)
	if rule == nil || (c.Account != nil && hasName(rule.Push, c.Account.Name)) {
		return ""
	}
	return branch + " is protected: it changes only by merging a change (commit to a new branch and propose it)"
}

func (s *Server) makeCommit(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	var in CommitIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Branch == "" {
		in.Branch = "main"
	}
	target := in.Branch
	if in.NewBranch != "" {
		target = in.NewBranch
	}
	if err := ValidBranch(target); err != nil {
		return err
	}
	if strings.TrimSpace(in.Message) == "" {
		return fmt.Errorf("%w: a commit needs a message", ErrInvalid)
	}
	defer s.lock(repo.ID)()
	b := s.bare(repo)
	ctx := r.Context()
	before, err := b.Branches(ctx)
	if err != nil {
		return err
	}
	// The first commit of an empty repo has nothing to be a change to: whoever
	// may write the repo makes it, though main is protected already.
	if why := mayPushTo(c, repo, target); why != "" && len(before) > 0 {
		return fmt.Errorf("%w: %s", ErrForbidden, why)
	}
	parent := before[in.Branch]
	if in.NewBranch != "" {
		if _, ok := before[in.NewBranch]; ok {
			return fmt.Errorf("%w: the branch %s exists", ErrExists, in.NewBranch)
		}
		if parent == "" && len(before) > 0 {
			return fmt.Errorf("branch %s: %w", in.Branch, ErrNotFound)
		}
	}
	if in.NewBranch == "" && parent == "" && len(before) > 0 {
		// Only an empty repo starts a branch from nothing.
		return fmt.Errorf("branch %s: %w", in.Branch, ErrNotFound)
	}
	if in.Expect != "" && in.Expect != parent {
		return fmt.Errorf("%w: %s moved: it is at %s now, not %s", ErrConflict, in.Branch, short(parent), short(in.Expect))
	}
	who := s.author(c)
	if in.Author != "" {
		if !c.Platform {
			return fmt.Errorf("%w: only the platform commits for another account", ErrForbidden)
		}
		who = Ident{Name: in.Author}
		s.Store.View(func(tx *Tx) error {
			if a, err := tx.Account(in.Author); err == nil {
				who = Ident{Name: a.Name, Email: a.Email}
			}
			return nil
		})
	}
	sha, err := b.Commit(ctx, parent, in.Files, []byte(in.Patch), in.Message, who, in.AllowEmpty)
	if err != nil {
		return err
	}
	old := before[target]
	if err := b.SetRef(ctx, "refs/heads/"+target, sha, old); err != nil {
		return err
	}
	s.afterPush(context.WithoutCancel(ctx), c, repo, before)
	writeJSON(w, 201, CommitOut{SHA: sha, Branch: target})
	return nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	if sha == "" {
		return "nothing"
	}
	return sha
}

func (s *Server) listCommits(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 500 {
		n = 30
	}
	b := s.bare(repo)
	commit, err := b.Resolve(r.Context(), refOf(r))
	if err != nil {
		return err
	}
	p := r.URL.Query().Get("path")
	if p != "" {
		if err := validPath(p); err != nil {
			return err
		}
	}
	log, err := b.Log(r.Context(), commit, p, n)
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(log))
	return nil
}

func (s *Server) listBranches(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	m, err := s.bare(repo).Branches(r.Context())
	if err != nil {
		return err
	}
	out := []BranchOut{}
	for name, sha := range m {
		out = append(out, BranchOut{Name: name, SHA: sha, Protected: repo.Rule(name) != nil})
	}
	slices.SortFunc(out, func(a, b BranchOut) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) makeBranch(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	var in BranchIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := ValidBranch(in.Name); err != nil {
		return err
	}
	if why := mayPushTo(c, repo, in.Name); why != "" {
		return fmt.Errorf("%w: %s", ErrForbidden, why)
	}
	if in.From == "" {
		in.From = "main"
	}
	defer s.lock(repo.ID)()
	b := s.bare(repo)
	before, _ := b.Branches(r.Context())
	sha, err := b.Resolve(r.Context(), in.From)
	if err != nil {
		return err
	}
	if _, ok := before[in.Name]; ok {
		return fmt.Errorf("%w: the branch %s exists", ErrExists, in.Name)
	}
	if err := b.SetRef(r.Context(), "refs/heads/"+in.Name, sha, ""); err != nil {
		return err
	}
	s.afterPush(context.WithoutCancel(r.Context()), c, repo, before)
	writeJSON(w, 201, BranchOut{Name: in.Name, SHA: sha})
	return nil
}

func (s *Server) deleteBranch(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if repo.Rule(name) != nil {
		return fmt.Errorf("%w: %s is protected and is never deleted", ErrForbidden, name)
	}
	defer s.lock(repo.ID)()
	b := s.bare(repo)
	before, _ := b.Branches(r.Context())
	sha, ok := before[name]
	if !ok {
		return fmt.Errorf("branch %s: %w", name, ErrNotFound)
	}
	if err := b.SetRef(r.Context(), "refs/heads/"+name, "", sha); err != nil {
		return err
	}
	s.afterPush(context.WithoutCancel(r.Context()), c, repo, before)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) makeTag(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	var in TagIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	b := s.bare(repo)
	sha, err := b.Resolve(r.Context(), in.Ref)
	if err != nil {
		return err
	}
	if in.Message != "" {
		err = b.AnnotatedTag(r.Context(), in.Name, sha, in.Message, s.author(c))
	} else {
		err = b.Tag(r.Context(), in.Name, sha)
	}
	if err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"name": in.Name, "sha": sha})
	return nil
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	tags, err := s.bare(repo).Tags(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(tags))
	return nil
}

func (s *Server) compare(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	b := s.bare(repo)
	base, err := b.Resolve(r.Context(), q.Get("base"))
	if err != nil {
		return err
	}
	head, err := b.Resolve(r.Context(), q.Get("head"))
	if err != nil {
		return err
	}
	out := CompareOut{}
	out.MergeBase, _ = b.MergeBase(r.Context(), base, head)
	if out.Files, err = b.Files(r.Context(), base, head); err != nil {
		return err
	}
	out.Files = nonNil(out.Files)
	all, err := b.Log(r.Context(), base+".."+head, "", 250)
	if err != nil {
		return err
	}
	out.Commits = nonNil(all)
	writeJSON(w, 200, out)
	return nil
}

// ---- changes ----

func (s *Server) changeOut(ctx context.Context, repo *Repo, ch *Change) ChangeOut {
	var checks []Check
	if ch.HeadSHA != "" {
		s.Store.View(func(tx *Tx) (err error) { checks, err = tx.Checks(repo.ID, ch.HeadSHA); return })
	}
	return ChangeOut{Change: *ch, Unit: repo.Unit, Repo: repo.Name, URL: fmt.Sprintf("%s/%s/changes/%d", s.URL, repo.Full(), ch.Number), Status: s.status(ctx, repo, ch, checks)}
}

func (s *Server) openChange(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, u, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	var in ChangeIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Auto {
		base := in.Base
		if base == "" {
			base = "main"
		}
		if err := mayAuto(c, u, repo, base); err != nil {
			return err
		}
	}
	ch, err := s.newChange(r.Context(), c, repo, in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, s.changeOut(r.Context(), repo, ch))
	return nil
}

// newChange opens a change of in's branches for c.
func (s *Server) newChange(ctx context.Context, c *Caller, repo *Repo, in ChangeIn) (*Change, error) {
	if in.Base == "" {
		in.Base = "main"
	}
	if strings.TrimSpace(in.Title) == "" {
		return nil, fmt.Errorf("%w: a change needs a title", ErrInvalid)
	}
	if in.Head == in.Base {
		return nil, fmt.Errorf("%w: a change goes from one branch into another", ErrInvalid)
	}
	b := s.bare(repo)
	head, _ := b.Branch(ctx, in.Head)
	base, _ := b.Branch(ctx, in.Base)
	if head == "" || base == "" {
		return nil, fmt.Errorf("%w: both branches must exist (%s, %s)", ErrNotFound, in.Head, in.Base)
	}
	if in, _ := b.IsAncestor(ctx, head, base); in {
		return nil, fmt.Errorf("%w: nothing to propose: the commits are in the base already", ErrInvalid)
	}
	ch := &Change{Title: in.Title, Body: in.Body, Author: c.Name(), Via: c.via(), Head: in.Head, Base: in.Base, HeadSHA: head, BaseSHA: base, State: Open}
	if in.Auto {
		ch.Auto = &Auto{By: c.Name(), At: time.Now().UTC()}
	}
	err := s.Store.Update(func(tx *Tx) error {
		cur, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		changes, err := tx.Changes(repo.ID)
		if err != nil {
			return err
		}
		for _, o := range changes {
			if o.State == Open && o.Head == in.Head && o.Base == in.Base {
				return fmt.Errorf("%w: #%d proposes %s already", ErrExists, o.Number, in.Head)
			}
		}
		*repo = *cur
		ch.Outside = cur.Outside[ch.Head]
		return tx.PutChange(cur, ch)
	})
	if err != nil {
		return nil, err
	}
	s.Events.Publish(Event{Kind: EvChangeOpened, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Body: ch.Body, Head: ch.Head, Base: ch.Base, After: head})
	s.wakeAuto(repo.ID)
	return ch, nil
}

func (s *Server) listChanges(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		state = Open
	}
	var all []Change
	if err := s.Store.View(func(tx *Tx) (err error) { all, err = tx.Changes(repo.ID); return }); err != nil {
		return err
	}
	out := []ChangeOut{}
	for i := range all {
		ch := &all[i]
		if (state != "all" && ch.State != state) || (q.Get("head") != "" && ch.Head != q.Get("head")) || (q.Get("base") != "" && ch.Base != q.Get("base")) {
			continue
		}
		o := ChangeOut{Change: *ch, Unit: repo.Unit, Repo: repo.Name, URL: fmt.Sprintf("%s/%s/changes/%d", s.URL, repo.Full(), ch.Number)}
		if q.Get("status") != "" {
			o = s.changeOut(r.Context(), repo, ch)
		}
		out = append(out, o)
	}
	writeJSON(w, 200, out)
	return nil
}

// openChanges lists the open changes of every repo the caller may read,
// newest first, up to limit (default 100): the inbox's.
func (s *Server) openChanges(w http.ResponseWriter, r *http.Request, c *Caller) error {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := []ChangeOut{}
	err := s.Store.View(func(tx *Tx) error {
		units, err := tx.Units()
		if err != nil {
			return err
		}
		for _, u := range units {
			repos, err := tx.Repos(u.Name)
			if err != nil {
				return err
			}
			for _, repo := range repos {
				if !c.Platform && LevelOf(c.Account, &u, &repo) < Read {
					continue
				}
				all, err := tx.Changes(repo.ID)
				if err != nil {
					return err
				}
				for _, ch := range all {
					if ch.State == Open {
						out = append(out, ChangeOut{Change: ch, Unit: repo.Unit, Repo: repo.Name, URL: fmt.Sprintf("%s/%s/changes/%d", s.URL, repo.Full(), ch.Number)})
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(out, func(a, b ChangeOut) int { return b.Updated.Compare(a.Updated) })
	if len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, 200, out)
	return nil
}

// changeFor finds the request's change.
func (s *Server) changeFor(r *http.Request, c *Caller, need Level) (*Repo, *Unit, *Change, error) {
	repo, u, _, err := s.repoFor(r, c, need)
	if err != nil {
		return nil, nil, nil, err
	}
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 64)
	if err != nil {
		return nil, nil, nil, ErrNotFound
	}
	var ch *Change
	if err := s.Store.View(func(tx *Tx) (err error) { ch, err = tx.Change(repo.ID, n); return }); err != nil {
		return nil, nil, nil, err
	}
	return repo, u, ch, nil
}

func (s *Server) getChange(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	writeJSON(w, 200, s.changeOut(r.Context(), repo, ch))
	return nil
}

func (s *Server) changeDiff(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	base, head := ch.BaseSHA, ch.HeadSHA
	if ch.State == Merged && ch.Merged != nil {
		head = ch.HeadSHA
	}
	diff, err := s.bare(repo).Diff(r.Context(), base, head)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(diff)
	return nil
}

func (s *Server) changeFiles(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	files, err := s.bare(repo).Files(r.Context(), ch.BaseSHA, ch.HeadSHA)
	if err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(files))
	return nil
}

// editChange: its author or the repo's admins edit or close it.
func (s *Server) editChange(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, u, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	var in ChangeEdit
	if err := readJSON(r, &in); err != nil {
		return err
	}
	// Having it merged when green takes the right to merge it, no more.
	onlyAuto := in.Auto != nil && in.Title == nil && in.Body == nil && in.State == nil && mayMerge(c, u, repo, ch.Base)
	if !c.Platform && !onlyAuto && !strings.EqualFold(c.Name(), ch.Author) && LevelOf(c.Account, u, repo) < Admin {
		return fmt.Errorf("%w: only its author or the unit's admins change a change", ErrForbidden)
	}
	if ch.State == Merged {
		return fmt.Errorf("%w: #%d is merged", ErrConflict, ch.Number)
	}
	if in.Auto != nil && *in.Auto {
		if err := mayAuto(c, u, repo, ch.Base); err != nil {
			return err
		}
	}
	found := s.reviewState(repo, ch.HeadSHA) // what its review says, which the caller knows
	// Reopened, it is of its branches as they are now: pushes while it was
	// closed did not move it, and its diff and merge are of what it holds.
	var tips map[string]string
	if in.State != nil && *in.State == Open {
		defer s.lock(repo.ID)()
		if tips, err = s.bare(repo).Branches(r.Context()); err != nil {
			return err
		}
	}
	var events []Event
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.Change(repo.ID, ch.Number)
		if err != nil {
			return err
		}
		edited := false
		if in.Title != nil && *in.Title != cur.Title {
			cur.Title, edited = *in.Title, true
		}
		if in.Body != nil && *in.Body != cur.Body {
			cur.Body, edited = *in.Body, true
		}
		if in.Auto != nil && (*in.Auto || cur.Auto != nil) {
			cur.Auto, edited = nil, true
			if *in.Auto {
				cur.Auto = &Auto{By: c.Name(), At: time.Now().UTC()}
				if found == Failure || found == Errored {
					cur.Auto.Anyway = cur.HeadSHA
				}
			}
		}
		if edited {
			events = append(events, Event{Kind: EvChangeEdited, Change: cur.Number, Title: cur.Title})
		}
		if in.State != nil && *in.State != cur.State {
			switch *in.State {
			case Closed:
				now := time.Now().UTC()
				cur.State, cur.Closed = Closed, &now
				events = append(events, Event{Kind: EvChangeClosed, Change: cur.Number, Title: cur.Title})
			case Open:
				head, base := tips[cur.Head], tips[cur.Base]
				if head == "" || base == "" {
					return fmt.Errorf("%w: #%d cannot be reopened: its branch %s or %s is gone", ErrConflict, cur.Number, cur.Head, cur.Base)
				}
				cur.HeadSHA, cur.BaseSHA = head, base
				cur.State, cur.Closed = Open, nil
				events = append(events, Event{Kind: EvChangeOpened, Change: cur.Number, Title: cur.Title, Body: cur.Body})
			default:
				return fmt.Errorf("%w: state %q (open, closed)", ErrInvalid, *in.State)
			}
		}
		rp, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		*ch = *cur
		return tx.PutChange(rp, cur)
	})
	if err != nil {
		return err
	}
	for _, e := range events {
		e.Unit, e.Repo, e.Actor, e.Head, e.Base = repo.Unit, repo.Name, c.Name(), ch.Head, ch.Base
		s.Events.Publish(e)
	}
	s.wakeAuto(repo.ID)
	writeJSON(w, 200, s.changeOut(r.Context(), repo, ch))
	return nil
}

// review: whoever may write reviews; nobody approves their own change; an
// approval counts if the reviewer may approve for its base then.
func (s *Server) review(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, u, ch, err := s.changeFor(r, c, Write)
	if err != nil {
		return err
	}
	var in ReviewIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	switch in.State {
	case Approved, Rejected, Commented:
	default:
		return fmt.Errorf("%w: state %q (approved, changes, comment)", ErrInvalid, in.State)
	}
	if ch.State != Open {
		return fmt.Errorf("%w: #%d is %s", ErrConflict, ch.Number, ch.State)
	}
	if in.State != Commented && strings.EqualFold(c.Name(), ch.Author) {
		return fmt.Errorf("%w: nobody approves or rejects their own change", ErrForbidden)
	}
	if in.Commit != "" && in.Commit != ch.HeadSHA {
		return fmt.Errorf("%w: #%d moved to %s since", ErrConflict, ch.Number, short(ch.HeadSHA))
	}
	acct := c.Account
	rv := Review{Author: c.Name(), State: in.State, Body: in.Body, Commit: ch.HeadSHA, At: time.Now().UTC(), Counts: acct != nil && mayApprove(acct, u, repo, ch.Base)}
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.Change(repo.ID, ch.Number)
		if err != nil {
			return err
		}
		id, err := tx.next(reviewKind)
		if err != nil {
			return err
		}
		rv.ID = id
		cur.Reviews = append(cur.Reviews, rv)
		rp, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		*ch = *cur
		return tx.PutChange(rp, cur)
	})
	if err != nil {
		return err
	}
	kind := map[string]string{Approved: EvApproved, Rejected: EvRejected, Commented: EvReviewed}[in.State]
	s.Events.Publish(Event{Kind: kind, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Body: in.Body, Head: ch.Head, Base: ch.Base, After: ch.HeadSHA})
	s.wakeAuto(repo.ID)
	writeJSON(w, 201, rv)
	return nil
}

func (s *Server) comment(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	var in CommentIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Body) == "" {
		return fmt.Errorf("%w: an empty comment", ErrInvalid)
	}
	cm := Comment{Author: c.Name(), Body: in.Body, At: time.Now().UTC()}
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.Change(repo.ID, ch.Number)
		if err != nil {
			return err
		}
		id, err := tx.next("comment")
		if err != nil {
			return err
		}
		cm.ID = id
		cur.Comments = append(cur.Comments, cm)
		rp, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		return tx.PutChange(rp, cur)
	})
	if err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvComment, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Body: in.Body})
	writeJSON(w, 201, cm)
	return nil
}

// merge merges a change now, or says why not: nothing is scheduled.
func (s *Server) merge(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, u, ch, err := s.changeFor(r, c, Read)
	if err != nil {
		return err
	}
	var in MergeIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if !mayMerge(c, u, repo, ch.Base) {
		return fmt.Errorf("%w: you may not merge into %s of %s", ErrForbidden, ch.Base, repo.Full())
	}
	defer s.lock(repo.ID)()
	if err := s.mergeNow(r.Context(), c, repo, ch, in); err != nil {
		return err
	}
	writeJSON(w, 200, s.changeOut(r.Context(), repo, ch))
	return nil
}

// mergeNow merges ch as c, who may, if it may be merged now; the caller holds
// the repo's lock. ch is as it is after.
func (s *Server) mergeNow(ctx context.Context, c *Caller, repo *Repo, ch *Change, in MergeIn) error {
	if err := s.Store.View(func(tx *Tx) error {
		cur, err := tx.Change(repo.ID, ch.Number)
		if err == nil {
			*ch = *cur
		}
		return err
	}); err != nil {
		return err
	}
	if in.Head != "" && in.Head != ch.HeadSHA {
		return fmt.Errorf("%w: #%d moved to %s since", ErrConflict, ch.Number, short(ch.HeadSHA))
	}
	// What was reviewed is its commit: a branch that has moved past it (a
	// push not seen yet) is not merged without being seen.
	if tip, err := s.bare(repo).Branch(ctx, ch.Head); err != nil {
		return err
	} else if tip != "" && tip != ch.HeadSHA {
		return fmt.Errorf("%w: #%d: its branch %s is at %s, not the %s it shows", ErrConflict, ch.Number, ch.Head, short(tip), short(ch.HeadSHA))
	}
	var checks []Check
	s.Store.View(func(tx *Tx) (err error) { checks, err = tx.Checks(repo.ID, ch.HeadSHA); return })
	st := s.status(ctx, repo, ch, checks)
	if !st.Mergeable {
		return &apiError{Status: http.StatusConflict, Message: fmt.Sprintf("#%d cannot be merged: %s", ch.Number, strings.Join(st.Why, "; "))}
	}
	b := s.bare(repo)
	before, _ := b.Branches(ctx)
	base := before[ch.Base]
	msg := in.Message
	if msg == "" {
		msg = fmt.Sprintf("Merge #%d: %s\n\n%s", ch.Number, ch.Title, ch.Body)
	}
	sha, err := b.Merge(ctx, base, ch.HeadSHA, strings.TrimSpace(msg)+"\n", s.author(c))
	if err != nil {
		return err
	}
	if err := b.SetRef(ctx, "refs/heads/"+ch.Base, sha, base); err != nil {
		return err
	}
	now := time.Now().UTC()
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.Change(repo.ID, ch.Number)
		if err != nil {
			return err
		}
		cur.State, cur.Merged, cur.Closed, cur.BaseSHA = Merged, &Merge{By: c.Name(), Commit: sha, At: now}, &now, base
		rp, err := tx.RepoByID(repo.ID)
		if err != nil {
			return err
		}
		*ch = *cur
		return tx.PutChange(rp, cur)
	})
	if err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvChangeMerged, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Body: ch.Body, Head: ch.Head, Base: ch.Base, After: sha})
	keep := repo.KeepBranches
	if in.KeepBranch != nil {
		keep = *in.KeepBranch
	}
	if !keep && repo.Rule(ch.Head) == nil {
		if head, ok := before[ch.Head]; ok && head == ch.HeadSHA {
			b.SetRef(ctx, "refs/heads/"+ch.Head, "", head)
		}
	}
	s.afterPush(context.WithoutCancel(ctx), c, repo, before)
	return nil
}

// updateChange brings a change up to date: its base merged into its
// branch, by the caller, who must be allowed to push there. A change up
// to date already answers as it is; one that conflicts, 409 with the
// files.
func (s *Server) updateChange(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, ch, err := s.changeFor(r, c, Write)
	if err != nil {
		return err
	}
	if ch.State != Open {
		return fmt.Errorf("%w: #%d is %s", ErrConflict, ch.Number, ch.State)
	}
	if why := mayPushTo(c, repo, ch.Head); why != "" {
		return fmt.Errorf("%w: %s", ErrForbidden, why)
	}
	defer s.lock(repo.ID)()
	ctx := r.Context()
	b := s.bare(repo)
	before, _ := b.Branches(ctx)
	head, base := before[ch.Head], before[ch.Base]
	if head == "" || base == "" {
		return fmt.Errorf("%w: #%d's branches are gone", ErrConflict, ch.Number)
	}
	sha, err := b.Merge(ctx, head, base, fmt.Sprintf("Merge %s into %s\n", ch.Base, ch.Head), s.author(c))
	if err != nil {
		return err
	}
	if sha != "" {
		if err := b.SetRef(ctx, "refs/heads/"+ch.Head, sha, head); err != nil {
			return err
		}
		s.afterPush(context.WithoutCancel(ctx), c, repo, before)
		s.Store.View(func(tx *Tx) (err error) { ch, err = tx.Change(repo.ID, ch.Number); return })
	}
	writeJSON(w, 200, s.changeOut(ctx, repo, ch))
	return nil
}

// ---- checks ----

func (s *Server) getChecks(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	var out []Check
	if err := s.Store.View(func(tx *Tx) (err error) { out, err = tx.Checks(repo.ID, r.PathValue("sha")); return }); err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

func (s *Server) setCheck(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Write)
	if err != nil {
		return err
	}
	sha := r.PathValue("sha")
	if !IsSHA(sha) {
		return fmt.Errorf("%w: a check is set on a full commit name", ErrInvalid)
	}
	var in CheckIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	switch in.State {
	case Pending, Success, Failure, Errored:
	default:
		return fmt.Errorf("%w: state %q", ErrInvalid, in.State)
	}
	if in.Context == "" || len(in.Context) > 200 {
		return fmt.Errorf("%w: a check needs a context", ErrInvalid)
	}
	// A check is what a merge relies on: nobody says themselves that theirs
	// passed.
	if !c.Platform {
		return fmt.Errorf("%w: only Garrison sets checks", ErrForbidden)
	}
	if in.Context == FilesContext {
		return fmt.Errorf("%w: %s is the Git server's own check, set on every push", ErrForbidden, FilesContext)
	}
	ck := &Check{Context: in.Context, State: in.State, Description: in.Description, URL: in.URL, By: c.Name()}
	if err := s.Store.Update(func(tx *Tx) error { return tx.PutCheck(repo.ID, sha, ck) }); err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvCheck, Unit: repo.Unit, Repo: repo.Name, Actor: c.Name(), After: sha, Context: in.Context, State: in.State, Body: in.Description, URL: in.URL})
	s.wakeAuto(repo.ID)
	writeJSON(w, 201, ck)
	return nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
