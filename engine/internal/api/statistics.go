package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bindhole/engine/internal/program"
	"bindhole/engine/internal/querylog"
	"bindhole/engine/internal/statedir"
	"bindhole/engine/internal/statschannel"
)

type statisticsAnswer struct {
	Enabled                bool                 `json:"enabled"`
	Error                  string               `json:"error,omitempty"` // why there are no counts
	*statschannel.Snapshot                      // left out if named has none to give
	History                []statschannel.Point `json:"history"`
}

type queryLogAnswer struct {
	Enabled bool             `json:"enabled"`
	Error   string           `json:"error,omitempty"`
	Queries []querylog.Query `json:"queries"`
}

// getStatistics answers with status 200 even if named gives no counts, as the
// history and the switch still work.
func (s *handlers) getStatistics(w http.ResponseWriter, r *http.Request) {
	port, zones, err := s.conf.StatisticsChannel()
	if err != nil {
		bindError(w, r, err)
		return
	}
	answer := statisticsAnswer{
		Enabled: port != 0,
		History: s.traffic.Points(zoneParam(r)),
	}
	if answer.Enabled {
		stats, err := statschannel.Read(r.Context(), port)
		if err != nil {
			answer.Error = err.Error()
		} else {
			addQuietZones(stats, zones)
			answer.Snapshot = &stats
		}
	}
	writeJSON(w, http.StatusOK, answer)
}

// addQuietZones gives the counted zones without any query a count of zero, as
// named does not mention them.
func addQuietZones(stats statschannel.Snapshot, zones []string) {
	for _, zone := range zones {
		if _, ok := stats.Zones[zone]; !ok {
			stats.Zones[zone] = statschannel.ZoneCounts{Types: map[string]uint64{}}
		}
	}
}

// readSwitch wants an explicit value, so that an empty body turns nothing off.
// It answers the request itself when it returns false.
func readSwitch(w http.ResponseWriter, r *http.Request) (on, ok bool) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !readJSON(w, r, &body) {
		return false, false
	}
	if body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "bad_json", `The request needs "enabled": true or false.`)
		return false, false
	}
	return *body.Enabled, true
}

func (s *handlers) setStatistics(w http.ResponseWriter, r *http.Request) {
	on, ok := readSwitch(w, r)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context()) // finish, even if the client hangs up
	var err error
	if on {
		err = s.conf.EnableStatistics(ctx, s.statisticsPort)
	} else {
		err = s.conf.DisableStatistics(ctx)
	}
	if err != nil {
		bindError(w, r, err)
		return
	}
	s.changed(statedir.NeedsReconfig)
	start := time.Now()
	if err := s.named.Reconfig(ctx); err != nil {
		writeError(w, http.StatusBadGateway, "command_failed", err.Error())
		return
	}
	s.applied(ctx, statedir.NeedsReconfig, start)
	// reconfig succeeds even if named cannot open the port.
	if on {
		stats, err := waitStatistics(ctx, s.statisticsPort)
		if err != nil {
			slog.Error("named does not serve statistics", "port", s.statisticsPort, "error", err)
			writeError(w, http.StatusBadGateway, "command_failed", fmt.Sprintf(
				"Statistics are on, but named does not answer on port %d: %v. See: journalctl -u %s",
				s.statisticsPort, err, s.journal.Unit))
			return
		}
		s.traffic.Add(time.Now(), stats) // so the history does not wait for a second sample
	}
	slog.Info("statistics changed", "enabled", on, "client", clientAddr(r))
	w.WriteHeader(http.StatusNoContent)
}

// waitStatistics gives named a moment to open the statistics port.
func waitStatistics(ctx context.Context, port uint16) (stats statschannel.Snapshot, err error) {
	for attempt := range 5 {
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
		if stats, err = statschannel.Read(ctx, port); err == nil {
			break
		}
	}
	return stats, err
}

func (s *handlers) getQueryLog(w http.ResponseWriter, r *http.Request) {
	limit, err := queryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_limit", err.Error())
		return
	}
	answer := queryLogAnswer{Queries: []querylog.Query{}}
	if status, err := s.named.Status(r.Context()); err != nil {
		answer.Error = err.Error()
	} else {
		answer.Enabled = status.QueryLogging
	}
	queries, err := s.journal.Queries(r.Context(), zoneParam(r), limit)
	if err != nil {
		answer.Error = err.Error()
	} else {
		answer.Queries = queries
	}
	writeJSON(w, http.StatusOK, answer)
}

// setQueryLog changes the option in named.conf, so that it survives a restart,
// and tells named, which reads that option only when it starts.
func (s *handlers) setQueryLog(w http.ResponseWriter, r *http.Request) {
	on, ok := readSwitch(w, r)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	before, err := s.conf.Options(ctx)
	if err != nil {
		bindError(w, r, err)
		return
	}
	if err := s.writeQueryLog(ctx, on); err != nil {
		bindError(w, r, err)
		return
	}
	if err := s.named.SetQueryLog(ctx, program.QueryLog{Enabled: on}); err != nil {
		// Else named.conf would switch the log at the next start, although this failed.
		if undo := s.writeQueryLog(ctx, before.Values["querylog"]); undo != nil {
			slog.Error("cannot put querylog back in named.conf", "error", undo)
		}
		writeError(w, http.StatusBadGateway, "command_failed", err.Error())
		return
	}
	slog.Info("query log changed", "enabled", on, "client", clientAddr(r))
	w.WriteHeader(http.StatusNoContent)
}

// writeQueryLog sets querylog in named.conf, or removes it with nil.
func (s *handlers) writeQueryLog(ctx context.Context, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.conf.SetOptions(ctx, map[string]json.RawMessage{"querylog": raw})
	return err
}

// zoneParam is the zone of the query, spelled as named's counts and log have it.
func zoneParam(r *http.Request) string {
	return strings.TrimSuffix(strings.ToLower(r.URL.Query().Get("zone")), ".")
}

func queryLimit(value string) (int, error) {
	if value == "" {
		return 200, nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil || limit < 1 || limit > 1000 {
		return 0, errors.New("limit must be a number between 1 and 1000")
	}
	return limit, nil
}
