package api

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"bindhole/engine/internal/bind"
)

// listedRecord is a record with the lock that keeps it as it is, if one does, and what about
// it breaks a guardrail, if anything does.
type listedRecord struct {
	bind.Record
	Lock    *bind.RecordLock `json:"lock,omitempty"`
	Problem string           `json:"problem,omitempty"`
}

func withLocks(records []bind.Record, locks []bind.RecordLock) []listedRecord {
	list := []listedRecord{}
	for _, rec := range records {
		item := listedRecord{Record: rec}
		i := slices.IndexFunc(locks, func(l bind.RecordLock) bool { return l.Covers(rec) })
		if i >= 0 {
			item.Lock = &locks[i]
		}
		list = append(list, item)
	}
	return list
}

// zoneAndLocks answers the request itself when it returns false.
func (s *handlers) zoneAndLocks(
	w http.ResponseWriter, r *http.Request,
) (*bind.Zone, []bind.RecordLock, bool) {
	z, err := s.zones.Get(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return nil, nil, false
	}
	locks, err := s.zones.RecordLocks(z)
	if err != nil {
		bindError(w, r, err)
		return nil, nil, false
	}
	return z, locks, true
}

func (s *handlers) listLocks(w http.ResponseWriter, r *http.Request) {
	_, locks, ok := s.zoneAndLocks(w, r)
	if !ok {
		return
	}
	if locks == nil {
		locks = []bind.RecordLock{}
	}
	writeJSON(w, http.StatusOK, map[string][]bind.RecordLock{"locks": locks})
}

func (s *handlers) lockRecords(w http.ResponseWriter, r *http.Request) {
	var body bind.RecordLock
	if !readJSON(w, r, &body) {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	lock, err := s.zones.LockRecords(ctx, r.PathValue("zone"), body)
	if err != nil {
		bindError(w, r, err)
		return
	}
	logLock(r, "records locked", lock)
	warnUnshared("locks", s.share.Locks(r.PathValue("zone")))
	writeJSON(w, http.StatusCreated, lock)
}

// unlockRecords takes the lock from the query, as a name can be "@".
func (s *handlers) unlockRecords(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	which := bind.RecordLock{Name: query.Get("name"), Type: query.Get("type")}
	ctx := context.WithoutCancel(r.Context())
	if err := s.zones.UnlockRecords(ctx, r.PathValue("zone"), which); err != nil {
		bindError(w, r, err)
		return
	}
	logLock(r, "records unlocked", which)
	warnUnshared("locks", s.share.Locks(r.PathValue("zone")))
	w.WriteHeader(http.StatusNoContent)
}

func logLock(r *http.Request, message string, lock bind.RecordLock) {
	slog.With("zone", r.PathValue("zone"), "name", lock.Name, "type", lock.Type,
		"client", clientAddr(r)).Info(message)
}
