package home

import (
	"log"
	"net/http"

	"garrison/control-plane/internal/events"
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
	writeJSON(w, map[string]any{"pools": rep.Pools, "volumes": rep.Volumes, "all": v.All})
}
