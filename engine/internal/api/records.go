package api

import (
	"net/http"

	"bindhole/engine/internal/bind"
)

func (s *handlers) listRecords(w http.ResponseWriter, r *http.Request) {
	z, locks, ok := s.zoneAndLocks(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	list := withLocks(z.Records(query.Get("name"), query.Get("type")), locks)
	problems := z.Problems()
	for i := range list {
		list[i].Problem = problems[list[i].ID]
	}
	writeJSON(w, http.StatusOK, map[string][]listedRecord{"records": list})
}

func (s *handlers) createRecord(w http.ResponseWriter, r *http.Request) {
	var body, rec bind.Record
	if !readJSON(w, r, &body) {
		return
	}
	z, ok := s.changeZone(w, r, func(z *bind.Zone) (err error) {
		rec, err = z.Add(body)
		return err
	})
	if ok {
		logChange(r, "record added", z, "record", rec)
		writeJSON(w, http.StatusCreated, rec)
	}
}

// replaceRecord answers with a new ID, as the ID depends on the content.
func (s *handlers) replaceRecord(w http.ResponseWriter, r *http.Request) {
	var body, rec bind.Record
	if !readJSON(w, r, &body) {
		return
	}
	z, ok := s.changeZone(w, r, func(z *bind.Zone) (err error) {
		rec, err = z.Replace(r.PathValue("id"), body)
		return err
	})
	if ok {
		logChange(r, "record changed", z, "record", rec)
		writeJSON(w, http.StatusOK, rec)
	}
}

// Room for the largest batch, of 1000 records, also with long texts.
const maxBatchSize = 1 << 20

// changeRecords makes all changes of a batch in one change of the zone, or
// none.
func (s *handlers) changeRecords(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Changes []bind.Change `json:"changes"`
	}
	if !readJSONUpTo(w, r, &body, maxBatchSize) {
		return
	}
	var effects []bind.Effect
	z, ok := s.changeZone(w, r, func(z *bind.Zone) (err error) {
		effects, err = z.Apply(body.Changes)
		return err
	})
	if !ok {
		return
	}
	records := []bind.Record{}
	for _, e := range effects {
		logChange(r, "record "+e.Done, z, "record", e.Record)
		if e.Done != "deleted" {
			records = append(records, e.Record)
		}
	}
	writeJSON(w, http.StatusOK, map[string][]bind.Record{"records": records})
}

func (s *handlers) deleteRecord(w http.ResponseWriter, r *http.Request) {
	var rec bind.Record
	z, ok := s.changeZone(w, r, func(z *bind.Zone) (err error) {
		rec, err = z.Remove(r.PathValue("id"))
		return err
	})
	if ok {
		logChange(r, "record deleted", z, "record", rec)
		w.WriteHeader(http.StatusNoContent)
	}
}
