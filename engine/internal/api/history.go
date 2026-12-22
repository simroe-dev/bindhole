package api

import (
	"context"
	"net/http"
)

// listDeletedZones names the zones that are gone, but can be restored.
func (s *server) listDeletedZones(w http.ResponseWriter, r *http.Request) {
	names, err := s.zones.Deleted()
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"zones": names})
}

func (s *server) listVersions(w http.ResponseWriter, r *http.Request) {
	history, err := s.zones.History(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func (s *server) restoreVersion(w http.ResponseWriter, r *http.Request) {
	ctx, version := context.WithoutCancel(r.Context()), r.PathValue("version")
	z, err := s.zones.Restore(ctx, r.PathValue("zone"), version)
	if err != nil {
		bindError(w, r, err)
		return
	}
	logChange(r, "zone restored", z, "version", version)
	s.writeZone(w, r, http.StatusOK, z)
}
