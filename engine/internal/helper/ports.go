package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	portsTimeout = 10 * time.Second
	maxPorts     = 2 // the web UI, and with TLS the redirect to it
	maxMessage   = 4096
)

// Web is all that the web process gets to know of bindhole.conf, which only root can read.
type Web struct {
	TLSPort string `json:"tls_port"` // to which the second port redirects, or empty
	HSTS    bool   `json:"hsts"`
	Error   string `json:"error,omitempty"` // why there are no ports
}

// Ports opens the ports of the web UI, the one with the UI first.
type Ports func() (Web, []*net.TCPListener, error)

// ServePorts gives open ports to whoever connects, until the listener closes. It reads
// nothing from them. So the web process needs no right to listen on a port below 1024.
func ServePorts(listener net.Listener, open Ports) error {
	for {
		conn, err := listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := sendPorts(conn, open); err != nil {
			slog.Warn("the web process has not got its ports", "error", err)
		}
	}
}

func sendPorts(conn net.Conn, open Ports) (err error) {
	defer func() { err = errors.Join(err, conn.Close()) }()
	web, listeners, openErr := open()
	if openErr != nil {
		web.Error = openErr.Error()
	}
	var fds []int
	var files []*os.File
	defer func() { // the web process has copies of its own
		for i, l := range listeners {
			_ = l.Close() // nobody has connected yet, so nothing is lost
			if i < len(files) {
				_ = files[i].Close()
			}
		}
	}()
	given := listeners
	if openErr != nil {
		given = nil // all ports or none
	}
	for _, l := range given {
		file, err := l.File()
		if err != nil {
			return err
		}
		files = append(files, file)
		fds = append(fds, int(file.Fd()))
	}
	message, err := json.Marshal(web)
	if err != nil {
		return err
	}
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("a %T cannot carry ports", conn)
	}
	if err := peer.SetDeadline(time.Now().Add(portsTimeout)); err != nil {
		return err
	}
	_, _, err = peer.WriteMsgUnix(message, unix.UnixRights(fds...), nil)
	return errors.Join(err, openErr)
}

// ReceivePorts asks the helper at path for the ports.
func ReceivePorts(ctx context.Context, path string) (Web, []net.Listener, error) {
	ctx, cancel := context.WithTimeout(ctx, portsTimeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return Web{}, nil, fmt.Errorf("ask the helper for the ports: %w", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(portsTimeout)); err != nil {
		return Web{}, nil, err
	}
	message, rights := make([]byte, maxMessage), make([]byte, unix.CmsgSpace(maxPorts*4))
	n, rightsLen, _, _, err := conn.(*net.UnixConn).ReadMsgUnix(message, rights)
	if err != nil {
		return Web{}, nil, fmt.Errorf("ask the helper for the ports: %w", err)
	}
	listeners, err := listenersFrom(rights[:rightsLen])
	if err != nil {
		return Web{}, nil, err
	}
	var web Web
	if err := json.Unmarshal(message[:n], &web); err != nil {
		return Web{}, nil, fmt.Errorf("read the answer of the helper: %w", err)
	}
	if web.Error != "" {
		return Web{}, nil, errors.New(web.Error)
	}
	if len(listeners) == 0 || (web.TLSPort != "") != (len(listeners) == maxPorts) {
		return Web{}, nil, fmt.Errorf("the helper gave %d ports", len(listeners))
	}
	return web, listeners, nil
}

func listenersFrom(rights []byte) (listeners []net.Listener, err error) {
	messages, err := unix.ParseSocketControlMessage(rights)
	if err != nil {
		return nil, err
	}
	for _, m := range messages {
		fds, err := unix.ParseUnixRights(&m)
		if err != nil {
			return nil, err
		}
		for _, fd := range fds {
			l, err := listenerFrom(fd)
			if err != nil {
				return nil, err
			}
			listeners = append(listeners, l)
		}
	}
	return listeners, nil
}

func listenerFrom(fd int) (l net.Listener, err error) {
	file := os.NewFile(uintptr(fd), "port")
	defer func() { err = errors.Join(err, file.Close()) }()
	return net.FileListener(file) // which has a copy of its own
}
