// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// captureDirEnv names the directory that receives the raw wire capture. The
// capture only runs when both it and LO_TEST_ENDPOINT are set, so a normal
// integration run never writes files.
const captureDirEnv = "LO_CAPTURE_DIR"

// TestCaptureRealWire records the bytes a real LibreOffice exchange produces, so
// that message-level golden vectors can be taken from the official
// implementation instead of being self-derived (FR-01 / risk R1). The vectors in
// urp/realwire_test.go were extracted from such a capture.
//
// It drives the same production bootstrap as TestM0RealLibreOffice, but over a
// recording net.Conn, and writes one hex file per direction.
func TestCaptureRealWire(t *testing.T) {
	raw := os.Getenv(endpointEnv)
	dir := os.Getenv(captureDirEnv)

	if raw == "" || dir == "" {
		t.Skipf("%s and %s must both be set to capture wire bytes", endpointEnv, captureDirEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	rec, s := captureSession(ctx, t, raw)
	t.Cleanup(func() { _ = s.Close() })

	if _, err := s.Desktop(ctx); err != nil {
		t.Fatalf("Desktop: %v", err)
	}

	sm, err := s.ServiceManager(ctx)
	if err != nil {
		t.Fatalf("ServiceManager: %v", err)
	}

	if _, _, err := sm.Call(ctx, GetAvailableServiceNames); err != nil {
		t.Fatalf("getAvailableServiceNames: %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	rec.mu.Lock()
	sent, received := rec.sent, rec.received
	rec.mu.Unlock()

	for _, f := range []struct {
		name string
		data []byte
	}{
		{"client-to-server.hex", sent},
		{"server-to-client.hex", received},
	} {
		path := filepath.Join(dir, f.name)
		//nolint:gosec // test-only: dir is the operator-supplied LO_CAPTURE_DIR
		if err := os.WriteFile(path, []byte(hex.Dump(f.data)), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}

		t.Logf("%s: %d bytes -> %s", f.name, len(f.data), path)
	}
}

func captureSession(ctx context.Context, t *testing.T, raw string) (*recordingConn, *Session) {
	t.Helper()

	u, err := ParseURL(unoURL(t, raw))
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	addr, err := u.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	//nolint:gosec // test-only: addr is derived from LO_TEST_ENDPOINT
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}

	rec := &recordingConn{Conn: nc}
	c := urp.NewConn(rec, NewRegistry())

	t.Cleanup(func() { _ = c.Close() })

	err = c.Handshake(ctx)
	if err != nil {
		t.Fatalf("Handshake: %v", err)
	}

	s, err := NewSessionWithTransport(ctx, c, u.Object, discardLogger())
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}

	return rec, s
}

// recordingConn tees both directions of a connection. It is test-only: the SDK
// itself never inspects or records traffic.
type recordingConn struct {
	net.Conn

	mu       sync.Mutex
	sent     []byte
	received []byte
}

func (c *recordingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)

	c.mu.Lock()
	c.sent = append(c.sent, b[:n]...)
	c.mu.Unlock()

	return n, err
}

func (c *recordingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)

	c.mu.Lock()
	c.received = append(c.received, b[:n]...)
	c.mu.Unlock()

	return n, err
}
