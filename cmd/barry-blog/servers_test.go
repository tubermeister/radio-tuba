//go:build darwin || linux

// The constraint above is because syscall.GetsockoptInt, which reads a
// socket's settings back from the kernel, only exists in this form on
// Unix-like systems. The program itself still builds anywhere.

package main

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
	"syscall"
	"testing"
)

// TestNewServerLimitsSendBuffer needs a real socket ergo a real connection. This
// test connects machine to itself over loopback and cleans up when done.
func tcpConn(t *testing.T) *net.TCPConn {
	t.Helper()
	// port 0 asks the kernel for any free port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// closing listener only stops new connections
	// the one accepted  below stays open
	defer ln.Close()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	return server.(*net.TCPConn)
}

// sendBufferOf asks the kernel how big c's send buffer is.
func sendBufferOf(t *testing.T, c *net.TCPConn) int {
	t.Helper()

	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var size int
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		size, sockErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF)
	}); err != nil {
		t.Fatal(err)
	}
	if sockErr != nil {
		t.Fatal(sockErr)
	}
	return size
}

// wantSendBuffer checks that c's send buffer is the one setSendBuffer sets.
func wantSendBuffer(t *testing.T, c *net.TCPConn) {

	t.Helper()
	got := sendBufferOf(t, c)
	// had to change this to work on the vps as for linux reasons (bookeeping overhead according to man page...?)
	// the kernel doubles whatever value you set it to. see https://man7.org/linux/man-pages/man7/socket.7.html
	if got != sendBufferSize && got != 2*sendBufferSize {
		t.Errorf("send buffer is %d bytes; want %d (or %d on Linux)", got, sendBufferSize, 2*sendBufferSize)
	}
}

// The idea here is to check a connection going through NewServer ends up with
// the small buffer
func TestNewServerLimitsSendBuffer(t *testing.T) {
	// server needs a handler and a logger so just pass it notfound and discard
	srv := newServer(http.NotFoundHandler(), slog.New(slog.DiscardHandler))

	tests := []struct {
		name string
		wrap func(net.Conn) net.Conn // what the server's listener hands over
	}{
		{"TCP", func(c net.Conn) net.Conn { return c }},
		// tls.Server only wraps the connection: there's no handshake until
		// the first read or write, so no certificate is needed here.
		{"TLS", func(c net.Conn) net.Conn { return tls.Server(c, &tls.Config{}) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// make a real tcp connection
			conn := tcpConn(t)
			// pass to hook
			srv.ConnContext(context.Background(), tt.wrap(conn))
			// check buffer
			wantSendBuffer(t, conn)
		})
	}
}

// Only TCP connections have a send buffer to set. Anything else gets an
// error, which newServer logs, instead of silently going without.
func TestSetSendBufferRejectsNonTCP(t *testing.T) {
	// net.Pipe makes two connected ends entirely in memory
	// this does satisfy net.Conn, but isn't tcp
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := setSendBuffer(a, sendBufferSize); err == nil {
		t.Error("setSendBuffer accepted an in-memory pipe; want an error")
	}
}
