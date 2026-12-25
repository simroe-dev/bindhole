package share

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/program"
	"bindhole/engine/internal/statedir"
)

// server is what a share publishes from: zones in a directory, with the stand-ins for
// named-check*.
type server struct {
	zones *bind.Zones
	conf  *namedconf.Conf
	dir   string // of the cluster state
}

const example = "example.test"

func newServer(t *testing.T) server {
	t.Helper()
	testdata, err := filepath.Abs("../bind/testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	state := statedir.Dir{Path: filepath.Join(dir, "state")}
	conf := &namedconf.Conf{
		Path:      filepath.Join(dir, "named.conf"),
		ZoneConf:  filepath.Join(dir, "named.conf.bindhole"),
		StateDir:  state,
		Checkconf: program.Checkconf{Path: filepath.Join(testdata, "fake-checkconf.sh")},
	}
	zones := &bind.Zones{
		Dir:       filepath.Join(dir, "zones"),
		StateDir:  state,
		Checkzone: program.Checkzone{Path: filepath.Join(testdata, "fake-checkzone.sh")},
		Conf:      conf,
		Serial:    bind.SerialIncrement,
		Cache:     &bind.Cache{},
	}
	write(t, conf.Path, "options {\n\trecursion no;\n};\ninclude \""+conf.ZoneConf+"\";\n")
	write(t, conf.ZoneConf, "")
	s := server{zones: zones, conf: conf, dir: filepath.Join(state.Path, "cluster")}
	s.createZone(t, example, "www A 192.0.2.1")
	return s
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// record turns a line like "www A 192.0.2.1" into a record.
func record(line string) bind.Record {
	words := strings.Fields(line)
	return bind.Record{Name: words[0], Type: words[1], Data: words[2:]}
}

func (s server) createZone(t *testing.T, zone string, lines ...string) {
	t.Helper()
	records := []bind.Record{record("@ NS ns.example.net.")}
	for _, line := range lines {
		records = append(records, record(line))
	}
	soa := bind.SOA{Refresh: 14400, Retry: 3600, Expire: 1209600, Minimum: 3600}
	if _, err := s.zones.Create(t.Context(), zone, soa, 3600, records); err != nil {
		t.Fatal(err)
	}
}

func (s server) add(t *testing.T, zone, line string) {
	t.Helper()
	_, err := s.zones.Update(t.Context(), zone, func(z *bind.Zone) error {
		_, err := z.Add(record(line))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// open returns the share of s, as the worker does at its start.
func (s server) open(t *testing.T) *Share {
	t.Helper()
	share, err := New(Config{Dir: s.dir, Zones: s.zones, Conf: s.conf,
		Pending: statedir.NewPending(""), Named: &fakeNamed{}})
	if err != nil {
		t.Fatal(err)
	}
	return share
}

// fakeNamed notes what it is told to read.
type fakeNamed struct {
	mu       sync.Mutex
	calls    []string
	statuses int    // calls of Status
	err      error  // of ReloadZone
	reading  func() // runs during each ReloadZone, if set
}

func (f *fakeNamed) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeNamed) Reconfig(context.Context) error {
	f.note("reconfig")
	return nil
}

func (f *fakeNamed) ReloadZone(_ context.Context, zone string) error {
	f.note("reload " + zone)
	if f.reading != nil {
		f.reading()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

func (f *fakeNamed) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeNamed) Status(context.Context) (program.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses++
	return program.Status{}, nil
}

func (f *fakeNamed) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.statuses
}

// create returns the share of a server that has started a cluster.
func create(t *testing.T, s server) *Share {
	t.Helper()
	share := s.open(t)
	if err := share.start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return share
}

// apply is what happens after the API has had named read everything again: it publishes, and
// Run applies what has waited for that.
func apply(t *testing.T, share *Share, done statedir.Need) {
	t.Helper()
	if err := share.Applied(t.Context(), done, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := share.apply(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// served lists the records of a zone in the shared state, like "www A 192.0.2.1".
func served(share *Share, zone string) string {
	s, ok := share.node.State.Zones[zone]
	if !ok {
		return ""
	}
	var lines []string
	for name, set := range s.Zone().Sets {
		for _, data := range set.Data {
			lines = append(lines, name.Owner+" "+name.Type+" "+strings.Join(data, " "))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "; ")
}

func expect(t *testing.T, share *Share, want string) {
	t.Helper()
	if got := served(share, example); got != want {
		t.Errorf("the cluster has %q, want %q", got, want)
	}
}

const first = "@ NS ns.example.net.; www A 192.0.2.1"

func TestCreatePublishesAll(t *testing.T) {
	s := newServer(t)
	_, err := s.conf.SetOptions(t.Context(), map[string]json.RawMessage{
		"allow-query": json.RawMessage(`["any"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	lock := bind.RecordLock{Name: "www", Type: "A", Comment: "web"}
	if _, err := s.zones.LockRecords(t.Context(), example, lock); err != nil {
		t.Fatal(err)
	}
	share := create(t, s)
	expect(t, share, first)
	z := share.node.State.Zones[example].Zone()
	file, err := s.zones.Get(example)
	if err != nil {
		t.Fatal(err)
	}
	// The lock is a write too, so the serial of the state runs ahead of this small one. It
	// must never fall behind, as secondaries would then not take the zone.
	if z.Serial < file.SOA().Serial {
		t.Errorf("the serial is %d, the file has %d", z.Serial, file.SOA().Serial)
	}
	if got := z.Locks[cluster.Name{Owner: "www", Type: "A"}]; got != "web" {
		t.Errorf("the lock says %q", got)
	}
	for key, want := range map[string]string{
		"option allow-query": `["any"]`,
		"option version":     "null",
		"defaults":           `"refresh":14400`,
	} {
		if got := string(share.node.State.Global.Registers[key].Value); !strings.Contains(got, want) {
			t.Errorf("%s is %s, want %s", key, got, want)
		}
	}
}

func TestOnlyAppliedChangesArePublished(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	s.add(t, example, "mail A 192.0.2.2")
	expect(t, share, first)
	apply(t, share, statedir.NeedsReload)
	expect(t, share, "@ NS ns.example.net.; mail A 192.0.2.2; www A 192.0.2.1")
	z, err := s.zones.Get(example)
	if err != nil {
		t.Fatal(err)
	}
	if got := share.node.State.Zones[example].Zone().Serial; got != z.SOA().Serial {
		t.Errorf("the serial is %d, the file has %d", got, z.SOA().Serial)
	}
}

func TestReconfigPublishesOnlyNewAndGoneZones(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	s.add(t, example, "mail A 192.0.2.2")
	s.createZone(t, "new.test")
	apply(t, share, statedir.NeedsReconfig)
	expect(t, share, first) // named has not read the file again
	if got := served(share, "new.test"); got != "@ NS ns.example.net." {
		t.Errorf("new.test has %q", got)
	}
	if _, err := s.zones.Delete(t.Context(), "new.test"); err != nil {
		t.Fatal(err)
	}
	apply(t, share, statedir.NeedsReconfig)
	if share.node.State.Zones["new.test"].Zone().Exists {
		t.Error("new.test is still there")
	}
}

func TestHandEditsArePublished(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	file, err := os.ReadFile(s.zones.File(example))
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.zones.File(example), string(file)+"hand\tIN\tA\t192.0.2.9\n")
	apply(t, share, statedir.NeedsReload)
	expect(t, share, "@ NS ns.example.net.; hand A 192.0.2.9; www A 192.0.2.1")
}

func TestZoneThatCannotBeSharedKeepsItsLastState(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	file, err := os.ReadFile(s.zones.File(example))
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.zones.File(example), string(file)+"host\tIN\tHINFO\tPC Linux\n")
	apply(t, share, statedir.NeedsReload)
	expect(t, share, first)
	if got := share.kept.Unshared[example]; !strings.Contains(got, "HINFO") {
		t.Errorf("not shared because of %q", got)
	}
	write(t, s.zones.File(example), string(file))
	apply(t, share, statedir.NeedsReload)
	if len(share.kept.Unshared) > 0 {
		t.Errorf("still not shared: %v", share.kept.Unshared)
	}
}

func TestLocksArePublishedAtOnce(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	www := cluster.Name{Owner: "www", Type: "A"}
	locks := func() map[cluster.Name]string { return share.node.State.Zones[example].Zone().Locks }
	wwwA := bind.RecordLock{Name: "www", Type: "A"}
	if _, err := s.zones.LockRecords(t.Context(), example, wwwA); err != nil {
		t.Fatal(err)
	}
	if err := share.Locks("Example.TEST."); err != nil {
		t.Fatal(err)
	}
	if _, ok := locks()[www]; !ok {
		t.Error("the lock is not there")
	}
	if err := s.zones.UnlockRecords(t.Context(), example, wwwA); err != nil {
		t.Fatal(err)
	}
	if err := share.Locks(example); err != nil {
		t.Fatal(err)
	}
	if _, ok := locks()[www]; ok {
		t.Error("the lock is still there")
	}
}

// A file that changed while named was reading is not yet known to be served.
func TestLaterFileWaitsForTheNextApply(t *testing.T) {
	s := newServer(t)
	share := create(t, s)
	s.add(t, example, "mail A 192.0.2.2")
	if err := share.Applied(t.Context(), statedir.NeedsReload, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	expect(t, share, first)
}

func TestNewReadsTheState(t *testing.T) {
	s := newServer(t)
	if s.open(t).InCluster() {
		t.Fatal("in a cluster before it was started")
	}
	created := create(t, s)
	opened := s.open(t)
	if !opened.InCluster() {
		t.Fatal("the state is not read")
	}
	before, err := json.Marshal(created.node.State)
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(opened.node.State)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("read %s, wrote %s", after, before)
	}
	// Nothing changed, so applying writes nothing.
	apply(t, opened, statedir.NeedsReload)
	was := created.node.State.Zones[example].VV.Sum()
	if got := opened.node.State.Zones[example].VV.Sum(); got != was {
		t.Errorf("an apply without changes wrote %d times", got-was)
	}
}

func TestWithoutAClusterNothingIsPublished(t *testing.T) {
	s := newServer(t)
	share := s.open(t)
	apply(t, share, statedir.NeedsReload)
	if err := share.Defaults(bind.ZoneDefaults{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(share.path()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("there is a state file: %v", err)
	}
}
