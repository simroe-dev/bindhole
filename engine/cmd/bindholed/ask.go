package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"bindhole/engine/internal/api"
	"bindhole/engine/internal/config"
	"bindhole/engine/internal/socket"
)

// ask prints what bindholed answers members of its group for path, and then the HTTP status.
// The bindhole command asks like this and not with curl, as AppArmor profiles can keep curl
// from the socket.
func ask(ctx context.Context, socketPath, path string, out io.Writer) error {
	address := "http://localhost/api/" + path
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	return send(socketPath, request, out)
}

// callAPI does the same for root, who may do everything. Neither the token nor a password
// goes through a port, or into the arguments, which all users see.
func callAPI(socketPath, call string, body io.Reader) job {
	return func(ctx context.Context, cfg config.Config, out io.Writer) error {
		method, path, ok := strings.Cut(call, " ")
		if !ok {
			return fmt.Errorf("%q has no method and path", call)
		}
		token, err := os.ReadFile(cfg.Auth.TokenFile)
		if err != nil {
			return err
		}
		address := "http://localhost/api/" + path
		request, err := http.NewRequestWithContext(ctx, method, address, body)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
		request.Header.Set("Content-Type", "application/json")
		api.FromThisHost(request)
		return send(socketPath, request, out)
	}
}

func send(socketPath string, request *http.Request, out io.Writer) error {
	client := http.Client{Transport: socket.Transport(socketPath), Timeout: 200 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, response.Body)
	if err == nil {
		_, err = fmt.Fprintf(out, "\n%d", response.StatusCode)
	}
	return errors.Join(err, response.Body.Close())
}
