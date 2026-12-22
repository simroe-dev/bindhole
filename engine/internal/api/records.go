package api

import (
	"net/http"

	"bindhole/engine/internal/bind"
)

// listRecords returns the records of a zone, or only those with the name and
// the type in the query.
func (s *server) listRecords(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Get(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	query := r.URL.Query()
	writeJSON(w, http.StatusOK, map[string][]bind.Record{"records": z.Records(query.Get("name"), query.Get("type"))})
}

func (s *server) createRecord(w http.ResponseWriter, r *http.Request) {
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

// replaceRecord changes a record. Its ID depends on the content, so the answer
// has a new one.
func (s *server) replaceRecord(w http.ResponseWriter, r *http.Request) {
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

func (s *server) deleteRecord(w http.ResponseWriter, r *http.Request) {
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
