package home

import (
	"log"
	"net/http"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/storage"
)

// apiStorage answers where data is (internal/storage): every machine's
// pools with their drives, and the volumes and shares of the person's
// units, every unit's for a root admin.
func (s *Server) apiStorage(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	rep, err := s.Storage(r.Context())
	if err != nil {
		log.Printf("home: api storage: %v", err)
		http.Error(w, "where data is cannot be read right now", http.StatusServiceUnavailable)
		return
	}
	if !v.All {
		rep = rep.ForUnits(v.Members)
	}
	writeJSON(w, map[string]any{"pools": rep.Pools, "volumes": rep.Volumes, "spares": rep.Spares, "all": v.All})
}

// apiNewPool proposes a pool on disks nothing uses, for root admins.
func (s *Server) apiNewPool(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var ask storage.PoolAsk
	if !readJSON(w, r, 16<<10, &ask) {
		return
	}
	if !v.All {
		apiFailed(w, refusal{http.StatusForbidden, "only root admins make pools"})
		return
	}
	rep, err := s.Storage(r.Context())
	if err != nil {
		log.Printf("home: api storage: %v", err)
		apiError(w, http.StatusServiceUnavailable, "the machines' disks cannot be read right now")
		return
	}
	n, err := s.NewPool(r.Context(), v.Person, rep, ask)
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]int{"change": n})
}
