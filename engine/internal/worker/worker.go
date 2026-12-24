// Package worker connects the web process of bindholed with the worker. The web process serves
// the web UI as a user without rights, and passes the requests of the API on. The worker checks
// who may do what, and changes BIND. It answers only the web process, over a unix socket.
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
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"bindhole/engine/internal/socket"
)

const (
	timeout = 5 * time.Second
	// refreshEvery is how soon the web process serves a renewed certificate.
	refreshEvery = 10 * time.Second
	// maxAnswer keeps a broken worker from using up the memory.
	maxAnswer = 1 << 20
)

type certificatePEM struct {
	Cert string `json:"cert"` // with its chain
	Key  string `json:"key"`
}

// Server is what the worker answers with.
type Server struct {
	Certificate func() (*tls.Certificate, error) // nil without TLS
	// API gets everything under /api/, and has to check who may do what: the web process
	// lets everyone through.
	API http.Handler
}

// Handler returns what the worker answers the web process with.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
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
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body) // fails only if the web process is gone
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

// Client is the web process's connection to the worker.
type Client struct {
	transport *http.Transport
	cert      atomic.Pointer[tls.Certificate]
	pem       certificatePEM // what cert is from; only Refresh uses it
}

// NewClient returns a Client for the worker that listens at path.
func NewClient(path string) *Client { return &Client{transport: socket.Transport(path)} }

// Transport reaches the worker.
func (c *Client) Transport() http.RoundTripper { return c.transport }

// Certificate is the GetCertificate of a tls.Config. It never asks the worker, as anyone can
// start a handshake: Refresh has to come first, and then Watch.
func (c *Client) Certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if cert := c.cert.Load(); cert != nil {
		return cert, nil
	}
	return nil, errors.New("there is no certificate yet")
}

// Refresh gets the certificate from the worker.
func (c *Client) Refresh(ctx context.Context) error {
	var now certificatePEM
	if err := c.get(ctx, "/certificate", &now); err != nil {
		return err
	}
	if now == c.pem {
		return nil
	}
	cert, err := tls.X509KeyPair([]byte(now.Cert), []byte(now.Key))
	if err != nil {
		return err
	}
	c.cert.Store(&cert)
	c.pem = now
	return nil
}

// Watch refreshes the certificate until ctx is done, so that a renewal needs no restart. The
// last one also serves while the worker does not answer.
func (c *Client) Watch(ctx context.Context) {
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	failed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		err := c.Refresh(ctx)
		if err != nil && !failed {
			slog.Warn("cannot get the TLS certificate from the worker", "error", err)
		}
		failed = err != nil
	}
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
