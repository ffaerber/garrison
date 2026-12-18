package home

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
)

// Builds are the builds of the repos (.garrison/build.yaml, docs/git.md),
// read in the Git server as the person (gateway.Git).
type Builds interface {
	ChangeBuilds(ctx context.Context, person, ns, repo string, n int) ([]gitserver.Build, error)
	BuildWithLog(ctx context.Context, person, ns, repo string, id int64) (*gitserver.Build, string, error)
	BuildStream(ctx context.Context, person, ns, repo string, id, from int64) (io.ReadCloser, error)
}

// maxLog is how much of a build's log the page shows: its end, where it
// failed.
const maxLog = 256 << 10

// buildJSON is a build with its steps, and on its own page its log.
type buildJSON struct {
	gitserver.Build
	Log string `json:"log,omitempty"`
	// Cut: the log is longer; Log is its end.
	Cut bool `json:"cut,omitempty"`
	// Size is the whole log's length in bytes: its stream goes on from
	// there.
	Size int `json:"log_size"`
}

func buildRefused(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, gitserver.ErrNotFound), errors.Is(err, gitserver.ErrForbidden):
		apiError(w, http.StatusNotFound, "There is no such build, or it is not yours to see.")
	default:
		log.Printf("home: api: %s: %v", what, err)
		apiError(w, http.StatusServiceUnavailable, "The Git server cannot be reached right now; try again.")
	}
}

func (s *Server) apiChangeBuilds(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	ns, repo, n, ok := cardArgs(r)
	if !ok {
		apiError(w, http.StatusNotFound, "There is no such change.")
		return
	}
	list, err := s.Builds.ChangeBuilds(r.Context(), v.Person, ns, repo, n)
	if err != nil {
		buildRefused(w, "builds of "+ns+"/"+repo, err)
		return
	}
	out := []buildJSON{}
	for _, b := range list {
		out = append(out, buildJSON{Build: b})
	}
	writeJSON(w, out)
}

func (s *Server) apiBuild(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	ns, repo := r.PathValue("ns"), r.PathValue("repo")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusNotFound, "There is no such build.")
		return
	}
	b, text, err := s.Builds.BuildWithLog(r.Context(), v.Person, ns, repo, id)
	if err != nil {
		buildRefused(w, "build "+r.PathValue("id"), err)
		return
	}
	out := buildJSON{Build: *b, Log: text, Size: len(text)}
	if len(text) > maxLog {
		out.Log, out.Cut = text[len(text)-maxLog:], true
	}
	writeJSON(w, out)
}

// apiBuildStream is a build as it runs, as the Git server streams it to
// the person: Server-Sent Events of its log from ?from= (or Last-Event-ID),
// its state, and its end.
func (s *Server) apiBuildStream(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusNotFound, "There is no such build.")
		return
	}
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	if n, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && n > 0 {
		from = n
	}
	body, err := s.Builds.BuildStream(r.Context(), v.Person, r.PathValue("ns"), r.PathValue("repo"), id, from)
	if err != nil {
		buildRefused(w, "build "+r.PathValue("id"), err)
		return
	}
	defer body.Close()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
