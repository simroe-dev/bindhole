package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"bindhole/engine/internal/bind"
)

// namedStatus is the status of named, or the reason why there is none. It says
// "reachable" and not "running": with a wrong rndc key, named may well run.
type namedStatus struct {
	Reachable    bool   `json:"reachable"`
	Error        string `json:"error,omitempty"`
	*bind.Status        // its fields are left out if it is nil
}

func (s *handlers) namedStatus(ctx context.Context) namedStatus {
	st, err := s.named.Status(ctx)
	if err != nil {
		return namedStatus{Error: err.Error()}
	}
	return namedStatus{Reachable: true, Status: &st}
}

func (s *handlers) bindStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.namedStatus(r.Context()))
}

func (s *handlers) bindReload(w http.ResponseWriter, r *http.Request) {
	s.control(w, r, bind.NeedsReload, s.named.Reload)
}

func (s *handlers) bindReconfig(w http.ResponseWriter, r *http.Request) {
	s.control(w, r, bind.NeedsReconfig, s.named.Reconfig)
}

// bindRestart checks first: after a failed reload named goes on, but after a
// failed start there is no named.
func (s *handlers) bindRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.conf.CheckStart(r.Context()); err != nil {
		bindError(w, r, err)
		return
	}
	s.control(w, r, restart, s.named.Restart)
}

// restart covers all that a reload does.
const restart bind.Need = "restart"

func (s *handlers) control(
	w http.ResponseWriter, r *http.Request, command bind.Need, run func(context.Context) error,
) {
	log := slog.With("command", command, "client", clientAddr(r))
	// named finishes the command even if the client hangs up. Wait for the
	// result in any case, so that it gets into the log.
	ctx := context.WithoutCancel(r.Context())
	start := time.Now()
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
	if command == restart {
		command = bind.NeedsReload
	}
	s.applied(ctx, command, start)
	w.WriteHeader(http.StatusNoContent)
}

// applied notes that named uses what it has been told to read since start, and shares that with
// a cluster.
func (s *handlers) applied(ctx context.Context, done bind.Need, start time.Time) {
	s.did(done, start)
	published("what named uses", s.share.Applied(ctx, done, start))
}
