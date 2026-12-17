package home

import (
	"context"
	"errors"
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
	out := buildJSON{Build: *b, Log: text}
	if len(text) > maxLog {
		out.Log, out.Cut = text[len(text)-maxLog:], true
	}
	writeJSON(w, out)
}
