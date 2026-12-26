package home

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitops"
)

// Machine is the main machine's system: what it runs, the versions it may
// go to, and a change that asks for one (docs/talos.md, "Updating Talos").
type Machine interface {
	Report(ctx context.Context) (gitops.MachineReport, error)
	// Propose proposes the version, from at on, as person; it answers the
	// change's number in garrison/config.
	Propose(ctx context.Context, person, version string, at time.Time) (int, error)
}

// RemoteMachine reads the report from the deployer.
func RemoteMachine(ctx context.Context, deployer string) (rep gitops.MachineReport, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(deployer, "/")+"/machine", nil)
	if err != nil {
		return rep, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return rep, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return rep, fmt.Errorf("the deployer answered %s", resp.Status)
	}
	return rep, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rep)
}

var errRootMachine = refusal{http.StatusForbidden, "only root admins see and update the machine's system"}

func (s *Server) apiMachine(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !v.All {
		apiFailed(w, errRootMachine)
		return
	}
	rep, err := s.Machine.Report(r.Context())
	if err != nil {
		log.Printf("home: api machine: %v", err)
		apiError(w, http.StatusServiceUnavailable, "the machine's system cannot be read right now")
		return
	}
	writeJSON(w, rep)
}

// apiUpdateMachine proposes an update to a version that is offered.
func (s *Server) apiUpdateMachine(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Version string    `json:"version"`
		At      time.Time `json:"at"`
	}
	if !readJSON(w, r, 4<<10, &in) {
		return
	}
	n, err := s.updateMachine(r.Context(), v, in.Version, in.At)
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]int{"change": n})
}

func (s *Server) updateMachine(ctx context.Context, v events.Visibility, version string, at time.Time) (int, error) {
	if !v.All {
		return 0, errRootMachine
	}
	rep, err := s.Machine.Report(ctx)
	if err != nil {
		return 0, err
	}
	if rep.Update != nil && !rep.Update.Over() {
		return 0, refusal{http.StatusConflict, "an update is going on: wait until it is over"}
	}
	offered := false
	for _, o := range rep.Offers {
		offered = offered || o.Version == version
	}
	if !offered {
		return 0, refusal{http.StatusBadRequest, "this version is not among those the machine may go to now"}
	}
	// A time is always written: asked for again after a failure, the file
	// must differ, or there is nothing to merge.
	if now := time.Now(); at.Before(now) {
		at = now
	}
	n, err := s.Machine.Propose(ctx, v.Person, version, at)
	if err != nil && !errors.As(err, new(refusal)) {
		log.Printf("home: %s: machine to %s: %v", v.Person, version, err)
	}
	return n, err
}
