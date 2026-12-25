package api

import (
	"net/http"
	"time"

	"bindhole/engine/internal/statedir"
)

func (s *handlers) info(w http.ResponseWriter, r *http.Request) {
	st := s.namedStatus(r.Context())
	var boot time.Time
	if st.Status != nil {
		boot = st.BootTime
	}
	var waiting []string
	if s.cluster != nil {
		waiting = s.cluster.Waiting()
	}
	writeJSON(w, http.StatusOK, struct {
		Version string        `json:"version"`
		Named   namedStatus   `json:"named"`
		Pending statedir.Need `json:"pending"` // before named uses all changes
		// Waiting are changes of other servers of a cluster that wait for an apply here.
		Waiting []string `json:"waiting,omitempty"`
	}{s.version, st, s.pending.Get(boot), waiting})
}
