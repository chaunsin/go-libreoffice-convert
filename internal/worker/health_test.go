// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReconnectFirstDialIsImmediate(t *testing.T) {
	broken := &fakeSession{probeErr: errors.New("connection reset by peer")}
	fresh := &fakeSession{}

	// InitialInterval is deliberately far larger than waitFor's deadline: the
	// old loop waited it before every dial, so the first reconnect could never
	// finish in time. The fixed loop dials immediately and only backs off
	// between retries.
	const initialInterval = 5 * time.Second

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dialer(broken, fresh)),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 1, InitialInterval: initialInterval,
			BackoffFactor: 1, MaxInterval: initialInterval, TotalWindow: time.Minute,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Drain(w)

	waitFor(t, func() bool {
		stats := p.Stats()
		return stats.Idle == 1 && stats.Reconnects == 1
	})

	if w.State() != StateIdle {
		t.Fatalf("state = %v, want idle", w.State())
	}

	if w.Conn() != Session(fresh) {
		t.Fatal("worker still bound to the broken session")
	}
}

func TestReconnectRetryStopsOnHealthStop(t *testing.T) {
	var dials atomic.Int32

	reconnectDialed := make(chan struct{})

	var signalOnce sync.Once

	dial := func(_ context.Context, _ string, _ *slog.Logger) (Session, error) {
		if dials.Add(1) == 2 {
			signalOnce.Do(func() { close(reconnectDialed) })
		}
		return &fakeSession{probeErr: errors.New("dead")}, nil
	}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dial),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 3, InitialInterval: time.Second,
			BackoffFactor: 1, MaxInterval: time.Second, TotalWindow: time.Minute,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Drain(w)

	select {
	case <-reconnectDialed:
	case <-time.After(5 * time.Second):
		t.Fatal("first reconnect dial did not happen immediately")
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// healthStop was closed during the retry wait; no further dial may start.
	if got := dials.Load(); got != 2 {
		t.Fatalf("dial count after healthStop = %d, want 2", got)
	}
}

func TestDrainProbeFailReconnectSuccess(t *testing.T) {
	broken := &fakeSession{probeErr: errors.New("connection reset by peer")}
	fresh := &fakeSession{}

	// Gate the reconnect dial so it deterministically holds the worker in
	// Reconnecting while the Acquire assertion below runs. The first dial is
	// now immediate, so an interval-based delay cannot serve that purpose.
	// Both sessions stay *fakeSession: atomic.Value requires one concrete type.
	dialStarted := make(chan struct{})
	dialGate := make(chan struct{})

	var (
		startOnce sync.Once
		dialCount atomic.Int32
	)

	dial := func(_ context.Context, _ string, _ *slog.Logger) (Session, error) {
		if dialCount.Add(1) == 2 {
			startOnce.Do(func() { close(dialStarted) })
			<-dialGate
			return fresh, nil
		}
		return broken, nil
	}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dial),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 2, InitialInterval: 100 * time.Millisecond,
			BackoffFactor: 2, MaxInterval: 200 * time.Millisecond, TotalWindow: 5 * time.Second,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Drain(w)

	select {
	case <-dialStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect dial did not start")
	}

	// The drained worker must not be acquirable while reconnect runs.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	if _, err := p.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire during reconnect = %v, want wait", err)
	}

	close(dialGate)

	// Wait for the reconnect singleflight to finish.
	deadline := time.Now().Add(5 * time.Second)

	for {
		stats := p.Stats()
		if stats.Idle == 1 && stats.Reconnects == 1 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("reconnect did not complete: %+v", stats)
		}

		time.Sleep(5 * time.Millisecond)
	}

	if w.State() != StateIdle {
		t.Fatalf("state = %v, want idle", w.State())
	}

	if w.Conn() != Session(fresh) {
		t.Fatal("worker still bound to the broken session")
	}

	if broken.closed.Value() == 0 {
		t.Fatal("broken session was not closed")
	}

	if _, err := p.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire after reconnect: %v", err)
	}
}

func TestReconnectExhaustionRemovesWorker(t *testing.T) {
	broken := &fakeSession{probeErr: errors.New("dead")}
	extra1 := &fakeSession{probeErr: errors.New("dead")}
	extra2 := &fakeSession{probeErr: errors.New("dead")}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dialer(broken, extra1, extra2)),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 2, InitialInterval: 5 * time.Millisecond,
			BackoffFactor: 1, MaxInterval: 5 * time.Millisecond, TotalWindow: 5 * time.Second,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Drain(w)

	deadline := time.Now().Add(5 * time.Second)

	for {
		stats := p.Stats()
		if stats.Removed == 1 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("worker not removed: %+v", stats)
		}

		time.Sleep(5 * time.Millisecond)
	}

	if _, err := p.Acquire(context.Background()); !errors.Is(err, ErrExhausted) {
		t.Fatalf("Acquire after exhaustion = %v, want ErrExhausted", err)
	}
}

func TestReconnectPolicyValidation(t *testing.T) {
	cases := []ReconnectPolicy{
		{MaxAttempts: -1, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 0, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: 0, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: time.Millisecond, BackoffFactor: 0.5, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: 2 * time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: 0},
	}
	for i, policy := range cases {
		cfg := testConfig()

		cfg.ReconnectPolicy = policy
		if err := cfg.validate(); err == nil {
			t.Errorf("case %d: invalid policy accepted", i)
		}
	}
}

func TestReconnectAfterCloseDoesNotLeakOrResurrect(t *testing.T) {
	initial := &fakeSession{probeErr: errors.New("dead")}
	gated := &gatedSession{
		started:  make(chan struct{}),
		gate:     make(chan struct{}),
		closedCh: make(chan struct{}),
	}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dialer(initial, gated)),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 1, InitialInterval: 5 * time.Millisecond,
			BackoffFactor: 1, MaxInterval: 5 * time.Millisecond, TotalWindow: 5 * time.Second,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	p.Drain(w)

	// Wait until the reconnect is blocked inside the new session's Probe.
	select {
	case <-gated.started:
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect probe did not start")
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Let the probe succeed only after Close: the fresh connection must be
	// closed and the worker must stay removed, not re-enter idle.
	close(gated.gate)

	select {
	case <-gated.closedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("reconnect leaked the new connection after Close")
	}

	if w.State() != StateRemoved {
		t.Fatalf("worker state = %v, want removed", w.State())
	}

	if stats := p.Stats(); stats.Idle != 0 {
		t.Fatalf("idle = %d, want 0 (worker resurrected after Close)", stats.Idle)
	}
}
