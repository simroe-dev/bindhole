package api

import "net/http"

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Version string      `json:"version"`
		Named   namedStatus `json:"named"`
	}{s.version, s.namedStatus(r.Context())})
}
