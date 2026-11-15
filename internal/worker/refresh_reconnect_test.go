// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// blockingRefreshSession blocks inside RefreshCapabilities until gate closes,
// to prove the pool lock is not held across the refresh round-trip (M3).
type blockingRefreshSession struct {
	fakeSession

	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (b *blockingRefreshSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.gate
	return b.Capabilities(), nil
}

func TestRefreshCapabilitiesDoesNotHoldPoolLock(t *testing.T) {
	s := &blockingRefreshSession{entered: make(chan struct{}), gate: make(chan struct{})}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(s)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	done := make(chan error, 1)
	go func() { done <- p.RefreshCapabilities(context.Background()) }()

	select {
	case <-s.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start")
	}

	// Stats takes p.mu; it must not block behind the in-flight refresh.
	statsDone := make(chan struct{})

	go func() { _ = p.Stats(); close(statsDone) }()

	select {
	case <-statsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stats blocked behind RefreshCapabilities: pool lock held across I/O")
	}

	close(s.gate)

	if err := <-done; err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}
}

// gatedSession blocks inside Probe until gate closes, so a reconnect can be
// held mid-flight while the pool is closed (m10).
type gatedSession struct {
	fakeSession

	startOnce sync.Once
	started   chan struct{}
	gate      chan struct{}
	closeOnce sync.Once
	closedCh  chan struct{}
}

func (g *gatedSession) Probe(context.Context) error {
	g.startOnce.Do(func() { close(g.started) })
	<-g.gate
	return nil
}

func (g *gatedSession) Close() error {
	_ = g.fakeSession.Close()
	g.closeOnce.Do(func() { close(g.closedCh) })
	return nil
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
