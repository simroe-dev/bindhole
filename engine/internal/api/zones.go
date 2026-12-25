package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/refusal"
	"bindhole/engine/internal/statedir"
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

func summarize(z bind.Summary) *zoneSummary {
	return &zoneSummary{z.SOA.Serial, z.Records}
}

func (s *handlers) listZones(w http.ResponseWriter, r *http.Request) {
	names, err := s.zones.List()
	if err != nil {
		bindError(w, r, err)
		return
	}
	list := []zoneItem{}
	for _, name := range names {
		item := zoneItem{Name: name}
		if z, err := s.zones.Summary(name); err != nil {
			item.Error = err.Error()
		} else {
			item.zoneSummary = summarize(z)
		}
		list = append(list, item)
	}
	writeJSON(w, http.StatusOK, map[string][]zoneItem{"zones": list})
}

func (s *handlers) getZone(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Summary(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	s.writeZone(w, r, http.StatusOK, z)
}

func (s *handlers) writeZone(w http.ResponseWriter, r *http.Request, status int, z bind.Summary) {
	warnings := s.zones.Notes(r.Context(), z.Name)
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, status, struct {
		Name       string   `json:"name"`
		File       string   `json:"file"`
		DefaultTTL uint32   `json:"default_ttl"`
		SOA        bind.SOA `json:"soa"`
		Records    int      `json:"records"`
		Warnings   []string `json:"warnings"`
	}{z.Name, s.zones.File(z.Name), z.DefaultTTL, z.SOA, z.Records, warnings})
}

func (s *handlers) getZoneDefaults(w http.ResponseWriter, r *http.Request) {
	defaults, err := s.zones.Defaults()
	if err != nil {
		bindError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, defaults)
}

// setZoneDefaults changes the defaults in the request and leaves the others alone.
func (s *handlers) setZoneDefaults(w http.ResponseWriter, r *http.Request) {
	// Read whole before the lock, so that a slow client holds nobody up.
	var sent json.RawMessage
	if !readJSON(w, r, &sent) {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(sent))
	// One change at a time, so that each keeps what the others have set.
	s.defaultsMu.Lock()
	defer s.defaultsMu.Unlock()
	defaults, err := s.zones.Defaults()
	if err != nil {
		bindError(w, r, err)
		return
	}
	if !readJSON(w, r, &defaults) {
		return
	}
	if defaults.NameServers == nil {
		defaults.NameServers = []string{} // null means none, too
	}
	if err := s.zones.SetDefaults(defaults); err != nil {
		bindError(w, r, err)
		return
	}
	warnUnshared("the defaults for new zones", s.share.Defaults(defaults))
	slog.Info("defaults for new zones changed", "client", clientAddr(r))
	writeJSON(w, http.StatusOK, defaults)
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

const maxZoneFile = 1 << 20

// Room for the largest zone file, also with the escapes of JSON.
const maxNewZoneSize = 2 * maxZoneFile

// newZoneInput has either the settings and first records of a zone, or a file
// that has both.
type newZoneInput struct {
	Name       string        `json:"name"`
	DefaultTTL *uint32       `json:"default_ttl"`
	SOA        soaInput      `json:"soa"`
	Records    []bind.Record `json:"records"`
	File       *string       `json:"file"`
}

func (s *handlers) createZone(w http.ResponseWriter, r *http.Request) {
	var body newZoneInput
	if !readJSONUpTo(w, r, &body, maxNewZoneSize) {
		return
	}
	if body.File != nil {
		s.importZone(w, r, body)
		return
	}
	defaults, err := s.zones.Defaults()
	if err != nil {
		bindError(w, r, err)
		return
	}
	soa, ttl := defaults.SOA(), defaults.DefaultTTL
	body.SOA.apply(&soa)
	set(&ttl, body.DefaultTTL)
	records := defaults.WithNameServers(body.Name, body.Records)

	z, err := s.zonesFor(r).Create(context.WithoutCancel(r.Context()), body.Name, soa, ttl, records)
	if err != nil {
		bindError(w, r, err)
		return
	}
	// named may still have a deleted zone of this name, which a reconfig keeps.
	s.changed(statedir.NeedsReload)
	logChange(r, "zone created", z)
	s.writeZone(w, r, http.StatusCreated, z.Summary())
}

func (s *handlers) importZone(w http.ResponseWriter, r *http.Request, body newZoneInput) {
	if body.DefaultTTL != nil || body.SOA != (soaInput{}) || body.Records != nil {
		writeError(w, http.StatusBadRequest, refusal.InvalidZone,
			"With a file, a new zone has only a name besides it.")
		return
	}
	if len(*body.File) > maxZoneFile {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large",
			"The zone file is larger than 1 MiB.")
		return
	}
	z, err := s.zonesFor(r).Import(context.WithoutCancel(r.Context()), body.Name, *body.File)
	if err != nil {
		bindError(w, r, err)
		return
	}
	s.changed(statedir.NeedsReload)
	logChange(r, "zone imported", z)
	s.writeZone(w, r, http.StatusCreated, z.Summary())
}

// exportZone answers with the zone file as it is on the server.
func (s *handlers) exportZone(w http.ResponseWriter, r *http.Request) {
	zone, text, err := s.zones.Export(r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// A valid zone name needs no escapes here.
	w.Header().Set("Content-Disposition", `attachment; filename="`+zone+`.zone"`)
	_, _ = io.WriteString(w, text) // fails only if the client is gone
}

func (s *handlers) updateZone(w http.ResponseWriter, r *http.Request) {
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
		s.writeZone(w, r, http.StatusOK, z.Summary())
	}
}

func (s *handlers) deleteZone(w http.ResponseWriter, r *http.Request) {
	z, err := s.zonesFor(r).Delete(context.WithoutCancel(r.Context()), r.PathValue("zone"))
	if err != nil {
		bindError(w, r, err)
		return
	}
	s.changed(statedir.NeedsReconfig)
	logChange(r, "zone deleted", z)
	w.WriteHeader(http.StatusNoContent)
}

// zonesFor returns the zones for a change, past the guardrails if the request confirms it.
func (s *handlers) zonesFor(r *http.Request) *bind.Zones {
	if r.URL.Query().Get("ignore_guardrails") == "true" {
		return s.zones.Confirmed()
	}
	return s.zones
}

// changeZone answers the request itself when it returns false.
func (s *handlers) changeZone(w http.ResponseWriter, r *http.Request, change func(*bind.Zone) error) (*bind.Zone, bool) {
	// Someone who hangs up in the middle of a change wants to have it or not,
	// but not something in between.
	z, err := s.zonesFor(r).Update(context.WithoutCancel(r.Context()), r.PathValue("zone"), change)
	if err != nil {
		bindError(w, r, err)
		return nil, false
	}
	if !z.Unchanged() {
		s.changed(statedir.NeedsReload)
	}
	return z, true
}

func logChange(r *http.Request, message string, z *bind.Zone, args ...any) {
	slog.With("zone", z.Name(), "serial", z.SOA().Serial, "client", clientAddr(r)).Info(message, args...)
}
