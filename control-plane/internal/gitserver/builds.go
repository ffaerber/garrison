package gitserver

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Build is one run of a repo's .garrison/build.yaml on a commit.
type Build struct {
	ID       int64       `json:"id"`
	Repo     int64       `json:"repo_id"`
	Unit     string      `json:"unit"`
	Name     string      `json:"repo"`
	SHA      string      `json:"sha"`
	Branch   string      `json:"branch"`
	State    string      `json:"state"` // pending, running, success, failure, error
	Steps    []BuildStep `json:"steps,omitempty"`
	Created  time.Time   `json:"created"`
	Finished *time.Time  `json:"finished,omitempty"`
	TokenID  int64       `json:"token_id,omitempty"`
}

// BuildStep is how one step went.
type BuildStep struct {
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Started  *time.Time `json:"started,omitempty"`
	Finished *time.Time `json:"finished,omitempty"`
}

// Build states, besides the checks' pending, success, failure and error.
const Running = "running"

// BuildContext is the check a build sets on its commit.
const BuildContext = "build"

// BuildIn starts a build.
type BuildIn struct {
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
}

// BuildOut is a build, and for its runner the token of the unit's build
// account, valid until the build ends.
type BuildOut struct {
	Build
	Account string `json:"account,omitempty"`
	Token   string `json:"token,omitempty"`
	URL     string `json:"url"`
}

// BuildEdit reports a build's progress: its state and its steps'.
type BuildEdit struct {
	State string      `json:"state"`
	Steps []BuildStep `json:"steps,omitempty"`
}

func (t *Tx) Build(id int64) (*Build, error) {
	var b Build
	if err := t.get(bBuilds, idKey(id), &b); err != nil {
		return nil, fmt.Errorf("build %d: %w", id, err)
	}
	return &b, nil
}

func (t *Tx) PutBuild(b *Build) error {
	if b.ID == 0 {
		id, err := t.next("build")
		if err != nil {
			return err
		}
		b.ID, b.Created = id, time.Now().UTC()
	}
	return t.put(bBuilds, idKey(b.ID), b)
}

