// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"testing"
)

func TestWorkerStats(t *testing.T) {
	p, err := New(context.Background(),
		[]string{"127.0.0.1:1", "127.0.0.1:2"},
		WithDial(dialer(&fakeSession{}, &fakeSession{})),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	stats := p.WorkerStats()
	if len(stats) != 2 {
		t.Fatalf("WorkerStats len = %d, want 2", len(stats))
	}

	if stats[0].Endpoint != "127.0.0.1:1" || stats[1].Endpoint != "127.0.0.1:2" {
		t.Fatalf("WorkerStats endpoints = %q, %q", stats[0].Endpoint, stats[1].Endpoint)
	}

	for i, s := range stats {
		if s.State != StateIdle {
			t.Fatalf("worker %d state = %v, want idle", i, s.State)
		}

		if s.ConnectedAt.IsZero() {
			t.Fatalf("worker %d has zero ConnectedAt", i)
		}
	}
}

// TestWorkerAccessors covers the Worker type's own accessors (Endpoint,
// UnoSession, State.String) through a real Acquire cycle.
func TestWorkerAccessors(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	defer p.Release(w)

	if w.Endpoint() != "127.0.0.1:1" {
		t.Fatalf("Endpoint = %q", w.Endpoint())
	}

	if _, ok := w.UnoSession(); ok {
		t.Fatal("UnoSession reported a fake session as a UNO session")
	}

	for _, state := range []State{StateIdle, StateBusy, StateUnhealthy, StateReconnecting, StateRemoved, State(99)} {
		if state.String() == "" {
			t.Fatalf("State(%d).String() is empty", state)
		}
	}
}
