package courier

import (
	"crypto/sha256"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// start runs the sync process against a Queue, like systemd does with bindholed-sync.
func start(t *testing.T) *Queue {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sync.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	q := NewQueue()
	server := &http.Server{Handler: q.Handler()}
	go server.Serve(listener)
	done := make(chan error, 1)
	go func() { done <- Run(t.Context(), path) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
		server.Close()
	})
	return q
}

// other is another server, which answers with the body that it gets.
func other(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if ticket := r.Header.Get(TicketHeader); ticket != "" {
			body = append(body, " with "+ticket...)
		}
		w.Write(append([]byte("got "), body...))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestPinnedCertificateIsTrusted(t *testing.T) {
	q, s := start(t), other(t)
	pin := sha256.Sum256(s.Certificate().Raw)
	body, err := q.Do(t.Context(),
		Request{URL: s.URL, Cert: pin[:], Ticket: "a ticket", Body: []byte("hello")})
	if err != nil || string(body) != "got hello with a ticket" {
		t.Fatalf("%q, %v", body, err)
	}
}

func TestOtherCertificatesAreNot(t *testing.T) {
	q, s := start(t), other(t)
	wrong := sha256.Sum256([]byte("another certificate"))
	for name, r := range map[string]Request{
		"no pin":      {URL: s.URL},
		"another pin": {URL: s.URL, Cert: wrong[:]},
		"plain http":  {URL: strings.Replace(s.URL, "https", "http", 1)},
	} {
		if body, err := q.Do(t.Context(), r); err == nil {
			t.Errorf("%s: sent, got %q", name, body)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	q, s := start(t), other(t)
	pin := sha256.Sum256(s.Certificate().Raw)
	_, err := q.Do(t.Context(), Request{URL: s.URL + "/redirect", Cert: pin[:]})
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Errorf("err is %v", err)
	}
}

// unread fails the test if it is read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("a result for no job is read")
	return 0, io.EOF
}

// A result can be large, so the worker reads none that no job waits for.
func TestOneResultIsReadForAJob(t *testing.T) {
	q := NewQueue()
	post := func(id string, body io.Reader) int {
		w := httptest.NewRecorder()
		q.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/job/"+id, body))
		return w.Code
	}
	done := make(chan error, 1)
	go func() {
		_, err := q.Do(t.Context(), Request{URL: "https://server.test"})
		done <- err
	}()
	id := (<-q.jobs).ID

	if code := post("another", unread{t}); code != http.StatusNotFound {
		t.Errorf("a result for no job: %d", code)
	}
	if code := post(id, strings.NewReader("not JSON")); code != http.StatusBadRequest {
		t.Errorf("a result that cannot be read: %d", code)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("the job ends with %v", err)
	}
	if code := post(id, unread{t}); code != http.StatusNotFound {
		t.Errorf("a second result: %d", code)
	}
}
