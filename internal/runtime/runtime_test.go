// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package runtime_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/remote"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Compile-time checks: ensure standalone and remote both implement runtime.Runtime.
var (
	_ runtime.Runtime = (*standalone.Runtime)(nil)
	_ runtime.Runtime = (*remote.Runtime)(nil)
	_ runtime.Runtime = (*mockRuntime)(nil)
)

// mockRuntime is a deterministic in-memory Runtime implementation for testing
// interface contracts, lifecycle invariants, and boundary conditions.
type mockRuntime struct {
	mu         sync.Mutex
	tr         transport.Transport
	endpoints  []string
	started    bool
	closed     bool
	closeCount int
	startErr   error
	closeErr   error
}

func (m *mockRuntime) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	if m.startErr != nil {
		return m.startErr
	}

	m.started = true

	return nil
}

func (m *mockRuntime) Endpoints() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.started {
		return nil
	}

	res := make([]string, len(m.endpoints))
	copy(res, m.endpoints)

	return res
}

func (m *mockRuntime) Transport() transport.Transport {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.tr
}

func (m *mockRuntime) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.closeCount++
	m.closed = true

	return m.closeErr
}

func TestRuntimeInterfaceLifecycle(t *testing.T) {
	tr := transport.NewTCP()
	eps := []string{"127.0.0.1:2002", "127.0.0.1:2003"}

	var r runtime.Runtime = newMockRuntime(tr, eps)

	// Invariant 1: Before Start(), Endpoints() must return empty/nil.
	if got := r.Endpoints(); len(got) != 0 {
		t.Fatalf("Endpoints() before Start() = %v, want empty", got)
	}

	// Invariant 2: Transport() should return non-nil transport.
	if r.Transport() != tr {
		t.Fatalf("Transport() = %v, want %v", r.Transport(), tr)
	}

	// Invariant 3: Start() succeeds under valid context.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := r.Start(ctx); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	// Invariant 4: Endpoints() provides valid targets once started.
	startedEps := r.Endpoints()
	if len(startedEps) != len(eps) {
		t.Fatalf("Endpoints() count = %d, want %d", len(startedEps), len(eps))
	}

	for i, ep := range startedEps {
		if ep != eps[i] {
			t.Errorf("Endpoints()[%d] = %q, want %q", i, ep, eps[i])
		}
	}

	// Invariant 5: Close() releases resources cleanly.
	if err := r.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	// Invariant 6: Repeated Close() calls must be safe and idempotent.
	if err := r.Close(); err != nil {
		t.Fatalf("second Close() failed: %v", err)
	}
}

func TestRuntimeStartContextCancellation(t *testing.T) {
	var r runtime.Runtime = newMockRuntime(transport.NewTCP(), []string{"127.0.0.1:2002"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // canceled before Start

	err := r.Start(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Endpoints must still be empty because Start did not succeed.
	if got := r.Endpoints(); len(got) != 0 {
		t.Fatalf("Endpoints() after canceled Start = %v, want empty", got)
	}

	// Cleanup should succeed even when Start failed.
	if err := r.Close(); err != nil {
		t.Fatalf("Close after failed Start: %v", err)
	}
}

func TestRuntimeStartContextTimeout(t *testing.T) {
	var r runtime.Runtime = newMockRuntime(transport.NewTCP(), []string{"127.0.0.1:2002"})

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	err := r.Start(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestRemoteRuntimeFulfillsRuntimeInterface(t *testing.T) {
	tr := transport.NewTCP()
	cfg := remote.Config{
		Endpoints: []remote.Endpoint{
			{ID: "w1", Network: "tcp", Address: "127.0.0.1:2002"},
			{ID: "w2", Network: "tcp", Address: "127.0.0.1:2003"},
		},
		Transport: tr,
	}

	rImpl, err := remote.New(cfg)
	if err != nil {
		t.Fatalf("remote.New: %v", err)
	}

	// Assign to runtime.Runtime interface
	var r runtime.Runtime = rImpl

	if r.Transport() != tr {
		t.Fatal("Transport() did not return configured transport")
	}

	eps := r.Endpoints()
	if len(eps) != 2 || eps[0] != "127.0.0.1:2002" || eps[1] != "127.0.0.1:2003" {
		t.Fatalf("Endpoints() mismatch: %v", eps)
	}

	if err := r.Start(context.Background()); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}
}

func newMockRuntime(tr transport.Transport, eps []string) *mockRuntime {
	return &mockRuntime{
		tr:        tr,
		endpoints: eps,
	}
}
