// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
)

func TestWindowsGracefulShutdownRefusesForeignPeer(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe, "-test.run=^$") //nolint:gosec // Reuse the current test binary as a disposable job process.

	tree, err := platform.StartProcessTree(cmd)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = tree.Close()
		_ = cmd.Wait()
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	deadline, _ := ctx.Deadline()
	if deadlineErr := listener.SetDeadline(deadline); deadlineErr != nil {
		t.Fatal(deadlineErr)
	}

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("listener did not return a TCP address")
	}

	p := &process{tree: tree, port: addr.Port}

	err = p.requestExit(ctx)
	if err == nil || !strings.Contains(err.Error(), "verify graceful shutdown peer") {
		t.Fatalf("expected rejection before UNO negotiation, got %v", err)
	}

	peer, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()

	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	var buf [1]byte
	if n, err := peer.Read(buf[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("foreign peer received UNO traffic: read %d bytes, error %v", n, err)
	}
}
