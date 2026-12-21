package gitserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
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

// BuildIn starts a build. Once: only if the commit on that branch has no
// build yet, or only one that has not ended within Lease (seconds), whose
// runner is gone: it ends as errored and this one takes its place. A build
// there is answered instead, as Existing.
type BuildIn struct {
	SHA    string `json:"sha"`
	Branch string `json:"branch"`
	Once   bool   `json:"once,omitempty"`
	Lease  int64  `json:"lease,omitempty"`
}

// BuildOut is a build, and for its runner the token of the unit's build
// account, valid until the build ends.
type BuildOut struct {
	Build
	Account string `json:"account,omitempty"`
	Token   string `json:"token,omitempty"`
	URL     string `json:"url"`
	// Existing: asked with Once, the build there already; none started.
	Existing bool `json:"existing,omitempty"`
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

// BuildOf is the newest build of a repo's commit on branch, nil if none:
// all of them are looked at, not only the newest.
func (t *Tx) BuildOf(repo int64, sha, branch string) (*Build, error) {
	c := t.tx.Bucket(bBuilds).Cursor()
	for k, data := c.Last(); k != nil; k, data = c.Prev() {
		var b Build
		if err := jsonUnmarshal(data, &b); err != nil {
			return nil, err
		}
		if b.Repo == repo && b.SHA == sha && b.Branch == branch {
			return &b, nil
		}
	}
	return nil, nil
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
	var existing, gone *Build
	err = s.Store.Update(func(tx *Tx) error {
		if in.Once {
			old, err := tx.BuildOf(repo.ID, in.SHA, in.Branch)
			if err != nil {
				return err
			}
			if old != nil && (old.Finished != nil || in.Lease <= 0 || time.Since(old.Created) < time.Duration(in.Lease)*time.Second) {
				existing = old
				return nil
			}
			if old != nil {
				// Its runner stopped before it ended: it never will.
				now := time.Now().UTC()
				old.State, old.Finished = Errored, &now
				tx.DeleteToken(builder, old.TokenID)
				if err := tx.PutBuild(old); err != nil {
					return err
				}
				gone = old
			}
		}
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
	if existing != nil {
		existing.Unit, existing.Name = repo.Unit, repo.Name
		writeJSON(w, 200, BuildOut{Build: *existing, URL: s.buildURL(existing), Existing: true})
		return nil
	}
	if gone != nil {
		gone.Unit, gone.Name = repo.Unit, repo.Name
		s.builds.poke(gone.ID)
		s.Events.Publish(Event{Kind: EvBuild, Unit: repo.Unit, Repo: repo.Name, Branch: gone.Branch, After: gone.SHA, State: Errored, Build: gone.ID, URL: s.buildURL(gone)})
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
	s.builds.poke(b.ID)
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
		s.builds.poke(b.ID)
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

// buildWake tells the streams of a build that its log or its state
// changed: each waits on a channel that the next change closes.
type buildWake struct {
	mu sync.Mutex
	ch map[int64]chan struct{}
}

// wait is a channel closed at the build's next change.
func (b *buildWake) wait(id int64) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = map[int64]chan struct{}{}
	}
	c, ok := b.ch[id]
	if !ok {
		c = make(chan struct{})
		b.ch[id] = c
	}
	return c
}

// poke wakes everyone waiting on the build.
func (b *buildWake) poke(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c, ok := b.ch[id]; ok {
		close(c)
		delete(b.ch, id)
	}
}

// logChunk is the most of a log one event holds.
const logChunk = 64 << 10

// streamBuild is GET /v1/builds/{id}/stream: a build as it runs, as
// Server-Sent Events. "log": more of its output (data: a JSON string; id:
// the log's length up to here, so a client connecting again with it as
// Last-Event-ID, or ?from=, gets only what is new); "build": the build
// whenever its state or steps change (data: as GET /v1/builds/{id});
// "end": it is over and all its output was sent. A comment every 15
// seconds keeps the connection open.
func (s *Server) streamBuild(w http.ResponseWriter, r *http.Request, c *Caller) error {
	b, err := s.buildFor(r, c)
	if err != nil {
		return err
	}
	var off int64
	if v := r.URL.Query().Get("from"); v != "" {
		off, _ = strconv.ParseInt(v, 10, 64)
	}
	if v, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && v > 0 {
		off = v
	}
	off = max(off, 0)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	if _, err := io.WriteString(w, "retry: 2000\n\n"); err != nil {
		return nil
	}
	var sent []byte
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		// Waited on before reading, so a change while reading wakes the
		// next wait.
		wake := s.builds.wait(b.ID)
		cur, err := s.buildFor(r, c)
		if err != nil {
			return nil
		}
		ended := cur.Finished != nil
		if off, err = s.sendLog(w, cur.ID, off, ended); err != nil {
			return nil
		}
		if j, _ := json.Marshal(BuildOut{Build: *cur, URL: s.buildURL(cur)}); !bytes.Equal(j, sent) {
			sent = j
			if _, err := fmt.Fprintf(w, "event: build\ndata: %s\n\n", j); err != nil {
				return nil
			}
		}
		if ended {
			io.WriteString(w, "event: end\ndata: {}\n\n")
			if fl != nil {
				fl.Flush()
			}
			return nil
		}
		if fl != nil {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-wake:
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return nil
			}
		}
	}
}

// sendLog sends the build's log from off as "log" events and returns
// where it got to. Until the build has ended, output is sent up to its
// last full line, so a line, or a character, is not cut in two.
func (s *Server) sendLog(w io.Writer, id, off int64, ended bool) (int64, error) {
	f, err := os.Open(s.logPath(id))
	if os.IsNotExist(err) {
		return off, nil
	}
	if err != nil {
		return off, err
	}
	defer f.Close()
	buf := make([]byte, logChunk)
	for {
		n, err := f.ReadAt(buf, off)
		if n == 0 {
			if err == io.EOF || err == nil {
				return off, nil
			}
			return off, err
		}
		part := buf[:n]
		if !ended || n == logChunk {
			if i := bytes.LastIndexByte(part, '\n'); i >= 0 {
				part = part[:i+1]
			} else if n < logChunk {
				return off, nil // a line still being written
			}
		}
		j, _ := json.Marshal(string(part))
		off += int64(len(part))
		if _, err := fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", off, j); err != nil {
			return off, err
		}
	}
}
