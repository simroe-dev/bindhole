// Package worker connects the two processes of bindholed. The front serves the web UI and
// the logins as a user without rights. The worker is root, changes BIND, and answers only
// the front, over a unix socket.
package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/config"
)

const (
	// timeout keeps a stuck worker from holding up the front for ever.
	timeout = 30 * time.Second
	// maxAnswer and maxRequest keep a broken peer from using up the memory, and the
	// config file from growing. A password hash is about 100 bytes.
	maxAnswer  = 1 << 20
	maxRequest = 4096
)

// Settings are what the front needs from files that only root can read.
type Settings struct {
	Config config.Config // bindhole.conf
	Hosts  []string      // the server's names, which logins may use
	Token  string        // the API token of the CLI
}

type certificatePEM struct {
	Cert string `json:"cert"` // with its chain
	Key  string `json:"key"`
}

type passwordChange struct {
	Hash auth.Hash `json:"hash"`
}

// Server is what the worker answers with.
type Server struct {
	Certificate  func() (*tls.Certificate, error) // nil without TLS
	SavePassword func(auth.Hash) error
	API          http.Handler // gets everything under /api/

	// A password change goes into settings, or a front that starts again would
	// take the old password.
	mu       sync.Mutex
	Settings Settings
}

// Handler returns what the worker answers the front with.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("GET /certificate", s.certificate)
	mux.HandleFunc("PUT /password", s.password)
	mux.Handle("/api/", s.API)
	return mux
}

func (s *Server) settings(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	settings := s.Settings
	s.mu.Unlock()
	writeJSON(w, settings)
}

func (s *Server) certificate(w http.ResponseWriter, r *http.Request) {
	if s.Certificate == nil {
		http.NotFound(w, r)
		return
	}
	cert, err := s.Certificate()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := encode(cert)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, body)
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	var body passwordChange
	err := json.NewDecoder(io.LimitReader(r.Body, maxRequest)).Decode(&body)
	// No hash would switch off the web login.
	if err != nil || !body.Hash.IsSet() {
		http.Error(w, "there is no password hash in the request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.SavePassword(body.Hash); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.Settings.Config.Auth.PasswordHash = body.Hash
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(body) // fails only if the front is gone
}

func encode(cert *tls.Certificate) (certificatePEM, error) {
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return certificatePEM{}, fmt.Errorf("encode the key: %w", err)
	}
	var chain bytes.Buffer
	for _, der := range cert.Certificate {
		chain.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}
	keyText := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	return certificatePEM{Cert: chain.String(), Key: string(keyText)}, nil
}

// Client is the front's connection to the worker.
type Client struct {
	transport *http.Transport

	// The last certificate, which also serves while the worker does not answer.
	mu   sync.Mutex
	cert *tls.Certificate
	pem  certificatePEM // what cert is from
}

// NewClient returns a Client for the worker that listens at socket.
func NewClient(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}
	// Without keep-alives, a restarted worker leaves no dead connections behind.
	return &Client{transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}
}

// Transport reaches the worker.
func (c *Client) Transport() http.RoundTripper { return c.transport }

// Settings asks the worker for them.
func (c *Client) Settings(ctx context.Context) (Settings, error) {
	var settings Settings
	err := c.call(ctx, http.MethodGet, "/settings", nil, &settings)
	return settings, err
}

// SavePassword has the worker put hash into the config file.
func (c *Client) SavePassword(hash auth.Hash) error {
	body, err := json.Marshal(passwordChange{hash})
	if err != nil {
		return err
	}
	return c.call(context.Background(), http.MethodPut, "/password", body, nil)
}

// Certificate is the GetCertificate of a tls.Config. It asks the worker each time, so that
// a renewal needs no restart.
func (c *Client) Certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	ctx := context.Background()
	if hello != nil {
		ctx = hello.Context()
	}
	var now certificatePEM
	err := c.call(ctx, http.MethodGet, "/certificate", nil, &now)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && now != c.pem {
		var cert tls.Certificate
		if cert, err = tls.X509KeyPair([]byte(now.Cert), []byte(now.Key)); err == nil {
			c.cert, c.pem = &cert, now
		}
	}
	if err != nil {
		slog.Warn("cannot get the TLS certificate from the worker", "error", err)
		if c.cert == nil {
			return nil, err
		}
	}
	return c.cert, nil
}

// call sends a request to the worker, and reads its JSON answer into result, unless that is
// nil. The error has what the worker says.
func (c *Client) call(ctx context.Context, method, path string, body []byte, result any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://worker"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := c.transport.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("ask the worker: %w", err)
	}
	defer res.Body.Close()
	answer := io.LimitReader(res.Body, maxAnswer)
	if res.StatusCode >= 300 {
		text, err := io.ReadAll(answer)
		reason := strings.TrimSpace(string(text))
		return errors.Join(fmt.Errorf("the worker answers %s: %s", res.Status, reason), err)
	}
	if result == nil {
		return nil
	}
	if err := json.NewDecoder(answer).Decode(result); err != nil {
		return fmt.Errorf("read the answer of the worker: %w", err)
	}
	return nil
}
