package api

import "net/http"

// testRecord answers with what named serves for a name right now, so that it
// shows whether a change is live.
func (s *handlers) testRecord(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Get(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	query := r.URL.Query()
	answer, err := s.dig.Ask(r.Context(), s.conf.LocalAddress(), z.Name(),
		query.Get("name"), query.Get("type"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}
