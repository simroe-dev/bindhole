package api

import (
	"context"
	"net/http"

	"bindhole/engine/internal/statedir"
)

func (s *handlers) listDeletedZones(w http.ResponseWriter, r *http.Request) {
	names, err := s.zones.Deleted()
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"zones": names})
}

func (s *handlers) listVersions(w http.ResponseWriter, r *http.Request) {
	history, err := s.zones.History(r.PathValue("zone"), r.URL.Query().Get("before"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func (s *handlers) restoreVersion(w http.ResponseWriter, r *http.Request) {
	ctx, version := context.WithoutCancel(r.Context()), r.PathValue("version")
	z, err := s.zonesFor(r).Restore(ctx, r.PathValue("zone"), version)
	if err != nil {
		bindError(w, r, err)
		return
	}
	if !z.Unchanged() {
		s.changed(statedir.NeedsReload) // also for a deleted zone, as named reads named.conf again
	}
	logChange(r, "zone restored", z, "version", version)
	s.writeZone(w, r, http.StatusOK, z.Summary())
}
