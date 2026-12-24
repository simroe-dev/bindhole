// Package socket connects the processes of bindholed through unix sockets.
package socket

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/user"
	"strconv"
)

// Listen listens at path for root and the members of group, or only for root without one.
func Listen(path, group string) (*net.UnixListener, error) {
	gid, mode := -1, fs.FileMode(0o600)
	if group != "" {
		g, err := user.LookupGroup(group)
		if err != nil {
			return nil, err
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil {
			return nil, fmt.Errorf("group %s: %w", group, err)
		}
		mode = 0o660
	}
	// A bindholed that was killed leaves its socket behind.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Until then only root may connect, as the umask of the unit takes the right to write
	// from others.
	if err := errors.Join(os.Chown(path, -1, gid), os.Chmod(path, mode)); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	return listener, nil
}

// ListenFor listens at path for root and the user name, and for no other member of the
// user's group.
func ListenFor(path, name string) (net.Listener, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("the user of the web UI: %w", err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("user %s: %w", name, err)
	}
	group, err := user.LookupGroupId(u.Gid)
	if err != nil {
		return nil, err
	}
	listener, err := Listen(path, group.Name)
	if err != nil {
		return nil, err
	}
	return Only(listener, 0, uint32(uid)), nil
}

// Transport sends HTTP requests to the server at path.
func Transport(path string) *http.Transport {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}
	// Without keep-alives, a restarted server leaves no dead connections behind.
	return &http.Transport{DialContext: dial, DisableKeepAlives: true}
}
