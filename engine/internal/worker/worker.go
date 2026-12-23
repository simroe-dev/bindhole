// Package worker connects the two processes of bindholed. The front serves the web UI as a
// user without rights, and passes the requests of the API on. The worker is root, checks who
// may do what, and changes BIND. It answers only the front, over a unix socket.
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
)

const (
	// timeout keeps a stuck worker from holding up the front for ever.
	timeout = 30 * time.Second
	// maxAnswer keeps a broken worker from using up the memory.
	maxAnswer = 1 << 20
)

// Settings are all that the front gets to know of bindhole.conf, which only root can read.
type Settings struct {
	Listen    string `json:"listen"`     // where the web UI is, as host:port
	TLSListen string `json:"tls_listen"` // where it is with TLS, or empty without
}

type certificatePEM struct {
	Cert string `json:"cert"` // with its chain
	Key  string `json:"key"`
}

// Server is what the worker answers with.
type Server struct {
	Settings    Settings
	Certificate func() (*tls.Certificate, error) // nil without TLS
	// API gets everything under /api/, and has to check who may do what: the front lets
	// everyone through.
	API http.Handler
}

// Handler returns what the worker answers the front with.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.Settings)
	})
	mux.HandleFunc("GET /certificate", s.certificate)
	mux.Handle("/api/", s.API)
	return mux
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
	err := c.get(ctx, "/settings", &settings)
	return settings, err
}

// Certificate is the GetCertificate of a tls.Config. It asks the worker each time, so that
// a renewal needs no restart.
func (c *Client) Certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	ctx := context.Background()
	if hello != nil {
		ctx = hello.Context()
	}
	var now certificatePEM
	err := c.get(ctx, "/certificate", &now)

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

// get reads the JSON answer of the worker into result. The error has what the worker says.
func (c *Client) get(ctx context.Context, path string, result any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://worker"+path, nil)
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
	if err := json.NewDecoder(answer).Decode(result); err != nil {
		return fmt.Errorf("read the answer of the worker: %w", err)
	}
	return nil
}
