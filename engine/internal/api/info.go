package api

import "net/http"

// info returns the version of bindhole and the status of named.
func (s *server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Version string      `json:"version"`
		Named   namedStatus `json:"named"`
	}{s.version, s.namedStatus(r.Context())})
}
