// Package statschannel reads the query counts of BIND's statistics channel, and keeps those of
// the last day.
package statschannel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"bindhole/engine/internal/namedconf"
)

const (
	statsTimeout = 5 * time.Second
	maxStats     = 32 << 20 // bytes of one answer, far more than thousands of zones need
)

// statsClient never uses a proxy, and leaves no idle connections behind. named does not
// redirect, and another program on its port must not choose where the request goes.
var statsClient = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Statistics are the query counts of named since it started.
type Snapshot struct {
	Since     time.Time             `json:"since"`
	Queries   uint64                `json:"queries"`
	Types     map[string]uint64     `json:"types"`     // by record type
	Responses map[string]uint64     `json:"responses"` // by response code, without zeros
	Zones     map[string]ZoneCounts `json:"zones"`
}

// ZoneCounts are the queries that named has answered for a zone.
type ZoneCounts struct {
	Queries  uint64            `json:"queries"`
	NXDomain uint64            `json:"nxdomain"` // for names that do not exist
	Types    map[string]uint64 `json:"types"`
}

type statsDocument struct {
	Version string `json:"json-stats-version"`
}

func (d statsDocument) version() string { return d.Version }

// versioned is an answer that says which format it has.
type versioned interface{ version() string }

type serverStats struct {
	statsDocument
	Boot    time.Time         `json:"boot-time"`
	Opcodes map[string]uint64 `json:"opcodes"`
	Rcodes  map[string]uint64 `json:"rcodes"`
	Qtypes  map[string]uint64 `json:"qtypes"`
}

type zoneStats struct {
	statsDocument
	Views map[string]struct {
		Zones []struct {
			Name   string            `json:"name"`
			Rcodes map[string]uint64 `json:"rcodes"`
			Qtypes map[string]uint64 `json:"qtypes"`
		} `json:"zones"`
	} `json:"views"`
}

// Read reads the counts from named's statistics channel on port.
func Read(ctx context.Context, port uint16) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	var server serverStats
	if err := readStats(ctx, port, "server", &server); err != nil {
		return Snapshot{}, err
	}
	var zones zoneStats
	if err := readStats(ctx, port, "zones", &zones); err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{
		Since:     server.Boot,
		Queries:   server.Opcodes["QUERY"],
		Types:     map[string]uint64{},
		Responses: map[string]uint64{},
		Zones:     zoneCounts(zones),
	}
	maps.Copy(s.Types, server.Qtypes)
	maps.Copy(s.Responses, server.Rcodes)
	maps.DeleteFunc(s.Responses, func(_ string, count uint64) bool { return count == 0 })
	return s, nil
}

// readStats makes sure that what answers on the port is named: another program
// can have taken it, which named only mentions in its log.
func readStats(ctx context.Context, port uint16, what string, dst versioned) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/v1/%s", port, what)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := statsClient.Do(req)
	if err != nil {
		return fmt.Errorf("read the statistics of named: %w", err)
	}
	defer resp.Body.Close()
	err = json.NewDecoder(io.LimitReader(resp.Body, maxStats)).Decode(dst)
	if resp.StatusCode != http.StatusOK || err != nil || !strings.HasPrefix(dst.version(), "1.") {
		return fmt.Errorf("port %d answers, but not as the statistics channel of named", port)
	}
	return nil
}

// zoneCounts adds up the views, and leaves out the built-in zones and those that
// named does not count.
func zoneCounts(stats zoneStats) map[string]ZoneCounts {
	counts := map[string]ZoneCounts{}
	for view, v := range stats.Views {
		if view == "_bind" {
			continue
		}
		for _, z := range v.Zones {
			if len(z.Qtypes) == 0 {
				continue
			}
			name := namedconf.ZoneKey(z.Name)
			c := counts[name]
			if c.Types == nil {
				c.Types = map[string]uint64{}
			}
			for rrtype, n := range z.Qtypes {
				c.Types[rrtype] += n
				c.Queries += n
			}
			c.NXDomain += z.Rcodes["QryNXDOMAIN"]
			counts[name] = c
		}
	}
	return counts
}
