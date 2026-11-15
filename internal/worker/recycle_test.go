// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// countingDial serves a fresh fakeSession per call and records every dial, so
// recycling (which rebuilds the connection through the reconnect path) is
// observable without LibreOffice.
type countingDial struct {
	mu       sync.Mutex
	n        int
	sessions []*fakeSession
}

func (d *countingDial) dial(context.Context, string, *slog.Logger) (Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	s := &fakeSession{}
	d.sessions = append(d.sessions, s)
	d.n++
	return s, nil
}

func (d *countingDial) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.n
}

func (d *countingDial) session(i int) *fakeSession {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.sessions[i]
}

func TestRecycleAfterMaxTasks(t *testing.T) {
	d := &countingDial{}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, recycleOptions(d, 1, 0)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Release(w)

	// One served task hits the threshold: the connection is rebuilt.
	waitFor(t, func() bool { return p.Stats().Reconnects >= 1 })

	if d.count() < 2 {
		t.Fatalf("dial count = %d, want >= 2 after recycling", d.count())
	}

	if d.session(0).closed.Value() == 0 {
		t.Fatal("recycled connection was not closed")
	}

	// The rebuilt worker accepts work again and the task counter reset.
	w2, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire after recycle: %v", err)
	}

	if w2.tasks.Load() != 0 {
		t.Fatalf("task counter = %d, want 0 after rebuild", w2.tasks.Load())
	}

	p.Release(w2)

	waitFor(t, func() bool { return p.Stats().Reconnects >= 2 })
}

func TestRecycleAfterLifetime(t *testing.T) {
	d := &countingDial{}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, recycleOptions(d, 0, time.Millisecond)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	time.Sleep(2 * time.Millisecond)
	p.Release(w)

	waitFor(t, func() bool { return p.Stats().Reconnects >= 1 })

	if d.count() < 2 {
		t.Fatalf("dial count = %d, want >= 2 after lifetime recycling", d.count())
	}
}

func TestRecyclingDisabledByDefault(t *testing.T) {
	d := &countingDial{}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, recycleOptions(d, 0, 0)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = p.Close() }()

	for range 5 {
		w, err := p.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		p.Release(w)
	}

	if d.count() != 1 {
		t.Fatalf("dial count = %d, want 1 with recycling disabled", d.count())
	}
}

func recycleOptions(d *countingDial, maxTasks int, maxLifetime time.Duration) []Option {
	return []Option{
		WithHealthCheck(20*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts:     3,
			InitialInterval: time.Millisecond,
			BackoffFactor:   2,
			MaxInterval:     5 * time.Millisecond,
			TotalWindow:     time.Second,
		}),
		WithRecycling(maxTasks, maxLifetime),
		WithLogger(discardLogger()),
		WithDial(d.dial),
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(time.Millisecond)
	}

	t.Fatal("condition not met before deadline")
}
