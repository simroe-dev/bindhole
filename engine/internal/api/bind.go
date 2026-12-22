package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"bindhole/engine/internal/bind"
)

// namedStatus is the status of named, or the reason why there is none. It says
// "reachable" and not "running": with a wrong rndc key, named may well run.
type namedStatus struct {
	Reachable    bool   `json:"reachable"`
	Error        string `json:"error,omitempty"`
	*bind.Status        // its fields are left out if it is nil
}

func (s *server) namedStatus(ctx context.Context) namedStatus {
	st, err := s.named.Status(ctx)
	if err != nil {
		return namedStatus{Error: err.Error()}
	}
	return namedStatus{Reachable: true, Status: &st}
}

func (s *server) bindStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.namedStatus(r.Context()))
}

func (s *server) bindReload(w http.ResponseWriter, r *http.Request) {
	s.control(w, r, "reload", s.named.Reload)
}

func (s *server) bindReconfig(w http.ResponseWriter, r *http.Request) {
	s.control(w, r, "reconfig", s.named.Reconfig)
}

// bindRestart only restarts named if that will work. After a failed reload named
// goes on with what it has, but after a failed start there is no named.
func (s *server) bindRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.conf.CheckStart(r.Context()); err != nil {
		bindError(w, r, err)
		return
	}
	s.control(w, r, "restart", s.named.Restart)
}

// control runs a command that changes the state of named.
func (s *server) control(w http.ResponseWriter, r *http.Request, command string, run func(context.Context) error) {
	log := slog.With("command", command, "client", clientAddr(r))
	// named finishes the command even if the client hangs up. Wait for the
	// result in any case, so that it gets into the log.
	ctx := context.WithoutCancel(r.Context())
	if err := run(ctx); err != nil {
		message := err.Error()
		// If the configuration is the reason, rndc only says "failure".
		if rejected, ok := errors.AsType[*bind.Error](s.conf.Check(ctx)); ok {
			message += ". " + rejected.Message
		}
		log.Error("command for named failed", "error", message)
		writeError(w, http.StatusBadGateway, "command_failed", message)
		return
	}
	log.Info("command for named done")
	w.WriteHeader(http.StatusNoContent)
}
