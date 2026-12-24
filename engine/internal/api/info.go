package api

import (
	"net/http"
	"time"

	"bindhole/engine/internal/bind"
)

func (s *handlers) info(w http.ResponseWriter, r *http.Request) {
	st := s.namedStatus(r.Context())
	var boot time.Time
	if st.Status != nil {
		boot = st.BootTime
	}
	writeJSON(w, http.StatusOK, struct {
		Version string      `json:"version"`
		Named   namedStatus `json:"named"`
		Pending bind.Need   `json:"pending"` // before named uses all changes
	}{s.version, st, s.pending.Get(boot)})
}
