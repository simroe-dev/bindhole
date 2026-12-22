package bind

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const serverStatsJSON = `{"json-stats-version":"1.7","boot-time":"2026-12-22T22:05:36.271Z",` +
	`"opcodes":{"QUERY":10,"NOTIFY":0},"rcodes":{"NOERROR":7,"SERVFAIL":0,"NXDOMAIN":3},` +
	`"qtypes":{"A":6,"NS":1}}`

const zoneStatsJSON = `{"json-stats-version":"1.7","views":{` +
	`"_default":{"zones":[{"name":"lab.test","rcodes":{"QryNXDOMAIN":2,"QryUDP":5},` +
	`"qtypes":{"A":4,"NS":1}},{"name":"quiet.test"}]},` +
	`"int":{"zones":[{"name":"Lab.Test.","qtypes":{"A":1}}]},` +
	`"_bind":{"zones":[{"name":"authors.bind","qtypes":{"TXT":1}}]}}}`

// statsChannel stands in for the statistics channel of named, and returns its
// port.
func statsChannel(t *testing.T, status int, server string) uint16 {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/v1/server":
			w.WriteHeader(status)
			w.Write([]byte(server))
		case "/json/v1/zones":
			w.Write([]byte(zoneStatsJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	address, err := url.Parse(srv.URL) // listens on 127.0.0.1
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(address.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	return uint16(port)
}

func TestReadStatistics(t *testing.T) {
	s, err := ReadStatistics(t.Context(), statsChannel(t, http.StatusOK, serverStatsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 22, 22, 5, 36, 271e6, time.UTC); !s.Since.Equal(want) {
		t.Errorf("since %v", s.Since)
	}
	if s.Queries != 10 || !maps.Equal(s.Types, map[string]uint64{"A": 6, "NS": 1}) ||
		!maps.Equal(s.Responses, map[string]uint64{"NOERROR": 7, "NXDOMAIN": 3}) {
		t.Errorf("the server has %d %v %v", s.Queries, s.Types, s.Responses)
	}
	z := s.Zones["lab.test"]
	if len(s.Zones) != 1 || z.Queries != 6 || z.NXDomain != 2 ||
		!maps.Equal(z.Types, map[string]uint64{"A": 5, "NS": 1}) {
		t.Errorf("the zones are %+v", s.Zones)
	}
}

func TestReadStatisticsRefuses(t *testing.T) {
	for _, tc := range []struct {
		what   string
		status int
		server string
	}{
		{"an error status", http.StatusNotFound, serverStatsJSON},
		{"something that is no JSON", http.StatusOK, "<html></html>"},
		{"another version", http.StatusOK, strings.Replace(serverStatsJSON, "1.7", "2.0", 1)},
	} {
		_, err := ReadStatistics(t.Context(), statsChannel(t, tc.status, tc.server))
		if err == nil || !strings.Contains(err.Error(), "not as the statistics channel") {
			t.Errorf("%s: %v", tc.what, err)
		}
	}
}

func queries(points []Point) (counts []uint64) {
	for _, p := range points {
		counts = append(counts, p.Queries)
	}
	return counts
}

func TestTraffic(t *testing.T) {
	var traffic Traffic
	boot := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	now := boot
	add := func(since time.Time, all uint64, zone uint64) {
		now = now.Add(SampleEvery)
		s := Statistics{Since: since, Queries: all, Zones: map[string]ZoneCounts{}}
		if zone > 0 {
			s.Zones["a.test"] = ZoneCounts{Queries: zone}
		}
		traffic.Add(now, s)
	}
	want := func(what, zone string, counts ...uint64) {
		t.Helper()
		if got := queries(traffic.Points(zone)); !slices.Equal(got, counts) {
			t.Errorf("%s: %q has %v, want %v", what, zone, got, counts)
		}
	}

	add(boot, 100, 0)
	want("the first sample", "")
	add(boot, 150, 20)
	add(boot, 160, 20)
	want("increases", "", 50, 10)
	want("increases", "a.test", 20, 0)
	want("an unknown zone", "b.test", 0, 0)

	restart := now
	add(restart, 30, 5)
	want("a restart of named", "", 50, 10, 30)
	want("a restart of named", "a.test", 20, 0, 5)

	traffic.Forget()
	add(restart, 90, 40)
	want("after a gap", "", 50, 10, 30)
	add(restart, 91, 40)
	want("after a gap", "", 50, 10, 30, 1)

	now = now.Add(trafficKept - SampleEvery)
	add(restart, 93, 40)
	want("a day later", "", 1, 2)
	if traffic.Points("") == nil || (&Traffic{}).Points("") == nil {
		t.Error("points are never nil")
	}
}

func TestTrafficRun(t *testing.T) {
	var traffic Traffic
	ctx, cancel := context.WithCancel(t.Context())
	reads := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		traffic.Run(ctx, func(context.Context) (Statistics, error) {
			reads++
			cancel()
			return Statistics{Queries: 7}, nil
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run goes on after the context is done")
	}
	// The one read set the baseline, so another sample makes the first point.
	traffic.Add(time.Now(), Statistics{Queries: 9})
	if got := queries(traffic.Points("")); reads != 1 || !slices.Equal(got, []uint64{2}) {
		t.Errorf("%d reads, then %v", reads, got)
	}
}
