package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

func (s *server) getOptions(w http.ResponseWriter, r *http.Request) {
	options, err := s.conf.Options(r.Context())
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

// setOptions changes the options that are in the request, and leaves the others
// alone.
func (s *server) setOptions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Options map[string]json.RawMessage `json:"options"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	changes, err := s.conf.SetOptions(context.WithoutCancel(r.Context()), body.Options)
	if err != nil {
		bindError(w, r, err)
		return
	}
	if changes != nil {
		slog.Info("options of named changed", "client", clientAddr(r), "options", strings.Join(changes, "; "))
	}
	s.getOptions(w, r)
}
