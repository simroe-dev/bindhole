package share

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/courier"
	"bindhole/engine/internal/seal"
	"bindhole/engine/internal/statedir"
)

// network carries the messages of the servers of a test, as bindholed-sync and the web
// processes do, and can cut servers off.
type network struct {
	mu      sync.Mutex
	servers map[string]*node // by URL
	cut     map[string]bool
	hang    map[string]bool // servers that never answer
}

// node is one server of a test.
type node struct {
	server
	name    string
	url     string
	address netip.Addr
	share   *Share
	named   *fakeNamed
	logins  *fakeLogins
	net     *network
}

type fakeLogins struct {
	mu     sync.Mutex
	hashes map[auth.Role]auth.Hash
}

func (f *fakeLogins) Password(role auth.Role) auth.Hash {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hashes[role]
}

func (f *fakeLogins) SetPassword(_ context.Context, role auth.Role, hash auth.Hash) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hashes[role] = hash
	return nil
}

func (n *node) Do(ctx context.Context, r courier.Request) ([]byte, error) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	n.net.mu.Lock()
	to := n.net.servers["https://"+u.Host]
	cut := n.net.cut[n.url] || to != nil && n.net.cut[to.url]
	hangs := to != nil && n.net.hang[to.url]
	n.net.mu.Unlock()
	if hangs {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if to == nil || cut {
		return nil, errors.New("connection refused")
	}
	// As the API of the other server does, the ticket comes first.
	if u.Path == joinPath {
		if err := to.share.ExpectJoin(r.Ticket); err != nil {
			return nil, err
		}
		return to.share.AnswerJoin(r.Body, n.address)
	}
	if err := to.share.ExpectSync(r.Ticket); err != nil {
		return nil, err
	}
	if len(r.Body) > 16<<20 { // as much as the API takes
		return nil, errors.New("the message is too large")
	}
	return to.share.AnswerSync(r.Body)
}

func newNetwork() *network {
	return &network{servers: map[string]*node{}, cut: map[string]bool{},
		hang: map[string]bool{}}
}

// add returns a server with a zone that only it has, and a password of its own.
func (net *network) add(t *testing.T, name string) *node {
	t.Helper()
	n := &node{server: newServer(t), name: name, url: "https://" + name + ":8443", net: net,
		address: netip.AddrFrom4([4]byte{192, 0, 2, byte(len(net.nodes()) + 1)}),
		named:   &fakeNamed{}, logins: &fakeLogins{hashes: map[auth.Role]auth.Hash{
			auth.Admin: auth.NewHash("password of " + name)}}}
	n.createZone(t, name+".test")
	share, err := New(Config{Dir: n.dir, Zones: n.zones, Conf: n.conf,
		Pending: statedir.NewPending(""), Named: n.named, Courier: n, Name: name, Port: 8443,
		Cert: func() ([]byte, error) { return []byte("certificate of " + name), nil }})
	if err != nil {
		t.Fatal(err)
	}
	share.Attach(n.logins)
	n.share = share
	// A server that joins without saying its address gets the one it calls from.
	net.servers[n.url], net.servers["https://"+n.address.String()+":8443"] = n, n
	return n
}

