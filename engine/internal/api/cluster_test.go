package api

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"bindhole/engine/internal/bind"
	"bindhole/engine/internal/cluster"
	"bindhole/engine/internal/share"
)

// fakeCluster notes what the routes of a cluster ask.
type fakeCluster struct {
	logins share.Logins
	calls  []string
	refuse bool // the messages of other servers
}

func (f *fakeCluster) Attach(l share.Logins) { f.logins = l }
func (f *fakeCluster) Status() share.Status  { return share.Status{Cluster: true} }

func (f *fakeCluster) Invite(_ context.Context, url string) (string, time.Time, error) {
	f.calls = append(f.calls, "invite "+url)
	return "bindhole-join:x", time.Time{}, nil
}

func (f *fakeCluster) Join(_ context.Context, r share.JoinRequest) (share.Preview, error) {
	f.calls = append(f.calls, "join "+r.Join)
	return share.Preview{}, &bind.Error{Key: share.Unreachable, Message: "no answer"}
}

func (f *fakeCluster) Leave(context.Context) error {
	f.calls = append(f.calls, "leave")
	return nil
}

func (f *fakeCluster) Remove(_ context.Context, id cluster.NodeID) error {
	f.calls = append(f.calls, "remove "+string(id))
	return nil
}

func (f *fakeCluster) AnswerJoin(body []byte, client netip.Addr) ([]byte, error) {
	f.calls = append(f.calls, "answer join "+string(body)+" from "+client.String())
	return []byte(`{}`), nil
}

func (f *fakeCluster) AnswerSync(body []byte) ([]byte, error) {
	if f.refuse {
		return nil, &bind.Error{Key: share.Refused, Message: "no"}
	}
	f.calls = append(f.calls, "answer sync "+string(body))
	return []byte(`{"box":""}`), nil
}

func clusterClient(t *testing.T) (*client, *fakeCluster) {
	t.Helper()
	o := options(t)
	f := &fakeCluster{}
	o.Cluster = f
	return newClient(t, serve(t, o)), f
}

func TestClusterRoutes(t *testing.T) {
	c, f := clusterClient(t)
	c.expect(200, "", "POST", "/api/cluster/join", `{"a":1}`)
	c.expect(200, "", "POST", "/api/cluster/sync", `{"b":2}`)
	c.mustLogin(testPassword)
	c.expect(200, "", "GET", "/api/cluster", "")
	c.expect(200, "", "POST", "/api/cluster/invite", `{"url":"https://ns1:8443"}`)
	c.expect(502, share.Unreachable, "POST", "/api/cluster/membership", `{"join":"j"}`)
	c.expect(204, "", "DELETE", "/api/cluster/membership", "")
	c.expect(204, "", "DELETE", "/api/cluster/members/abc", "")
	want := []string{`answer join {"a":1} from 127.0.0.1`, `answer sync {"b":2}`,
		"invite https://ns1:8443", "join j", "leave", "remove abc"}
	if !slices.Equal(f.calls, want) {
		t.Errorf("asked %q, want %q", f.calls, want)
	}
}

func TestTheClusterSharesTheWebPasswords(t *testing.T) {
	c, f := clusterClient(t)
	admin := f.logins.Password("admin")
	if !admin.Matches(testPassword) {
		t.Fatal("the cluster does not get the password")
	}
	c.mustLogin(testPassword)
	if err := f.logins.SetPassword(t.Context(), "admin", admin); err != nil {
		t.Fatal(err)
	}
	c.expect(401, "unauthorized", "GET", "/api/zones", "") // all sessions ended
}

func TestRefusedMessagesSlowDownTheirSender(t *testing.T) {
	c, f := clusterClient(t)
	f.refuse = true
	for range 5 {
		c.expect(403, share.Refused, "POST", "/api/cluster/sync", `{}`)
	}
	res := c.expect(429, "too_many_attempts", "POST", "/api/cluster/sync", `{}`)
	if !strings.Contains(res.body, "refused") {
		t.Errorf("says %s", res.body)
	}
}

func TestInviteUsesTheNameThatTheAdminReached(t *testing.T) {
	for host, want := range map[string]string{
		"ns1.example.com:8443": "https://ns1.example.com:8443",
		"192.0.2.1":            "https://192.0.2.1",
		"localhost:8443":       "",
		"127.0.0.1:8443":       "",
		"[::1]:8443":           "",
		"worker":               "",
	} {
		if got := reachedAt(host); got != want {
			t.Errorf("reachedAt(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestWithoutAClusterTheRoutesAreNotThere(t *testing.T) {
	c := newClient(t, serve(t, options(t)))
	c.expect(404, "not_found", "POST", "/api/cluster/sync", `{}`)
	c.mustLogin(testPassword)
	c.expect(404, "not_found", "GET", "/api/cluster", "")
}

var _ Cluster = (*share.Share)(nil)
