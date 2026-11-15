// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// fakeSession is a scripted Session for state-machine tests.
type fakeSession struct {
	probeErr error
	probes   atomicCount
	closed   atomicCount
}

func (f *fakeSession) Probe(context.Context) error {
	f.probes.Add(1)
	return f.probeErr
}

func (f *fakeSession) Capabilities() *uno.Capabilities {
	return &uno.Capabilities{}
}

func (f *fakeSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	return f.Capabilities(), nil
}

func (f *fakeSession) Close() error { f.closed.Add(1); return nil }

type atomicCount struct {
	n *int64
	m *sync.Mutex
}

func (a *atomicCount) Add(i int64) int64 {
	if a.m == nil {
		a.m = &sync.Mutex{}
		a.n = new(int64)
	}

	a.m.Lock()
	defer a.m.Unlock()

	*a.n += i
	return *a.n
}

func (a *atomicCount) Value() int64 {
	if a.n == nil {
		return 0
	}

	a.m.Lock()
	defer a.m.Unlock()

	return *a.n
}

func TestValidateEndpoints(t *testing.T) {
	if _, err := ValidateEndpoints(nil); err == nil {
		t.Fatal("empty endpoints accepted")
	}

	if _, err := ValidateEndpoints([]string{"  "}); err == nil {
		t.Fatal("blank endpoint accepted")
	}

	if _, err := ValidateEndpoints([]string{"nohost"}); err == nil {
		t.Fatal("host without port accepted")
	}

	if _, err := ValidateEndpoints([]string{"h:70000"}); err == nil {
		t.Fatal("out-of-range port accepted")
	}

	if _, err := ValidateEndpoints([]string{"a:1", "a:1"}); err == nil {
		t.Fatal("duplicate endpoints accepted")
	}

	got, err := ValidateEndpoints([]string{" 127.0.0.1:2002 ", "[::1]:2003"})
	if err != nil {
		t.Fatalf("valid endpoints rejected: %v", err)
	}

	if got[0] != "127.0.0.1:2002" || got[1] != "[::1]:2003" {
		t.Fatalf("normalized endpoints = %v", got)
	}
}

func TestAcquireReleaseCycle(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	if w.State() != StateBusy {
		t.Fatalf("state = %v, want busy", w.State())
	}

	p.Release(w)

	if w.State() != StateIdle {
		t.Fatalf("state = %v, want idle", w.State())
	}

	stats := p.Stats()
	if stats.Idle != 1 || stats.Busy != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestAcquireWaitsForRelease(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, aerr := p.Acquire(ctx); !errors.Is(aerr, context.DeadlineExceeded) {
		t.Fatalf("second Acquire error = %v, want context deadline", aerr)
	}

	p.Release(w)

	got, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}

	if got != w {
		t.Fatal("a different worker was leased")
	}
}

func TestDrainProbeFailReconnectSuccess(t *testing.T) {
	broken := &fakeSession{probeErr: errors.New("connection reset by peer")}
	fresh := &fakeSession{}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dialer(broken, fresh)),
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

	// The drained worker must not be acquirable while reconnect runs.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	if _, err := p.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire during reconnect = %v, want wait", err)
	}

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

func TestIdleProbeFailureEscalatesAfterThreshold(t *testing.T) {
	broken := &fakeSession{probeErr: errors.New("dead")}
	fresh := &fakeSession{}

	p, err := New(context.Background(), []string{"127.0.0.1:1"},
		WithDial(dialer(broken, fresh)),
		WithHealthCheck(10*time.Millisecond, 50*time.Millisecond, 3),
		WithReconnectPolicy(ReconnectPolicy{
			MaxAttempts: 1, InitialInterval: 5 * time.Millisecond,
			BackoffFactor: 1, MaxInterval: 5 * time.Millisecond, TotalWindow: 5 * time.Second,
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	// Never acquire: the health checker must escalate the idle worker on its
	// own after HealthCheckFailures consecutive bad probes.
	deadline := time.Now().Add(5 * time.Second)

	for {
		stats := p.Stats()
		if stats.Idle == 1 && stats.Reconnects == 1 {
			return
		}

		if stats.Removed == 1 {
			t.Fatalf("worker removed instead of reconnected: %+v", stats)
		}

		if time.Now().After(deadline) {
			t.Fatalf("idle escalation did not happen: %+v", stats)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

func TestCloseUnblocksAcquire(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	w, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	_ = w

	go func() {
		time.Sleep(20 * time.Millisecond)

		_ = p.Close()
	}()

	_, err = p.Acquire(context.Background())
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Acquire after Close = %v, want ErrClosed", err)
	}

	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestReconnectPolicyValidation(t *testing.T) {
	cases := []ReconnectPolicy{
		{MaxAttempts: -1, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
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

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(ioDiscard{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

// dialer returns a Dial that serves scripted sessions from a slice.
func dialer(sessions ...Session) func(context.Context, string, *slog.Logger) (Session, error) {
	var (
		mu  sync.Mutex
		idx int
	)
	return func(context.Context, string, *slog.Logger) (Session, error) {
		mu.Lock()
		defer mu.Unlock()

		if idx >= len(sessions) {
			return nil, errors.New("no scripted session left")
		}

		s := sessions[idx]
		idx++
		return s, nil
	}
}

func testConfig() Config {
	return Config{
		HealthCheckInterval: 20 * time.Millisecond,
		HealthCheckTimeout:  50 * time.Millisecond,
		HealthCheckFailures: 3,
		ReconnectPolicy: ReconnectPolicy{
			MaxAttempts:     2,
			InitialInterval: 5 * time.Millisecond,
			BackoffFactor:   2,
			MaxInterval:     20 * time.Millisecond,
			TotalWindow:     2 * time.Second,
		},
		DialTimeout: time.Second,
		Logger:      discardLogger(),
		Dial:        dialer(&fakeSession{}),
	}
}
