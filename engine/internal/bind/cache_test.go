package bind

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"bindhole/engine/internal/refusal"
)

// Readers of one version of a zone share it, and a change makes a new one.
func TestReadsShareOneZone(t *testing.T) {
	s := testZones(t)
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	first, err := s.Get("example.test")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Get("example.test"); err != nil || again != first {
		t.Errorf("the second read makes its own, %v", err)
	}

	if _, err := s.add(t, "example.test", "new A 192.0.2.99"); err != nil {
		t.Fatal(err)
	}

	now, err := s.Get("example.test")
	if err != nil || len(now.Records("new", "A")) != 1 || len(first.Records("new", "A")) != 0 {
		t.Errorf("after the change: %v, %v", now.Records("new", "A"), err)
	}
	summary, err := s.Summary("example.test")
	want := len(testRecords) + 1
	if err != nil || summary.Records != want || summary.SOA != now.SOA() {
		t.Errorf("got %+v, %v, want %d records", summary, err, want)
	}
}

func TestOneLoadForEachVersion(t *testing.T) {
	var cache fileCache[int]
	var loads atomic.Int32
	load := func() (int, error) { return int(loads.Add(1)), nil }
	var readers sync.WaitGroup
	for range 10 {
		readers.Go(func() {
			if n, err := cache.get("zone", fileID{size: 1}, load); n != 1 || err != nil {
				t.Errorf("got %d, %v", n, err)
			}
		})
	}
	readers.Wait()

	if n, err := cache.get("zone", fileID{size: 2}, load); n != 2 || err != nil {
		t.Errorf("a new version: got %d, %v", n, err)
	}
}

// panics reports whether f panics.
func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

// A read that panics must not leave an empty value for the next reader.
func TestReadAfterAPanic(t *testing.T) {
	var cache fileCache[int]
	read := func() { cache.get("zone", fileID{}, func() (int, error) { panic("bug") }) }
	for range 2 {
		if !panics(read) {
			t.Error("a read that panicked gave a value")
		}
	}
}

// Only what says something about the file stays; other errors can pass.
func TestWhichErrorsAreKept(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		loads int
	}{
		"an error that can pass": {errors.New("out of memory"), 2},
		"a refusal of the file":  {refusal.New(refusal.ZoneUnsupported, "no"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			var cache fileCache[int]
			loads := 0
			load := func() (int, error) { loads++; return 0, tc.err }

			cache.get("zone", fileID{}, load)
			if _, err := cache.get("zone", fileID{}, load); !errors.Is(err, tc.err) || loads != tc.loads {
				t.Errorf("got %v after %d loads", err, loads)
			}
		})
	}
}

// The parsed zones that stay have no more records together than the limit.
func TestLargeZonesAreNotKept(t *testing.T) {
	var cache Cache
	loads := map[string]int{}
	read := func(path string, records int) {
		t.Helper()
		_, err := cache.zone(zoneFile{path: path}, func() (*Zone, error) {
			loads[path]++
			return &Zone{records: make([]record, records)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	for range 2 {
		read("small", 10)
		read("large", keptRecords+1)
	}
	read("half", keptRecords-10)
	read("small", 10) // room for both
	read("other", 1)  // no room any more
	read("small", 10)

	want := map[string]int{"small": 2, "large": 2, "half": 1, "other": 1}
	for path, n := range want {
		if loads[path] != n {
			t.Errorf("%s was read %d times, want %d", path, loads[path], n)
		}
	}
}
