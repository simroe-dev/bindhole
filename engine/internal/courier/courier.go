// Package courier carries requests of the worker to other servers. The worker has no network,
// so the sync process asks it over a unix socket what to send, sends it, and hands the answer
// back. The courier cannot read what it carries, as that is sealed.
package courier

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"bindhole/engine/internal/socket"
)

const (
	maxBody = 64 << 20 // of an answer: a server that joins gets all zones at once

	takeTimeout = 10 * time.Second
	sendTimeout = 50 * time.Second
	waitTimeout = sendTimeout + 10*time.Second
	pollTimeout = 25 * time.Second
	atOnce      = 8 // requests
)

// TicketHeader is the header of Request.Ticket.
const TicketHeader = "Bindhole-Ticket"

// Request is what the worker wants to send.
type Request struct {
	URL  string `json:"url"`
	Cert []byte `json:"cert,omitempty"` // SHA-256 of a certificate to trust besides public ones
	// Ticket shows the other server who sends, before it reads the body.
	Ticket string `json:"ticket"`
	Body   []byte `json:"body"`
}

// job is a request with the id under which its result comes back.
type job struct {
	ID      string  `json:"id"`
	Request Request `json:"request"`
}

// result is what the other server answered, or why it did not.
type result struct {
	Status int    `json:"status,omitempty"`
	Body   []byte `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Queue holds the requests of the worker until the sync process takes them.
type Queue struct {
	jobs chan job

	mu      sync.Mutex
	waiting map[string]chan result
}

// NewQueue returns an empty Queue.
func NewQueue() *Queue {
	return &Queue{jobs: make(chan job), waiting: map[string]chan result{}}
}

// Do has the sync process send r, and returns what the other server answers with status 200.
func (q *Queue) Do(ctx context.Context, r Request) ([]byte, error) {
	id := rand.Text()
	answered := make(chan result, 1)
	q.mu.Lock()
	q.waiting[id] = answered
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.waiting, id)
	}()

	select {
	case q.jobs <- job{ID: id, Request: r}:
	case <-time.After(takeTimeout):
		return nil, errors.New("bindholed-sync takes no requests: see systemctl status bindholed-sync")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case res := <-answered:
		return res.answer()
	case <-time.After(waitTimeout):
		return nil, errors.New("bindholed-sync does not say how sending went")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r result) answer() ([]byte, error) {
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	if r.Status != http.StatusOK {
		return nil, fmt.Errorf("the other server answers %d: %.200s", r.Status, reason(r.Body))
	}
	return r.Body, nil
}

// reason is the message of an error of bindhole's API, or the text of the answer.
func reason(body []byte) []byte {
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &answer) == nil && answer.Error.Message != "" {
		return []byte(answer.Error.Message)
	}
	return bytes.TrimSpace(body)
}

// Handler is what the sync process talks to, over a socket that only it may use.
func (q *Queue) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /job", q.giveJob)
	mux.HandleFunc("POST /job/{id}", q.takeResult)
	return mux
}

// giveJob answers with the next job, or with status 204 if there is none for a while.
func (q *Queue) giveJob(w http.ResponseWriter, r *http.Request) {
	select {
	case j := <-q.jobs:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(j) // fails only if the sync process is gone
	case <-time.After(pollTimeout):
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
	}
}

func (q *Queue) takeResult(w http.ResponseWriter, r *http.Request) {
	// Before the result is read: it can be large, so only one is read for each job.
	answered, ok := q.claim(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	var res result
	// Base64 makes a body a third longer.
	body := http.MaxBytesReader(w, r.Body, 2*maxBody)
	if err := json.NewDecoder(body).Decode(&res); err != nil {
		answered <- result{Error: "bindholed-sync hands back a result that cannot be read"}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	answered <- res // has room, as each id gets one result
	w.WriteHeader(http.StatusNoContent)
}

// claim takes the channel for the result of a job out of those that wait.
func (q *Queue) claim(id string) (chan<- result, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	answered, ok := q.waiting[id]
	delete(q.waiting, id)
	return answered, ok
}

// Run takes the jobs of the worker at socketPath and sends them, until ctx is done.
func Run(ctx context.Context, socketPath string) error {
	worker := &http.Client{
		Transport: socket.Transport(socketPath),
		Timeout:   pollTimeout + takeTimeout,
	}
	free := make(chan struct{}, atOnce)
	var sending sync.WaitGroup
	defer sending.Wait()
	reached := true
	for ctx.Err() == nil {
		j, ok, err := nextJob(ctx, worker)
		if err != nil && reached && ctx.Err() == nil {
			slog.Warn("cannot ask the worker what to send", "error", err)
		}
		reached = err == nil
		if err != nil {
			pause(ctx, time.Second)
		}
		if !ok {
			continue
		}
		free <- struct{}{}
		sending.Go(func() {
			defer func() { <-free }()
			report(ctx, worker, j.ID, send(ctx, j.Request))
		})
	}
	return nil
}

func nextJob(ctx context.Context, worker *http.Client) (job, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://worker/job", nil)
	if err != nil {
		return job{}, false, err
	}
	res, err := worker.Do(req)
	if err != nil {
		return job{}, false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent {
		return job{}, false, nil
	}
	if res.StatusCode != http.StatusOK {
		return job{}, false, fmt.Errorf("the worker answers %s", res.Status)
	}
	var j job
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&j); err != nil {
		return job{}, false, err
	}
	return j, true, nil
}

// report hands the result of a job to the worker.
func report(ctx context.Context, worker *http.Client, id string, res result) {
	data, err := json.Marshal(res)
	if err == nil {
		var req *http.Request
		req, err = http.NewRequestWithContext(ctx, http.MethodPost,
			"http://worker/job/"+url.PathEscape(id), bytes.NewReader(data))
		if err == nil {
			err = drop(worker.Do(req))
		}
	}
	if err != nil {
		slog.Warn("cannot tell the worker how sending went", "error", err)
	}
}

func drop(res *http.Response, err error) error {
	if err != nil {
		return err
	}
	return res.Body.Close()
}

func send(ctx context.Context, r Request) result {
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" {
		return result{Error: "only https addresses can be sent to"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return result{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TicketHeader, r.Ticket)
	res, err := client(u.Hostname(), r.Cert).Do(req)
	if err != nil {
		return result{Error: err.Error()}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return result{Error: err.Error()}
	}
	return result{Status: res.StatusCode, Body: body}
}

// client trusts the certificate with the hash pin, or a public one for host. It goes to no
// proxy and follows no redirect.
func client(host string, pin []byte) *http.Client {
	return &http.Client{
		Timeout: sendTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				// VerifyConnection does it instead, as it also allows the pinned one.
				InsecureSkipVerify: true,
				VerifyConnection:   verify(host, pin),
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func verify(host string, pin []byte) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		certs := state.PeerCertificates // never empty for a client
		if sum := sha256.Sum256(certs[0].Raw); bytes.Equal(sum[:], pin) {
			return nil
		}
		others := x509.NewCertPool()
		for _, c := range certs[1:] {
			others.AddCert(c)
		}
		// The host from the URL, as the state has no name for an IP address.
		_, err := certs[0].Verify(x509.VerifyOptions{DNSName: host, Intermediates: others})
		return err
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
