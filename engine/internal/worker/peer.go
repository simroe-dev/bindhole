package worker

import (
	"errors"
	"log/slog"
	"net"
	"slices"

	"golang.org/x/sys/unix"
)

type userListener struct {
	*net.UnixListener
	uids []uint32
}

// Only accepts the connections of these users, and closes all others. The permissions of
// the socket already keep others out, unless someone adds them to its group.
func Only(listener *net.UnixListener, uids ...uint32) net.Listener {
	return userListener{listener, uids}
}

// Accept waits for the next connection of one of the users.
func (l userListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, err := peerUID(conn)
		if err == nil && slices.Contains(l.uids, uid) {
			return conn, nil
		}
		slog.Warn("refused a connection to the worker", "uid", uid, "error", err)
		conn.Close() // nothing was read from it, so nothing is lost
	}
}

// peerUID is the user that the kernel saw connect, which the peer cannot forge.
func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || credErr != nil {
		return 0, errors.Join(err, credErr)
	}
	return cred.Uid, nil
}
