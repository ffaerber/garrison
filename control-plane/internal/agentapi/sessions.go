package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/sandbox"
)

// The sandboxes' sessions, kept in the database (events.Sessions): a sandbox
// sends what is new of its own as it works, and reads it back when its
// volume is new (sandbox/session.mjs). A session is private like its chat:
// a sandbox names itself with its token and reaches only its own.

const (
	// WorkspaceDays is how long a workspace is kept without a message: the
	// volume then goes, and the chat's next message makes a new one.
	WorkspaceDays = 7
	// SessionDays is how long a session is. After it the agent has only
	// the chat's messages (promptFrom).
	SessionDays = 90
	// maxSession is the largest session file kept.
	maxSession = 256 << 20
)

var sessionFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}\.jsonl$`)

// sessionOf is the name of the asking sandbox's session. Unlike its other
// requests, these also count between turns: the last entries of a turn are
// written as it ends.
func (s *Server) sessionOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	name, keep, ok := s.Sandboxes.Known(raw)
	if !ok {
		apiError(w, http.StatusUnauthorized, "not a sandbox")
		return "", false
	}
	if s.Sessions == nil || !keep {
		// Nothing is kept: an eval, or a service without a database.
		if r.Method == http.MethodGet {
			writeJSON(w, []int{})
		} else {
			io.Copy(io.Discard, io.LimitReader(r.Body, 16<<20))
			w.WriteHeader(http.StatusNoContent)
		}
		return "", false
	}
	return name, true
}

func (s *Server) sessionGet(w http.ResponseWriter, r *http.Request) {
	name, ok := s.sessionOf(w, r)
	if !ok {
		return
	}
	if file := r.URL.Query().Get("file"); file != "" {
		data, err := s.Sessions.SessionData(r.Context(), name, file)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Write(data)
		return
	}
	files, err := s.Sessions.SessionFiles(r.Context(), name)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if files == nil {
		files = []events.SessionFile{}
	}
	writeJSON(w, files)
}

func (s *Server) sessionAdd(w http.ResponseWriter, r *http.Request) {
	name, ok := s.sessionOf(w, r)
	if !ok {
		return
	}
	file := r.URL.Query().Get("file")
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if !sessionFile.MatchString(file) || err != nil || offset < 0 {
		apiError(w, http.StatusBadRequest, "file and offset say where the piece goes")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil || offset+int64(len(data)) > maxSession {
		apiError(w, http.StatusRequestEntityTooLarge, "too much of a session")
		return
	}
	switch err := s.Sessions.AddSession(r.Context(), name, file, offset, data); {
	case errors.Is(err, events.ErrSessionOffset):
		apiError(w, http.StatusConflict, err.Error())
	case err != nil:
		apiError(w, http.StatusInternalServerError, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) sessionPatches(w http.ResponseWriter, r *http.Request) {
	name, ok := s.sessionOf(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		patches, err := s.Sessions.SessionPatches(r.Context(), name)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if patches == nil {
			patches = []events.SessionPatch{}
		}
		writeJSON(w, patches)
		return
	}
	var patches []events.SessionPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&patches); err != nil || len(patches) > 20 {
		apiError(w, http.StatusBadRequest, "not a list of patches")
		return
	}
	if err := s.Sessions.SetSessionPatches(r.Context(), name, patches); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TidySessions removes the workspaces without a message for WorkspaceDays,
// and the sessions without one for SessionDays, once a day until ctx ends.
func (s *Server) TidySessions(ctx context.Context) {
	tick := time.NewTicker(24 * time.Hour)
	defer tick.Stop()
	for {
		if err := s.tidySessions(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("agents: tidying the workspaces: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) tidySessions(ctx context.Context, now time.Time) error {
	idle, err := s.Sessions.IdleSessions(ctx, now.AddDate(0, 0, -WorkspaceDays))
	if err != nil {
		return err
	}
	old := map[string]bool{}
	for _, name := range idle {
		old[name] = true
	}
	// Only volumes whose session is kept here: one from before sessions
	// were is all there is of its chat.
	n, err := s.Sandboxes.Tidy(ctx, func(name string) bool { return old[name] })
	if n > 0 {
		log.Printf("agents: removed %d workspaces without a message for %d days; their sessions are kept", n, WorkspaceDays)
	}
	if err != nil {
		return err
	}
	gone, err := s.Sessions.IdleSessions(ctx, now.AddDate(0, 0, -SessionDays))
	if err != nil {
		return err
	}
	for _, name := range gone {
		if err := s.Sessions.DeleteSession(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

var _ events.Sessions = (*events.Postgres)(nil)
var _ sandbox.Engine = (*sandbox.Kubernetes)(nil)