// join has n join the cluster of a with a new invitation.
func (n *node) join(t *testing.T, a *node) Preview {
	t.Helper()
	invite, _, err := a.share.Invite(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := n.share.Join(t.Context(), JoinRequest{Join: invite, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// sync has all servers exchange what they have and apply it, until nothing moves.
func (net *network) sync(t *testing.T) {
	t.Helper()
	for range 4 {
		for _, n := range net.nodes() {
			n.exchangeAll(t)
			if err := n.share.apply(t.Context()); err != nil {
				t.Fatalf("%s: %v", n.name, err)
			}
		}
	}
}

// exchangeAll exchanges with all other servers, but for those that are cut off.
func (n *node) exchangeAll(t *testing.T) {
	t.Helper()
	if !n.share.InCluster() {
		return
	}
	for id, member := range n.share.node.State.Members() {
		if id != n.share.kept.ID {
			_ = n.share.exchange(t.Context(), id, member) // some are cut off
		}
	}
}

func (n *node) change(t *testing.T, zone string, change func(*bind.Zone) error) {
	t.Helper()
	if _, err := n.zones.Update(t.Context(), zone, change); err != nil {
		t.Fatal(err)
	}
}

// setA sets the address of www and applies it.
func (n *node) setA(t *testing.T, address string) {
	t.Helper()
	n.change(t, example, setWWW(address))
	apply(t, n.share, statedir.NeedsReload)
}

func setWWW(address string) func(*bind.Zone) error {
	return func(z *bind.Zone) error {
		_, err := z.Apply([]bind.Change{{Action: "upsert",
			Records: []bind.Record{record("www A " + address)}}})
		return err
	}
}

// zone lists what the file of a zone holds, like "www A 192.0.2.1", and its serial.
func (n *node) zone(t *testing.T, name string) (string, uint32) {
	t.Helper()
	z, err := n.zones.Get(name)
	if err != nil {
		return err.Error(), 0
	}
	var lines []string
	for _, r := range z.Records("", "") {
		if r.Type != "NS" {
			lines = append(lines, r.Name+" "+r.Type+" "+strings.Join(r.Data, " "))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "; "), z.SOA().Serial
}

// nodes are the servers, each once.
func (net *network) nodes() []*node {
	var list []*node
	for url, n := range net.servers {
		if url == n.url {
			list = append(list, n)
		}
	}
	return list
}

// requireSame fails unless all servers have the zone with the records and the same serial.
func (net *network) requireSame(t *testing.T, zone, records string) {
	t.Helper()
	serials := map[uint32][]string{}
	for _, n := range net.nodes() {
		got, serial := n.zone(t, zone)
		if got != records {
			t.Errorf("%s has %q in %s, want %q", n.name, got, zone, records)
		}
		serials[serial] = append(serials[serial], n.name)
	}
	if len(serials) > 1 {
		t.Errorf("the serials of %s differ: %v", zone, serials)
	}
}

func three(t *testing.T) (net *network, a, b, c *node) {
	t.Helper()
	net = newNetwork()
	a, b, c = net.add(t, "a"), net.add(t, "b"), net.add(t, "c")
	b.join(t, a)
	net.sync(t)
	c.join(t, b)
	net.sync(t)
	return net, a, b, c
}

func TestJoinPreviewsAndMergesZones(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.setA(t, "192.0.2.9") // without a cluster, this publishes nothing
	invite, _, err := a.share.Invite(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.share.Join(t.Context(), JoinRequest{Join: invite})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Replaced, []string{example}) || !slices.Equal(p.Added, []string{"b.test"}) ||
		!p.Passwords || p.Joined || b.share.InCluster() {
		t.Fatalf("preview %+v", p)
	}
	if _, err := b.share.Join(t.Context(), JoinRequest{Join: invite, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	net.sync(t)
	net.requireSame(t, example, "www A 192.0.2.1")
	net.requireSame(t, "a.test", "")
	net.requireSame(t, "b.test", "")
	if b.logins.Password(auth.Admin).String() != a.logins.Password(auth.Admin).String() {
		t.Error("b has its own password still")
	}
	if list := b.share.Status().Conflicts; len(list) != 1 || list[0].Zone != example {
		t.Errorf("conflicts %+v", list)
	}
	// The token works once.
	other := net.add(t, "d")
	_, err = other.share.Join(t.Context(), JoinRequest{Join: invite, Confirm: true})
	said := func(part string) bool { return strings.Contains(err.Error(), part) }
	if err == nil || !said("used") && !said("invitation") {
		t.Errorf("joined with a used string: %v", err)
	}
}

func TestChangesReachAllServers(t *testing.T) {
	net, a, b, c := three(t)
	a.setA(t, "192.0.2.10")
	net.sync(t)
	net.requireSame(t, example, "www A 192.0.2.10")
	b.change(t, example, func(z *bind.Zone) error {
		_, err := z.Add(record("mail A 192.0.2.25"))
		return err
	})
	apply(t, b.share, statedir.NeedsReload)
	net.sync(t)
	net.requireSame(t, example, "mail A 192.0.2.25; www A 192.0.2.10")
	if !slices.Contains(c.named.calls, "reload "+example) {
		t.Errorf("named of c was told %q", c.named.calls)
	}
	for _, n := range []*node{a, b, c} {
		if list := n.share.Status().Conflicts; len(list) > 0 {
			t.Errorf("%s has conflicts %+v", n.name, list)
		}
	}
}

func TestConcurrentChangesAreMergedAndListed(t *testing.T) {
	net, a, b, c := three(t)
	net.cut[c.url] = true
	a.setA(t, "192.0.2.10")
	c.setA(t, "192.0.2.30") // later, and cut off
	net.sync(t)
	if got, _ := c.zone(t, example); got != "www A 192.0.2.30" {
		t.Fatalf("cut off c has %q", got)
	}
	net.cut[c.url] = false
	net.sync(t)
	net.requireSame(t, example, "www A 192.0.2.30")
	for _, n := range []*node{a, b, c} {
		list := n.share.Status().Conflicts
		if len(list) != 1 || !strings.Contains(string(list[0].Lost), "192.0.2.10") {
			t.Errorf("%s has conflicts %+v", n.name, list)
		}
	}
}

func TestUnappliedChangesWaitForTheirApply(t *testing.T) {
	net, a, b, _ := three(t)
	b.change(t, example, func(z *bind.Zone) error {
		_, err := z.Add(record("draft A 192.0.2.66"))
		return err
	})
	a.setA(t, "192.0.2.10")
	net.sync(t)
	if got, _ := b.zone(t, example); got != "draft A 192.0.2.66; www A 192.0.2.1" {
		t.Errorf("b has %q", got)
	}
	if got := b.share.Status().Waiting; !slices.Equal(got, []string{example}) {
		t.Errorf("b waits for %q", got)
	}
	apply(t, b.share, statedir.NeedsReload)
	net.sync(t)
	net.requireSame(t, example, "draft A 192.0.2.66; www A 192.0.2.10")
}

func TestZonesComeAndGo(t *testing.T) {
	net, a, b, _ := three(t)
	b.createZone(t, "new.test", "www A 192.0.2.7")
	apply(t, b.share, statedir.NeedsReconfig)
	net.sync(t)
	net.requireSame(t, "new.test", "www A 192.0.2.7")
	if _, err := a.zones.Delete(t.Context(), "new.test"); err != nil {
		t.Fatal(err)
	}
	apply(t, a.share, statedir.NeedsReconfig)
	net.sync(t)
	for _, n := range net.nodes() {
		if _, err := os.Stat(n.zones.File("new.test")); err == nil {
			t.Errorf("%s still has new.test", n.name)
		}
		for key := range n.share.node.State.Zones["new.test"].Registers {
			if strings.HasPrefix(key, "rr ") {
				t.Errorf("%s keeps %q of the deleted zone", n.name, key)
			}
		}
	}
}

func TestLocksAndOptionsSpread(t *testing.T) {
	net, a, b, c := three(t)
	lock := bind.RecordLock{Name: "www", Type: "A", Comment: "keep it"}
	if _, err := a.zones.LockRecords(t.Context(), example, lock); err != nil {
		t.Fatal(err)
	}
	if err := a.share.Locks(example); err != nil {
		t.Fatal(err)
	}
	_, err := a.conf.SetOptions(t.Context(), map[string]json.RawMessage{
		"allow-query": json.RawMessage(`["192.0.2.0/24"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	apply(t, a.share, statedir.NeedsReconfig)
	net.sync(t)
	for _, n := range []*node{b, c} {
		z, err := n.zones.Get(example)
		if err != nil {
			t.Fatal(err)
		}
		locks, err := n.zones.RecordLocks(z)
		if err != nil || !slices.Equal(locks, []bind.RecordLock{lock}) {
			t.Errorf("%s has locks %v, %v", n.name, locks, err)
		}
		options, err := n.conf.Options(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(options.Values["allow-query"]); got != "[192.0.2.0/24]" {
			t.Errorf("%s has allow-query %s", n.name, got)
		}
	}
	net.requireSame(t, example, "www A 192.0.2.1")
}

func TestPasswordsSpread(t *testing.T) {
	net, a, _, c := three(t)
	hash := auth.NewHash("a new one for all")
	a.logins.hashes[auth.Admin] = hash
	if err := a.share.Password(auth.Admin); err != nil {
		t.Fatal(err)
	}
	net.sync(t)
	if got := c.logins.Password(auth.Admin).String(); got != hash.String() {
		t.Errorf("c has %q", got)
	}
}

func TestZoneThatNamedRefusesIsUndoneEverywhere(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	lenient := filepath.Join(t.TempDir(), "checkzone")
	write(t, lenient, "#!/bin/sh\necho OK\n")
	if err := os.Chmod(lenient, 0o755); err != nil {
		t.Fatal(err)
	}
	a.zones.Checkzone.Path = lenient // as if a ran another BIND
	b.join(t, a)
	net.sync(t)
	a.change(t, example, func(z *bind.Zone) error {
		_, err := z.Add(bind.Record{Name: "note", Type: "TXT", Data: []string{"reject me"}})
		return err
	})
	apply(t, a.share, statedir.NeedsReload)
	net.sync(t)
	net.requireSame(t, example, "www A 192.0.2.1")
	if list := a.share.Status().Conflicts; len(list) == 0 {
		t.Error("nothing is listed")
	}
}

func TestFailedReloadIsTriedAgain(t *testing.T) {
	net, a, b, _ := three(t)
	b.named.fail(errors.New("rndc: connection refused"))
	a.setA(t, "192.0.2.10")
	net.sync(t)
	if got := b.share.Status().Problems[example]; !strings.Contains(got, "connection refused") {
		t.Errorf("b says %q", got)
	}
	// It stays listed while named tries again.
	during := ""
	b.named.reading = func() { during = b.share.Status().Problems[example] }
	net.sync(t)
	if !strings.Contains(during, "connection refused") {
		t.Errorf("while named reads, b says %q", during)
	}
	b.named.reading = nil
	b.named.fail(nil)
	b.named.calls = nil
	net.sync(t)
	if !slices.Contains(b.named.calls, "reload "+example) {
		t.Errorf("named of b was told %q", b.named.calls)
	}
	if got := b.share.Status().Problems; len(got) > 0 {
		t.Errorf("b still says %v", got)
	}
}

// Run applies when it is woken and every while, not on end.
func TestRunRests(t *testing.T) {
	_, a, _, _ := three(t)
	before := a.named.asked()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	a.share.Run(ctx)
	if got := a.named.asked() - before; got > 3 {
		t.Errorf("applied %d times in 300 ms", got)
	}
}

func TestRemovedAndLeavingServers(t *testing.T) {
	net, a, b, c := three(t)
	if err := a.share.Remove(t.Context(), c.share.kept.ID); err != nil {
		t.Fatal(err)
	}
	net.sync(t)
	if !c.share.Status().Removed {
		t.Error("c does not know that it was removed")
	}
	c.setA(t, "192.0.2.99")
	net.sync(t)
	if got, _ := a.zone(t, example); got != "www A 192.0.2.1" {
		t.Errorf("a took the change of a removed server: %q", got)
	}
	// Nor does c answer b, which may not know yet.
	_, req, err := b.share.request(c.share.kept.ID, cluster.Member{Key: c.share.kept.Keys.Public})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.share.ExpectSync(req.Ticket); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Errorf("c expects a sync of b: %v", err)
	}
	_, err = c.share.AnswerSync(req.Body)
	if err == nil || !strings.Contains(err.Error(), "removed") {
		t.Errorf("c answers b: %v", err)
	}
	// Also when c asks on its own.
	id := a.share.kept.ID
	err = c.share.exchange(t.Context(), id, c.share.node.State.Members()[id])
	if err == nil || !strings.Contains(err.Error(), "removed") {
		t.Errorf("err is %v", err)
	}
	if err := b.share.Leave(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := len(a.share.Status().Members); got != 1 || b.share.InCluster() {
		t.Errorf("a has %d members after b left", got)
	}
}

// A directory of zones that is gone, such as of a disk that is not mounted, deletes nothing.
func TestMissingZoneFilesDeleteNothing(t *testing.T) {
	net, a, b, c := three(t)
	away := c.zones.Dir + ".away"
	if err := os.Rename(c.zones.Dir, away); err != nil {
		t.Fatal(err)
	}
	apply(t, c.share, statedir.NeedsReload)
	net.sync(t)
	for _, n := range []*node{a, b} {
		if got, _ := n.zone(t, example); got != "www A 192.0.2.1" {
			t.Errorf("%s has %q", n.name, got)
		}
	}
	if got := c.share.Status().Problems[example]; got != fileGone {
		t.Errorf("c says %q", got)
	}
	if err := os.Rename(away, c.zones.Dir); err != nil {
		t.Fatal(err)
	}
	apply(t, c.share, statedir.NeedsReload)
	net.sync(t)
	net.requireSame(t, example, "www A 192.0.2.1")
	if got := c.share.Status().Problems; len(got) > 0 {
		t.Errorf("c still says %v", got)
	}
}

// A deletion counts only for the zone that was there then, not for one that came after it.
func TestEarlierDeletionDoesNotCount(t *testing.T) {
	net, a, b, c := three(t)
	if _, err := c.zones.Delete(t.Context(), "c.test"); err != nil {
		t.Fatal(err)
	}
	apply(t, c.share, statedir.NeedsReconfig)
	net.sync(t)
	c.createZone(t, "c.test")
	apply(t, c.share, statedir.NeedsReconfig)
	net.sync(t)
	if err := os.Remove(c.zones.File("c.test")); err != nil {
		t.Fatal(err)
	}
	apply(t, c.share, statedir.NeedsReload)
	net.sync(t)
	for _, n := range []*node{a, b} {
		if _, err := n.zones.Get("c.test"); err != nil {
			t.Errorf("%s: %v", n.name, err)
		}
	}
}

func TestOnlyTicketsOfTheClusterAreExpected(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.join(t, a)
	net.sync(t)
	toA := a.share.kept.ID
	_, req, err := b.share.request(toA, b.share.node.State.Members()[toA])
	if err != nil {
		t.Fatal(err)
	}
	if err := a.share.ExpectSync(req.Ticket); err != nil {
		t.Errorf("a ticket of b: %v", err)
	}
	keys, err := seal.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(message{Kind: ticketKind, From: b.share.kept.ID, To: toA,
		Sent: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	box, err := keys.Seal(a.share.kept.Keys.Public, data)
	if err != nil {
		t.Fatal(err)
	}
	forged := string(b.share.kept.ID) + " " + base64.RawURLEncoding.EncodeToString(box)
	for name, ticket := range map[string]string{
		"none": "", "nonsense": "x y", "a forged one": forged,
	} {
		if err := a.share.ExpectSync(ticket); err == nil {
			t.Errorf("%s is expected", name)
		}
	}
	if _, _, err := a.share.Invite(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if err := a.share.ExpectJoin(tokenKey("another token")); err == nil {
		t.Error("a join with another token is expected")
	}
	if err := a.share.Remove(t.Context(), b.share.kept.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.share.ExpectSync(req.Ticket); err == nil {
		t.Error("a ticket of a removed server is expected")
	}
}

// sealed is v as the holder of keys would send it to the holder of to.
func sealed(t *testing.T, keys seal.Keys, to []byte, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	box, err := keys.Seal(to, data)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func wire(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// What a newer bindhole has sent or written may mean something else than this one would read.
func TestNewerFormatsAreRefused(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.join(t, a)
	net.sync(t)
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "bindhole update") {
			t.Errorf("%s: got %v", what, err)
		}
	}
	ofA, ofB := a.share.kept.Keys, b.share.kept.Keys
	msg := message{Version: piecesProtocol + 1, Kind: ticketKind, From: b.share.kept.ID,
		To: a.share.kept.ID, Sent: time.Now()}
	box := sealed(t, ofB, ofA.Public, msg)
	refused("a ticket", a.share.ExpectSync(
		string(msg.From)+" "+base64.RawURLEncoding.EncodeToString(box)))

	msg.Kind = syncKind
	sent := envelope{From: msg.From, Box: sealed(t, ofB, ofA.Public, msg)}
	_, err := a.share.AnswerSync(wire(t, sent))
	refused("a sync", err)

	invite, _, err := a.share.Invite(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := seal.ParseInvite(invite)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := seal.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	req := joinRequest{Version: protocol + 1, From: "new", Sent: time.Now(), Token: parsed.Token,
		Member: cluster.Member{Key: keys.Public}}
	join := envelope{Key: keys.Public, Box: sealed(t, keys, ofA.Public, req)}
	_, err = a.share.AnswerJoin(wire(t, join), a.address)
	refused("a join request", err)

	answer := joinAnswer{Version: protocol + 1}
	_, err = readJoinAnswer(keys, ofA.Public,
		wire(t, envelope{Box: sealed(t, ofA, keys.Public, answer)}))
	refused("a join answer", err)
}

func TestNewerStateFileIsNotRead(t *testing.T) {
	net := newNetwork()
	a := net.add(t, "a")
	if _, _, err := a.share.Invite(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(a.share.path())
	if err != nil {
		t.Fatal(err)
	}
	newer := strings.Replace(string(data), `"version":1,`, `"version":2,`, 1)
	if newer == string(data) {
		t.Fatalf("no version in %.100s", data)
	}
	if err := os.WriteFile(a.share.path(), []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(a.share.Config); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("got %v", err)
	}
}

// A server that does not answer must not keep the others from hearing that one has left.
func TestLeavingTellsServersPastOneThatHangs(t *testing.T) {
	net, a, b, c := three(t)
	net.hang[c.url] = true
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := a.share.Leave(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(b.share.Status().Members); got != 2 {
		t.Errorf("b has %d members after a left", got)
	}
}

// An option that one server cannot take must not hold back the others. One with an entry that
// bindhole cannot add, such as a key, stays as each server has it.
func TestOptionsThatOthersCannotTake(t *testing.T) {
	net := newNetwork()
	a, b := net.add(t, "a"), net.add(t, "b")
	b.join(t, a)
	net.sync(t)
	// By hand, as bindhole would not write these: a key, and a version that the stand-in for
	// named-checkconf rejects.
	write(t, a.conf.Path, "options {\n\trecursion no;\n"+
		"\tallow-query { 192.0.2.0/24; };\n"+
		"\tallow-transfer { key xfer; };\n"+
		"\tversion \"reject me\";\n"+
		"};\ninclude \""+a.conf.ZoneConf+"\";\n")
	apply(t, a.share, statedir.NeedsReconfig)
	net.sync(t)

	value := func(n *node, name string) string {
		t.Helper()
		options, err := n.conf.Options(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(options.Values[name])
	}
	if got := value(b, "allow-query"); got != "[192.0.2.0/24]" {
		t.Errorf("b has allow-query %s", got)
	}
	if got := value(b, "allow-transfer"); got != "[none]" { // closed by default
		t.Errorf("b has allow-transfer %s", got)
	}
	got := b.share.Status().Problems
	if got["option version"] == "" || got["option allow-query"] != "" {
		t.Errorf("b says %v", got)
	}

	// Nor does a lose its key to a change elsewhere.
	_, err := b.conf.SetOptions(t.Context(), map[string]json.RawMessage{
		"allow-transfer": json.RawMessage(`["192.0.2.53"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	apply(t, b.share, statedir.NeedsReconfig)
	net.sync(t)
	if got := value(a, "allow-transfer"); got != "[key xfer]" {
		t.Errorf("a has allow-transfer %s", got)
	}
	if got := a.share.Status().Problems["option allow-transfer"]; !strings.Contains(got, "key xfer") {
		t.Errorf("a says %q", got)
	}
}

// named can take long to read the zones. The other servers, the status and changes here must
// not wait for that.
func TestNothingWaitsForNamed(t *testing.T) {
	_, a, b, _ := three(t)
	a.setA(t, "192.0.2.10")
	a.exchangeAll(t)
	reading, finish := make(chan struct{}), make(chan struct{})
	var once sync.Once
	b.named.reading = func() {
		once.Do(func() {
			close(reading)
			<-finish
		})
	}
	applied := make(chan error)
	go func() { applied <- b.share.apply(t.Context()) }()
	<-reading
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = b.share.Status()
		a.exchangeAll(t) // b answers
		if err := b.share.Applied(t.Context(), statedir.NeedsReload, time.Now()); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Error("b waits for named")
	}
	close(finish)
	<-served
	if err := <-applied; err != nil {
		t.Error(err)
	}
	if got := b.share.Status().Problems; len(got) > 0 {
		t.Errorf("b says %v", got)
	}
}
