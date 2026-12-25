// Package helper is the smallest process of bindholed. As root it does the few things that
// would give away the whole server if the worker could do them itself: it restarts BIND,
// writes the files right in /etc, saves passwords, and opens the ports of the web UI.
package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"bindhole/engine/internal/auth"
	"bindhole/engine/internal/namedconf"
	"bindhole/engine/internal/socket"
)

const (
	// timeout is longer than systemd takes for a restart of named that fails.
	timeout = 110 * time.Second
	// maxOrder has room for the statements of many thousands of zones.
	maxOrder = 32 << 20
)

type passwordOrder struct {
	Role auth.Role `json:"role"`
	Hash string    `json:"hash"`
}

type fileOrder struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	Text string `json:"text"`
}

// Server is what the helper does for the worker.
type Server struct {
	Restart      func(context.Context) error // of named
	SavePassword func(auth.Role, auth.Hash) error
	Files        []string // the only ones that the worker can have replaced
}

// Handler answers with status 204, or with the reason why it did not do it.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /restart", func(w http.ResponseWriter, r *http.Request) {
		answer(w, s.Restart(context.WithoutCancel(r.Context())))
	})
	mux.HandleFunc("PUT /password", func(w http.ResponseWriter, r *http.Request) {
		var order passwordOrder
		err := read(r, &order)
		if err == nil {
			err = s.savePassword(order)
		}
		answer(w, err)
	})
	mux.HandleFunc("PUT /file", func(w http.ResponseWriter, r *http.Request) {
		var order fileOrder
		err := read(r, &order)
		if err == nil {
			err = s.replaceFile(order)
		}
		answer(w, err)
	})
	return mux
}

func (s *Server) savePassword(order passwordOrder) error {
	var hash auth.Hash
	if err := hash.UnmarshalText([]byte(order.Hash)); err != nil {
		return err
	}
	// Without a hash, nobody could log in to the web UI. A viewer need not exist.
	if order.Role != auth.Viewer && (order.Role != auth.Admin || !hash.IsSet()) {
		return errors.New("there is no password hash for an admin or a viewer")
	}
	return s.SavePassword(order.Role, hash)
}

func (s *Server) replaceFile(order fileOrder) error {
	if !slices.Contains(s.Files, order.Path) {
		return fmt.Errorf("%s is not a file that bindhole changes", order.Path)
	}
	return namedconf.ReplaceFile(order.Path, order.Old, order.Text)
}

func read(r *http.Request, order any) error {
	return json.NewDecoder(io.LimitReader(r.Body, maxOrder)).Decode(order)
}

func answer(w http.ResponseWriter, err error) {
	if err != nil {
		slog.Warn("the helper refused or failed", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Client gives the orders of the worker.
type Client struct{ transport *http.Transport }

// NewClient returns a Client for the helper that listens at path.
func NewClient(path string) *Client { return &Client{socket.Transport(path)} }

// Restart restarts named.
func (c *Client) Restart(ctx context.Context) error {
	return c.order(ctx, http.MethodPost, "/restart", nil)
}

// SavePassword puts the hash into the config file.
func (c *Client) SavePassword(ctx context.Context, role auth.Role, hash auth.Hash) error {
	return c.order(ctx, http.MethodPut, "/password", passwordOrder{Role: role, Hash: hash.String()})
}

// ReplaceFile makes the client a bind.FileWriter.
func (c *Client) ReplaceFile(ctx context.Context, path, old, text string) error {
	return c.order(ctx, http.MethodPut, "/file", fileOrder{Path: path, Old: old, Text: text})
}

func (c *Client) order(ctx context.Context, method, path string, body any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://helper"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	res, err := c.transport.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("bindholed cannot reach its helper: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent {
		return nil
	}
	reason, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return errors.Join(errors.New(strings.TrimSpace(string(reason))), err)
}
