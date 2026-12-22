package api

import (
	"context"
	"log/slog"
	"net/http"

	"bindhole/engine/internal/bind"
)

// zoneItem is a zone in the list of all zones. If bindhole cannot read the zone
// file, there is only a reason.
type zoneItem struct {
	Name         string `json:"name"`
	Error        string `json:"error,omitempty"`
	*zoneSummary        // its fields are left out if it is nil
}

type zoneSummary struct {
	Serial  uint32 `json:"serial"`
	Records int    `json:"records"` // without the SOA record
}

func summarize(z *bind.Zone) *zoneSummary {
	return &zoneSummary{z.SOA().Serial, len(z.Records("", ""))}
}

func (s *server) listZones(w http.ResponseWriter, r *http.Request) {
	names, err := s.zones.List()
	if err != nil {
		bindError(w, r, err)
		return
	}
	list := []zoneItem{}
	for _, name := range names {
		item := zoneItem{Name: name}
		if z, err := s.zones.Get(name); err != nil {
			item.Error = err.Error()
		} else {
			item.zoneSummary = summarize(z)
		}
		list = append(list, item)
	}
	writeJSON(w, http.StatusOK, map[string][]zoneItem{"zones": list})
}

func (s *server) getZone(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Get(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	s.writeZone(w, r, http.StatusOK, z)
}

func (s *server) writeZone(w http.ResponseWriter, r *http.Request, status int, z *bind.Zone) {
	warnings := s.zones.Notes(r.Context(), z)
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, status, struct {
		Name       string   `json:"name"`
		File       string   `json:"file"`
		DefaultTTL uint32   `json:"default_ttl"`
		SOA        bind.SOA `json:"soa"`
		Records    int      `json:"records"`
		Warnings   []string `json:"warnings"` // from named-checkzone
	}{z.Name(), s.zones.File(z.Name()), z.DefaultTTL(), z.SOA(), len(z.Records("", "")), warnings})
}

// soaInput has the fields of the SOA record that a user can set. The serial is
// not among them, as every change sets it.
type soaInput struct {
	MName   *string `json:"mname"`
	RName   *string `json:"rname"`
	Refresh *uint32 `json:"refresh"`
	Retry   *uint32 `json:"retry"`
	Expire  *uint32 `json:"expire"`
	Minimum *uint32 `json:"minimum"`
}

// apply changes the fields that are in the input, and leaves the others alone.
func (in soaInput) apply(soa *bind.SOA) {
	set(&soa.MName, in.MName)
	set(&soa.RName, in.RName)
	set(&soa.Refresh, in.Refresh)
	set(&soa.Retry, in.Retry)
	set(&soa.Expire, in.Expire)
	set(&soa.Minimum, in.Minimum)
}

func set[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

func (s *server) createZone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string        `json:"name"`
		DefaultTTL *uint32       `json:"default_ttl"`
		SOA        soaInput      `json:"soa"`
		Records    []bind.Record `json:"records"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	// The defaults follow the advice in RFC 1912 and, for the last one, RFC 2308.
	soa := bind.SOA{Refresh: 14400, Retry: 3600, Expire: 1209600, Minimum: 3600}
	ttl := uint32(3600)
	body.SOA.apply(&soa)
	set(&ttl, body.DefaultTTL)

	z, err := s.zones.Create(context.WithoutCancel(r.Context()), body.Name, soa, ttl, body.Records)
	if err != nil {
		bindError(w, r, err)
		return
	}
	logChange(r, "zone created", z)
	s.writeZone(w, r, http.StatusCreated, z)
}

func (s *server) updateZone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DefaultTTL *uint32  `json:"default_ttl"`
		SOA        soaInput `json:"soa"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	z, ok := s.changeZone(w, r, func(z *bind.Zone) error {
		soa, ttl := z.SOA(), z.DefaultTTL()
		body.SOA.apply(&soa)
		set(&ttl, body.DefaultTTL)
		return z.SetSOA(soa, ttl)
	})
	if ok {
		logChange(r, "zone settings changed", z)
		s.writeZone(w, r, http.StatusOK, z)
	}
}

func (s *server) deleteZone(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Delete(context.WithoutCancel(r.Context()), r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	logChange(r, "zone deleted", z)
	w.WriteHeader(http.StatusNoContent)
}

// changeZone changes the zone in the path of the request. If that fails, it
// answers the request and returns false.
func (s *server) changeZone(w http.ResponseWriter, r *http.Request, change func(*bind.Zone) error) (*bind.Zone, bool) {
	// Someone who hangs up in the middle of a change wants to have it or not,
	// but not something in between.
	z, err := s.zones.Update(context.WithoutCancel(r.Context()), r.PathValue("zone"), change)
	if err != nil {
		bindError(w, r, err)
		return nil, false
	}
	return z, true
}

func logChange(r *http.Request, message string, z *bind.Zone, args ...any) {
	slog.With("zone", z.Name(), "serial", z.SOA().Serial, "client", clientAddr(r)).Info(message, args...)
}