// Builds lists a repo's builds, newest first, up to n.
func (t *Tx) Builds(repo int64, n int) ([]Build, error) {
	var out []Build
	c := t.tx.Bucket(bBuilds).Cursor()
	for k, data := c.Last(); k != nil && len(out) < n; k, data = c.Prev() {
		var b Build
		if err := jsonUnmarshal(data, &b); err != nil {
			return nil, err
		}
		if b.Repo == repo {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Server) logPath(id int64) string {
	return filepath.Join(filepath.Dir(s.Root), "builds", fmt.Sprintf("%d.log", id))
}

func (s *Server) buildURL(b *Build) string {
	return fmt.Sprintf("%s/%s/%s/builds/%d", s.URL, b.Unit, b.Name, b.ID)
}

// startBuild is POST /v1/repos/{unit}/{repo}/builds, for the runners: the
// build's record, its commit's check pending, and a token of the unit's
// build account (made if missing).
func (s *Server) startBuild(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	var in BuildIn
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if !IsSHA(in.SHA) {
		return fmt.Errorf("%w: a build is of a full commit name", ErrInvalid)
	}
	secret := NewToken()
	b := &Build{Repo: repo.ID, Unit: repo.Unit, Name: repo.Name, SHA: in.SHA, Branch: in.Branch, State: Pending}
	builder := BuilderName(repo.Unit)
	err = s.Store.Update(func(tx *Tx) error {
		if _, err := tx.Account(builder); err != nil {
			if err := tx.PutAccount(&Account{Name: builder, Kind: KindBuild}); err != nil {
				return err
			}
		}
		tok := &Token{Account: builder, Name: "build", Hash: HashToken(secret), Last4: secret[len(secret)-4:]}
		if err := tx.PutToken(tok); err != nil {
			return err
		}
		b.TokenID = tok.ID
		if err := tx.PutBuild(b); err != nil {
			return err
		}
		return tx.PutCheck(repo.ID, in.SHA, &Check{Context: BuildContext, State: Pending, Description: "waiting", URL: s.buildURL(b), By: c.Name()})
	})
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(s.logPath(b.ID)), 0o755)
	s.Events.Publish(Event{Kind: EvBuild, Unit: repo.Unit, Repo: repo.Name, Branch: in.Branch, After: in.SHA, State: Pending, Build: b.ID, URL: s.buildURL(b)})
	writeJSON(w, 201, BuildOut{Build: *b, Account: builder, Token: secret, URL: s.buildURL(b)})
	return nil
}

func (s *Server) buildFor(r *http.Request, c *Caller) (*Build, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, ErrNotFound
	}
	var b *Build
	var repo *Repo
	var u *Unit
	err = s.Store.View(func(tx *Tx) (err error) {
		if b, err = tx.Build(id); err != nil {
			return err
		}
		if repo, err = tx.RepoByID(b.Repo); err != nil {
			return err
		}
		u, err = tx.Unit(repo.Unit)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !c.Platform && LevelOf(c.Account, u, repo) < Read {
		return nil, fmt.Errorf("build %d: %w", id, ErrNotFound)
	}
	b.Unit, b.Name = repo.Unit, repo.Name
	return b, nil
}

func (s *Server) getBuild(w http.ResponseWriter, r *http.Request, c *Caller) error {
	b, err := s.buildFor(r, c)
	if err != nil {
		return err
	}
	writeJSON(w, 200, BuildOut{Build: *b, URL: s.buildURL(b)})
	return nil
}

func (s *Server) listBuilds(w http.ResponseWriter, r *http.Request, c *Caller) error {
	repo, _, _, err := s.repoFor(r, c, Read)
	if err != nil {
		return err
	}
	var out []Build
	if err := s.Store.View(func(tx *Tx) (err error) { out, err = tx.Builds(repo.ID, 50); return }); err != nil {
		return err
	}
	writeJSON(w, 200, nonNil(out))
	return nil
}

// editBuild is PATCH /v1/builds/{id}, for the runners. A build that ends
// sets its commit's check and its token goes.
func (s *Server) editBuild(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	b, err := s.buildFor(r, c)
	if err != nil {
		return err
	}
	var in BuildEdit
	if err := readJSON(r, &in); err != nil {
		return err
	}
	switch in.State {
	case Pending, Running, Success, Failure, Errored:
	default:
		return fmt.Errorf("%w: state %q", ErrInvalid, in.State)
	}
	if b.Finished != nil {
		return fmt.Errorf("%w: build %d has ended", ErrConflict, b.ID)
	}
	end := in.State == Success || in.State == Failure || in.State == Errored
	err = s.Store.Update(func(tx *Tx) error {
		cur, err := tx.Build(b.ID)
		if err != nil {
			return err
		}
		cur.State = in.State
		if in.Steps != nil {
			cur.Steps = in.Steps
		}
		desc := map[string]string{Running: "running", Success: "built", Failure: "failed", Errored: "could not run", Pending: "waiting"}[in.State]
		check := in.State
		if check == Running {
			check = Pending
		}
		if end {
			now := time.Now().UTC()
			cur.Finished = &now
			tx.DeleteToken(BuilderName(cur.Unit), cur.TokenID)
		}
		if err := tx.PutBuild(cur); err != nil {
			return err
		}
		*b = *cur
		return tx.PutCheck(cur.Repo, cur.SHA, &Check{Context: BuildContext, State: check, Description: desc, URL: s.buildURL(cur), By: c.Name()})
	})
	if err != nil {
		return err
	}
	s.Events.Publish(Event{Kind: EvBuild, Unit: b.Unit, Repo: b.Name, Branch: b.Branch, After: b.SHA, State: b.State, Build: b.ID, URL: s.buildURL(b)})
	writeJSON(w, 200, BuildOut{Build: *b, URL: s.buildURL(b)})
	return nil
}

// maxLog is how much of a build's output is kept.
const maxLog = 16 << 20

// appendLog is POST /v1/builds/{id}/log, for the runners: more output.
func (s *Server) appendLog(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	b, err := s.buildFor(r, c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.logPath(b.ID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	st, _ := f.Stat()
	room := int64(maxLog) - st.Size()
	if room <= 0 {
		io.Copy(io.Discard, r.Body)
	} else {
		io.Copy(f, io.LimitReader(r.Body, room))
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getLog(w http.ResponseWriter, r *http.Request, c *Caller) error {
	b, err := s.buildFor(r, c)
	if err != nil {
		return err
	}
	f, err := os.Open(s.logPath(b.ID))
	if os.IsNotExist(err) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.Copy(w, f)
	return nil
}
