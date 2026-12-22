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

// Room for the largest batch, of 1000 records, also with long texts.
const maxBatchSize = 1 << 20

// changeRecords makes all changes of a batch, or none. It answers with the
// records that were added or changed.
func (s *server) changeRecords(w http.ResponseWriter, r *http.Request) {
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
