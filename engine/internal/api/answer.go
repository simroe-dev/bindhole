package api

import (
	"net/http"

	"bindhole/engine/internal/bind"
)

// testRecord answers with what named serves for a name right now, so that it
// shows whether a change is live.
func (s *handlers) testRecord(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Summary(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	query := r.URL.Query()
	name, rrtype, err := bind.Question(z.Name, query.Get("name"), query.Get("type"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	answer, err := s.dig.Ask(r.Context(), s.conf.LocalAddress(), name, rrtype)
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}
