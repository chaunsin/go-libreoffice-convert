// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestNewTCP(t *testing.T) {
	tr := NewTCP()
	if tr == nil {
		t.Fatal("expected non-nil TCPTransport")
	}

	if tr.Dialer == nil {
		t.Fatal("expected non-nil Dialer in TCPTransport")
	}
}

func TestTCPDialNilDialer(t *testing.T) {
	addr := startEcho(t)
	tr := &TCPTransport{Dialer: nil}

	conn, err := tr.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial with nil dialer: %v", err)
	}

	_ = conn.Close()
}

func TestTCPDialInvalidAddress(t *testing.T) {
	tr := NewTCP()

	cases := []struct {
		name string
		addr string
	}{
		{"missing port", "127.0.0.1"},
		{"invalid port", "127.0.0.1:invalidport"},
		{"out of range port", "127.0.0.1:9999999"},
		{"malformed host port", "foo:bar:baz:qux"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tr.DialContext(context.Background(), "tcp", tc.addr)
			if err == nil {
				t.Fatalf("expected dial error for address %q", tc.addr)
			}

			wantPrefix := "transport: tcp dial " + tc.addr + ": "
			if len(err.Error()) < len(wantPrefix) || err.Error()[:len(wantPrefix)] != wantPrefix {
				t.Fatalf("expected error prefix %q, got %q", wantPrefix, err.Error())
			}
		})
	}
}

func TestTCPDialTimeout(t *testing.T) {
	tr := NewTCP()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	// Use Dialer.Control to simulate a slow connection attempt that exceeds context deadline.
	tr.Dialer.Control = func(network, address string, c syscall.RawConn) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
			return nil
		}
	}

	_, err := tr.DialContext(ctx, "tcp", "127.0.0.1:2002")
	if err == nil {
		t.Fatal("expected timeout error")
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		if netErr, ok := errors.AsType[net.Error](err); !ok || !netErr.Timeout() {
			t.Fatalf("expected deadline exceeded or net timeout, got %v", err)
		}
	}
}

func TestTCPDialContextCancelDuringDial(t *testing.T) {
	tr := NewTCP()

	ctx, cancel := context.WithCancel(context.Background())

	tr.Dialer.Control = func(network, address string, c syscall.RawConn) error {
		cancel() // cancel context while dial is in progress

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
			return nil
		}
	}

	_, err := tr.DialContext(ctx, "tcp", "127.0.0.1:2002")
	if err == nil {
		t.Fatal("expected dial error when context is cancelled during dial")
	}

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled in chain, got %v", err)
	}
}

func TestTCPDialReadWrite(t *testing.T) {
	addr := startEcho(t)
	tr := NewTCP()

	conn, err := tr.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	want := []byte("uno-urp-payload\x00\xff")
	if _, err := conn.Write(want); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: got %q want %q", got, want)
	}
}

func TestTCPDialFailurePreservesCause(t *testing.T) {
	tr := NewTCP()

	// Port 1 on loopback is closed; the dial must fail with a wrapped cause.
	_, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("expected dial error")
	}

	if _, ok := errors.AsType[*net.OpError](err); !ok {
		t.Fatalf("expected *net.OpError in chain, got %v", err)
	}
}

func TestTCPDialContextCancel(t *testing.T) {
	tr := NewTCP()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// 10.255.255.1 is non-routable; a canceled context must fail fast.
	_, err := tr.DialContext(ctx, "tcp", "10.255.255.1:2002")
	if err == nil {
		t.Fatal("expected error from cancelled context")
	}

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled in chain, got %v", err)
	}
}

func TestTCPConnDeadlines(t *testing.T) {
	addr := startEcho(t)
	tr := NewTCP()

	conn, err := tr.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if dlErr := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); dlErr != nil {
		t.Fatalf("set read deadline: %v", dlErr)
	}

	buf := make([]byte, 1)

	_, err = conn.Read(buf) // echo server sends nothing until we write
	if err == nil {
		t.Fatal("expected read deadline error")
	}

	if netErr, ok := errors.AsType[net.Error](err); !ok || !netErr.Timeout() {
		t.Fatalf("expected timeout net.Error, got %v", err)
	}
}

func TestTCPConnRepeatedClose(t *testing.T) {
	addr := startEcho(t)
	tr := NewTCP()

	conn, err := tr.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	// Repeated Close must not panic (design.md §18.1 item 6).
	_ = conn.Close()
}

// startEcho runs a loopback TCP echo server for the contract tests
// (design.md §18.1). It never touches UNO: the transport must pass bytes
// through unchanged.
func startEcho(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func() {
				defer func() { _ = conn.Close() }()

				_, _ = io.Copy(conn, conn)
			}()
		}
	}()

	return ln.Addr().String()
}
