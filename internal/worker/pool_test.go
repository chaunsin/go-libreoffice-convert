// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// fakeSession is a scripted Session for state-machine tests.
type fakeSession struct {
	probeErr error
	probes   atomic.Int64
	closed   atomic.Int64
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
	synctest.Test(t, func(t *testing.T) {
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
	})
}

func TestAcquireIsFIFO(t *testing.T) {
	endpoints := []string{"127.0.0.1:1", "127.0.0.1:2"}

	p, err := New(context.Background(), endpoints,
		WithDial(dialer(&fakeSession{}, &fakeSession{})),
		WithHealthCheck(time.Hour, 50*time.Millisecond, 3),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	// The initial idle set is [w1, w2]; leases must follow that order rather
	// than repeatedly handing out the last-appended (hottest) worker.
	first, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}

	if first.Endpoint() != endpoints[0] {
		t.Fatalf("first lease = %q, want %q", first.Endpoint(), endpoints[0])
	}

	second, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("second Acquire: %v", err)
	}

	if second.Endpoint() != endpoints[1] {
		t.Fatalf("second lease = %q, want %q", second.Endpoint(), endpoints[1])
	}

	// Release both and confirm the next lease cycles back to the first worker
	// instead of reusing the most recently released one (LIFO behavior).
	p.Release(first)
	p.Release(second)

	third, err := p.Acquire(context.Background())
	if err != nil {
		t.Fatalf("third Acquire: %v", err)
	}

	if third.Endpoint() != endpoints[0] {
		t.Fatalf("third lease = %q, want %q (idle order must be FIFO)", third.Endpoint(), endpoints[0])
	}
}

func TestIdleProbeFailureEscalatesAfterThreshold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := &fakeSession{probeErr: errors.New("dead")}
		fresh := &fakeSession{}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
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

		// Two bad probes must stay below the failure threshold (3).
		time.Sleep(20 * time.Millisecond)
		synctest.Wait()

		if stats := p.Stats(); stats.Reconnects != 0 || stats.Idle != 1 {
			t.Fatalf("after 2 bad probes: stats = %+v, want idle without reconnect", stats)
		}

		// Third bad probe escalates the idle worker and reconnects it.
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()

		stats := p.Stats()
		if stats.Removed == 1 {
			t.Fatalf("worker removed instead of reconnected: %+v", stats)
		}

		if stats.Idle != 1 || stats.Reconnects != 1 {
			t.Fatalf("after 3 bad probes: stats = %+v, want idle=1 reconnects=1", stats)
		}
	})
}

func TestRSSProbeFailureThreshold(t *testing.T) {
	for _, tc := range []struct {
		name       string
		finishTask func(*Pool, *Worker)
		wantProbes int64
	}{
		{"periodic", nil, 2},
		{"release", (*Pool).Release, 2},
		{"drain", (*Pool).Drain, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				broken := &fakeSession{probeErr: errors.New("probe failed")}
				resume := make(chan struct{})
				samples := 0

				p, err := New(t.Context(), []string{"127.0.0.1:1"},
					WithDial(dialer(broken, &fakeSession{})),
					WithHealthCheck(time.Second, time.Second, 2),
					WithMemoryRecycle(func(ctx context.Context, _ string) (func(context.Context) error, error) {
						samples++

						select {
						case <-resume:
						case <-ctx.Done():
						}
						return nil, ctx.Err()
					}),
				)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = p.Close() }()

				if tc.finishTask == nil {
					time.Sleep(time.Second)
				} else {
					w, err := p.Acquire(t.Context())
					if err != nil {
						t.Fatal(err)
					}

					tc.finishTask(p, w)
				}

				synctest.Wait()

				if samples != 1 || p.TryAcquire("") != nil {
					t.Fatalf("expected exclusive RSS sampling, got samples=%d stats=%+v", samples, p.Stats())
				}

				close(resume)
				synctest.Wait()

				if tc.wantProbes > 1 {
					if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 0 || broken.probes.Load() != 1 {
						t.Fatalf("after first failed probe: %+v, want idle without reconnect", stats)
					}

					time.Sleep(time.Second)
					synctest.Wait()
				}

				if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 1 || broken.probes.Load() != tc.wantProbes {
					t.Fatalf("got probes=%d stats=%+v, want reconnect after %d probes", broken.probes.Load(), stats, tc.wantProbes)
				}
			})
		})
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

	// Park a second Acquire in a goroutine, then close. The done channel makes
	// the wake-up assertion deterministic without a timing sleep.
	acquireDone := make(chan error, 1)

	go func() {
		_, err := p.Acquire(context.Background())
		acquireDone <- err
	}()

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case err := <-acquireDone:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("Acquire after Close = %v, want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Acquire did not unblock after Close")
	}

	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestNewDialTimeoutBoundsBackgroundContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()

		_, err := New(context.Background(), []string{"127.0.0.1:1"},
			WithDial(blackHoleDial), WithDialTimeout(100*time.Millisecond))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("New error = %v, want context deadline exceeded", err)
		}

		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Fatalf("New took %v, want the 100ms DialTimeout", elapsed)
		}
	})
}

func TestNewCanceledContextClosesSessionFromNonCooperativeDial(t *testing.T) {
	session := &fakeSession{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := New(ctx, []string{"127.0.0.1:1"}, WithDial(func(context.Context, string, *slog.Logger) (Session, error) {
		return session, nil
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("New error = %v, want context.Canceled", err)
	}

	if session.closed.Load() != 1 {
		t.Fatalf("session close count = %d, want 1", session.closed.Load())
	}
}

func TestNewDialFailureClosesEarlierSessions(t *testing.T) {
	first := &fakeSession{}
	dial := func(ctx context.Context, endpoint string, log *slog.Logger) (Session, error) {
		if endpoint == "127.0.0.1:1" {
			return first, nil
		}
		return blackHoleDial(ctx, endpoint, log)
	}

	_, err := New(context.Background(), []string{"127.0.0.1:1", "127.0.0.1:2"},
		WithDial(dial), WithDialTimeout(50*time.Millisecond))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("New error = %v, want context deadline exceeded", err)
	}

	if first.closed.Load() == 0 {
		t.Fatal("session dialed before the failure was not closed")
	}
}

// blockingCloseSession blocks inside Close until gate closes, to prove the
// pool lock is not held across session teardown.
type blockingCloseSession struct {
	fakeSession

	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (b *blockingCloseSession) Close() error {
	b.once.Do(func() { close(b.entered) })
	<-b.gate
	return b.fakeSession.Close()
}

func TestCloseDoesNotHoldPoolLock(t *testing.T) {
	s := &blockingCloseSession{entered: make(chan struct{}), gate: make(chan struct{})}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(s)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- p.Close() }()

	select {
	case <-s.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not start")
	}

	// Stats takes p.mu; it must not block behind the in-flight session Close.
	statsDone := make(chan struct{})

	go func() { _ = p.Stats(); close(statsDone) }()

	select {
	case <-statsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stats blocked behind session Close: pool lock held across teardown")
	}

	close(s.gate)

	if err := <-closeDone; err != nil {
		t.Fatalf("Close: %v", err)
	}
}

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

// blockingCapabilitiesSession blocks inside Capabilities until gate closes,
// to prove the pool lock is not held across the session call.
type blockingCapabilitiesSession struct {
	fakeSession

	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (b *blockingCapabilitiesSession) Capabilities() *uno.Capabilities {
	b.once.Do(func() { close(b.entered) })
	<-b.gate
	return b.fakeSession.Capabilities()
}

func TestCapabilitiesDoesNotHoldPoolLock(t *testing.T) {
	s := &blockingCapabilitiesSession{entered: make(chan struct{}), gate: make(chan struct{})}

	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(s)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	done := make(chan struct{})

	go func() { _, _ = p.Capabilities(); close(done) }()

	select {
	case <-s.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Capabilities did not start")
	}

	// Stats takes p.mu; it must not block behind the in-flight call.
	statsDone := make(chan struct{})

	go func() { _ = p.Stats(); close(statsDone) }()

	select {
	case <-statsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stats blocked behind Capabilities: pool lock held across session call")
	}

	close(s.gate)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Capabilities did not return after gate opened")
	}
}

func TestPoolCapabilities(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, caps := p.Capabilities()
	if w == nil || caps == nil {
		t.Fatalf("Capabilities = %v, %v; want the fake session snapshot", w, caps)
	}
}

// nilCapabilitiesSession reproduces a session whose capability cache has not
// been populated yet.
type nilCapabilitiesSession struct {
	fakeSession
}

func (*nilCapabilitiesSession) Capabilities() *uno.Capabilities { return nil }

func TestPoolCapabilitiesNilSnapshot(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&nilCapabilitiesSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, caps := p.Capabilities()
	if w == nil {
		t.Fatal("Capabilities returned a nil worker")
	}

	if caps != nil {
		t.Fatalf("Capabilities snapshot = %v, want nil passthrough", caps)
	}
}

func TestPoolCapabilitiesNoAvailableWorker(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	w, caps := p.Capabilities()
	if w != nil || caps != nil {
		t.Fatalf("Capabilities after Close = %v, %v; want nil, nil", w, caps)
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

// barrierRefreshSession enters RefreshCapabilities and waits until the test
// releases it. If the pool refreshed workers serially, every round-trip except
// the first would wait forever for a gate the test cannot close yet.
type barrierRefreshSession struct {
	fakeSession

	refreshErr error
	entered    chan struct{}
	release    chan struct{}
	once       sync.Once
}

func (b *barrierRefreshSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return b.Capabilities(), b.refreshErr
}

func TestRefreshCapabilitiesRunsConcurrently(t *testing.T) {
	const n = 3

	var (
		errSecond = errors.New("refresh failed")
		sessions  = make([]Session, n)
		barriers  = make([]*barrierRefreshSession, n)
		endpoints = []string{"127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:3"}
	)

	for i := range sessions {
		b := &barrierRefreshSession{
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		if i == 1 {
			b.refreshErr = errSecond
		}

		barriers[i] = b
		sessions[i] = b
	}

	p, err := New(context.Background(), endpoints, WithDial(dialer(sessions...)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	done := make(chan error, 1)
	go func() { done <- p.RefreshCapabilities(context.Background()) }()

	// Every refresh must be in flight before any gate opens.
	for i, b := range barriers {
		select {
		case <-b.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("refresh %d did not start concurrently", i)
		}
	}

	for _, b := range barriers {
		close(b.release)
	}

	err = <-done
	if !errors.Is(err, errSecond) {
		t.Fatalf("RefreshCapabilities error = %v, want the joined refresh failure", err)
	}
}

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
	synctest.Test(t, func(t *testing.T) {
		d := &countingDial{}

		p, err := New(t.Context(), []string{"127.0.0.1:1"}, recycleOptions(d, 1, 0)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		p.Release(w)
		synctest.Wait()

		// One served task hits the threshold: the connection is rebuilt.
		if stats := p.Stats(); stats.Reconnects < 1 {
			t.Fatalf("reconnects = %d, want >= 1 after recycling", stats.Reconnects)
		}

		if d.count() < 2 {
			t.Fatalf("dial count = %d, want >= 2 after recycling", d.count())
		}

		if d.session(0).closed.Load() == 0 {
			t.Fatal("recycled connection was not closed")
		}

		// The rebuilt worker accepts work again and the task counter reset.
		w2, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire after recycle: %v", err)
		}

		if w2.tasks.Load() != 0 {
			t.Fatalf("task counter = %d, want 0 after rebuild", w2.tasks.Load())
		}

		p.Release(w2)
		synctest.Wait()

		if stats := p.Stats(); stats.Reconnects < 2 {
			t.Fatalf("reconnects = %d, want >= 2 after second recycle", stats.Reconnects)
		}
	})
}

func TestRecycleAfterLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &countingDial{}

		p, err := New(t.Context(), []string{"127.0.0.1:1"}, recycleOptions(d, 0, time.Millisecond)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		time.Sleep(time.Millisecond)
		p.Release(w)
		synctest.Wait()

		if stats := p.Stats(); stats.Reconnects < 1 {
			t.Fatalf("reconnects = %d, want >= 1 after lifetime recycling", stats.Reconnects)
		}

		if d.count() < 2 {
			t.Fatalf("dial count = %d, want >= 2 after lifetime recycling", d.count())
		}
	})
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

// closeErrorSession fails on Close so Pool.Close must report every failure.
type closeErrorSession struct {
	fakeSession

	err error
}

func (s *closeErrorSession) Close() error {
	_ = s.fakeSession.Close()
	return s.err
}

func TestNewDialsEndpointsConcurrently(t *testing.T) {
	entered := make(chan string, 2)
	gate := make(chan struct{})

	dial := func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
		entered <- endpoint

		<-gate
		return &fakeSession{}, nil
	}

	done := make(chan error, 1)

	go func() {
		p, err := New(context.Background(), []string{"127.0.0.1:2002", "127.0.0.1:2003"},
			WithDial(dial))
		if p != nil {
			_ = p.Close()
		}

		done <- err
	}()

	// A serial implementation would block in the first dial and never send
	// a second endpoint; the gate is always closed so neither side leaks.
	for range 2 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatal("dials were serialized")
		}
	}

	close(gate)

	if err := <-done; err != nil {
		t.Fatalf("New: %v", err)
	}
}

func TestNewAllOrNothingJoinsDialErrors(t *testing.T) {
	first := errors.New("first endpoint failed")
	second := errors.New("second endpoint failed")

	var (
		closedMu sync.Mutex
		closed   int
	)

	dial := func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
		if endpoint == "127.0.0.1:2002" {
			return &closeTrackingSession{closed: &closed, mu: &closedMu}, nil
		}

		if endpoint == "127.0.0.1:2003" {
			return nil, first
		}
		return nil, second
	}

	_, err := New(context.Background(),
		[]string{"127.0.0.1:2002", "127.0.0.1:2003", "127.0.0.1:2004"},
		WithDial(dial))
	if err == nil {
		t.Fatal("New accepted a partial startup")
	}

	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("New error = %v, want both dial failures", err)
	}

	closedMu.Lock()
	defer closedMu.Unlock()

	if closed != 1 {
		t.Fatalf("successful dials closed = %d, want 1", closed)
	}
}

type closeTrackingSession struct {
	fakeSession

	mu     *sync.Mutex
	closed *int
}

func (s *closeTrackingSession) Close() error {
	s.mu.Lock()
	(*s.closed)++
	s.mu.Unlock()
	return nil
}

func TestCloseJoinsSessionErrors(t *testing.T) {
	first := errors.New("first close failed")
	second := errors.New("second close failed")

	s1 := &closeErrorSession{err: first}
	s2 := &closeErrorSession{err: second}

	p, err := New(context.Background(), []string{"127.0.0.1:2002", "127.0.0.1:2003"},
		func(o *Config) {
			o.Dial = func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
				if endpoint == "127.0.0.1:2002" {
					return s1, nil
				}
				return s2, nil
			}
		})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := p.Close(); !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("Close error = %v, want both session failures", err)
	}

	// Repeated and concurrent Close calls must report the same failure without
	// closing a session twice.
	for range 3 {
		if err := p.Close(); !errors.Is(err, first) || !errors.Is(err, second) {
			t.Fatalf("repeated Close error = %v, want both session failures", err)
		}
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := p.Close(); !errors.Is(err, first) || !errors.Is(err, second) {
				t.Errorf("concurrent Close error = %v, want both session failures", err)
			}
		})
	}

	wg.Wait()

	if s1.closed.Load() != 1 || s2.closed.Load() != 1 {
		t.Fatalf("sessions closed = %d/%d, want 1/1", s1.closed.Load(), s2.closed.Load())
	}
}

func TestReconnectFirstDialIsImmediate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := &fakeSession{probeErr: errors.New("connection reset by peer")}
		// The replacement may implement Session with a different concrete type.
		fresh := &cancelWatchSession{onProbe: func(context.Context) error { return nil }}

		// The fixed reconnect loop dials immediately and only backs off between
		// retries: under synctest, reconnect must complete at t=0 without
		// advancing the virtual clock by initialInterval.
		const initialInterval = 5 * time.Second

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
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

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		start := time.Now()

		p.Drain(w)
		synctest.Wait()

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("first reconnect advanced clock by %v, want immediate dial", elapsed)
		}

		if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 1 {
			t.Fatalf("stats = %+v, want idle=1 reconnects=1", stats)
		}

		if w.State() != StateIdle {
			t.Fatalf("state = %v, want idle", w.State())
		}

		if w.Conn() != Session(fresh) {
			t.Fatal("worker still bound to the broken session")
		}
	})
}

func TestRSSRestartWaitsBeforeDialing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32

		ready := make(chan struct{})

		const probeTimeout = 10 * time.Millisecond

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, probeTimeout, 1),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 1, InitialInterval: probeTimeout,
				BackoffFactor: 1, MaxInterval: probeTimeout, TotalWindow: probeTimeout,
			}),
			WithDial(func(context.Context, string, *slog.Logger) (Session, error) {
				if dials.Add(1) > 1 {
					select {
					case <-ready:
					default:
						return nil, errors.New("replacement has not started")
					}
				}
				return &fakeSession{}, nil
			}),
			WithMemoryRecycle(func(sampleCtx context.Context, _ string) (func(context.Context) error, error) {
				return func(ctx context.Context) error {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-ready:
						if sampleCtx.Err() == nil {
							t.Error("RSS sampling context was not discarded before waiting for the restart")
						}
						return nil
					}
				}, nil
			}),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = p.Close() }()

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		p.Release(w)

		time.Sleep(time.Second)
		synctest.Wait()

		if stats := p.Stats(); stats.Reconnecting != 1 || dials.Load() != 1 {
			t.Fatalf("before replacement: dials=%d stats=%+v", dials.Load(), stats)
		}

		close(ready)
		synctest.Wait()

		if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 1 || dials.Load() != 2 {
			t.Fatalf("after replacement: dials=%d stats=%+v", dials.Load(), stats)
		}
	})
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
	synctest.Test(t, func(t *testing.T) {
		broken := &fakeSession{probeErr: errors.New("connection reset by peer")}
		fresh := &fakeSession{}

		// Gate the reconnect dial so it deterministically holds the worker in
		// Reconnecting while the Acquire assertion below runs. The first dial is
		// now immediate, so an interval-based delay cannot serve that purpose.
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

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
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

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		p.Drain(w)
		<-dialStarted

		if stats := p.Stats(); stats.Reconnecting != 1 {
			t.Fatalf("stats during reconnect = %+v, want reconnecting=1", stats)
		}

		// The drained worker must not be acquirable while reconnect runs.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()

		if _, err := p.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("acquire during reconnect = %v, want wait", err)
		}

		close(dialGate)
		synctest.Wait()

		if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 1 {
			t.Fatalf("stats after reconnect = %+v, want idle=1 reconnects=1", stats)
		}

		if w.State() != StateIdle {
			t.Fatalf("state = %v, want idle", w.State())
		}

		if w.Conn() != Session(fresh) {
			t.Fatal("worker still bound to the broken session")
		}

		if broken.closed.Load() == 0 {
			t.Fatal("broken session was not closed")
		}

		if _, err := p.Acquire(t.Context()); err != nil {
			t.Fatalf("Acquire after reconnect: %v", err)
		}
	})
}

func TestReconnectExhaustionRemovesWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := &fakeSession{probeErr: errors.New("dead")}
		extra1 := &fakeSession{probeErr: errors.New("dead")}
		extra2 := &fakeSession{probeErr: errors.New("dead")}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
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

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		p.Drain(w)
		synctest.Wait()

		// Attempt 1 ran immediately; advance past the 5ms backoff for attempt 2.
		time.Sleep(5 * time.Millisecond)
		synctest.Wait()

		if stats := p.Stats(); stats.Removed != 1 {
			t.Fatalf("stats after exhaustion = %+v, want removed=1", stats)
		}

		if _, err := p.Acquire(t.Context()); !errors.Is(err, ErrExhausted) || !errors.Is(err, extra2.probeErr) {
			t.Fatalf("Acquire after exhaustion = %v, want ErrExhausted and the final probe failure", err)
		}
	})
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

func TestReleaseRecycleConcurrentCloseDoesNotZombie(t *testing.T) {
	for range 20 {
		d := &countingDial{}

		p, err := New(context.Background(), []string{"127.0.0.1:1"}, recycleOptions(d, 1, 0)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		w, err := p.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}

		var wg sync.WaitGroup
		wg.Go(func() { p.Release(w) })
		wg.Go(func() { _ = p.Close() })
		wg.Wait()

		if w.State() != StateRemoved {
			t.Fatalf("worker state after concurrent Release/Close = %v, want removed", w.State())
		}
	}
}

func TestStartReconnectSingleflightAndAfterClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials      atomic.Int32
			dialStart  = make(chan struct{})
			dialGate   = make(chan struct{})
			startOnce  sync.Once
			initialSes = &fakeSession{}
		)

		dial := func(_ context.Context, _ string, _ *slog.Logger) (Session, error) {
			if dials.Add(1) == 2 {
				startOnce.Do(func() { close(dialStart) })
				<-dialGate
			}
			return initialSes, nil
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithDial(dial),
			WithHealthCheck(time.Hour, 50*time.Millisecond, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 1, InitialInterval: 5 * time.Millisecond,
				BackoffFactor: 1, MaxInterval: 5 * time.Millisecond, TotalWindow: time.Second,
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		w := p.workers[0]
		p.startReconnect(w, nil)

		<-dialStart
		// Repeated calls while StateReconnecting must not spawn another dial.
		p.startReconnect(w, nil)
		p.startReconnect(w, nil)

		if got := dials.Load(); got != 2 {
			t.Fatalf("dials = %d, want 2 (1 initial + 1 singleflight reconnect)", got)
		}

		close(dialGate)
		synctest.Wait()

		if w.State() != StateIdle {
			t.Fatalf("state after reconnect = %v, want idle", w.State())
		}

		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		// Calls after Close must keep StateRemoved and never dial again.
		p.startReconnect(w, nil)

		if w.State() != StateRemoved {
			t.Fatalf("state after Close = %v, want removed", w.State())
		}

		if got := dials.Load(); got != 2 {
			t.Fatalf("dials after Close = %d, want 2", got)
		}
	})
}

func TestProbeAndReconnectCancelOnPoolClose(t *testing.T) {
	var (
		probeStarted  = make(chan struct{})
		probeCanceled = make(chan struct{})
		dialStarted   = make(chan struct{})
		dialCanceled  = make(chan struct{})
		probeOnce     sync.Once
		dialOnce      sync.Once
	)

	p := &Pool{
		cfg: Config{
			HealthCheckTimeout:  time.Minute,
			HealthCheckFailures: 1,
			DialTimeout:         time.Minute,
			ReconnectPolicy: ReconnectPolicy{
				MaxAttempts: 1, InitialInterval: time.Millisecond,
				BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Minute,
			},
			Logger: discardLogger(),
			Dial: func(ctx context.Context, _ string, _ *slog.Logger) (Session, error) {
				dialOnce.Do(func() { close(dialStarted) })
				<-ctx.Done()
				close(dialCanceled)
				return nil, ctx.Err()
			},
		},
		change:      make(chan struct{}),
		drainNotify: make(chan struct{}, 1),
		healthStop:  make(chan struct{}),
		healthDone:  make(chan struct{}),
	}

	sess := &cancelWatchSession{
		onProbe: func(ctx context.Context) error {
			probeOnce.Do(func() { close(probeStarted) })
			<-ctx.Done()
			close(probeCanceled)
			return ctx.Err()
		},
	}

	w := &Worker{endpoint: "127.0.0.1:1", pool: p}
	w.conn.Store(new(Session(sess)))
	w.state.Store(int32(StateIdle))
	p.workers = []*Worker{w}
	p.idle = []*Worker{w}

	probeDone := make(chan struct{})

	go func() {
		p.probe(w)
		close(probeDone)
	}()

	<-probeStarted

	reconW := &Worker{endpoint: "127.0.0.1:2", pool: p}
	reconW.conn.Store(new(Session(&fakeSession{})))
	reconW.state.Store(int32(StateReconnecting))

	reconDone := make(chan struct{})

	go func() {
		p.reconnect(reconW, nil)
		close(reconDone)
	}()

	<-dialStarted

	// Closing healthStop must immediately cancel both in-flight probe and dial.
	close(p.healthStop)

	for _, ch := range []chan struct{}{probeCanceled, probeDone, dialCanceled, reconDone} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("probe or reconnect did not cancel promptly on healthStop close")
		}
	}
}

type cancelWatchSession struct {
	fakeSession

	onProbe func(context.Context) error
}

func (c *cancelWatchSession) Probe(ctx context.Context) error {
	return c.onProbe(ctx)
}

func TestNextIntervalOverflow(t *testing.T) {
	policy := ReconnectPolicy{
		BackoffFactor: 1e15,
		MaxInterval:   5 * time.Second,
	}

	if got := nextInterval(time.Hour, policy); got != policy.MaxInterval {
		t.Fatalf("nextInterval overflow = %v, want %v", got, policy.MaxInterval)
	}
}

// FR-09 / AC-015: the first dial is immediate, then InitialInterval,
// then the multiplied delay. Waiting callers keep the last failure.
func TestReconnectBackoffSequence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()

		var attempts []time.Duration

		cause := errors.New("unreachable")
		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			attempts = append(attempts, time.Since(start))
			if len(attempts) == 1 {
				return &fakeSession{probeErr: errors.New("broken")}, nil
			}
			return nil, cause
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"}, WithDial(dial), WithLogger(discardLogger()),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 3, InitialInterval: time.Second, BackoffFactor: 2,
				MaxInterval: time.Minute, TotalWindow: time.Minute,
			}))
		if err != nil {
			t.Fatal(err)
		}

		defer func() { _ = p.Close() }()

		w, err := p.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		p.Drain(w)

		_, err = p.Acquire(t.Context())
		if !errors.Is(err, ErrExhausted) || !errors.Is(err, cause) {
			t.Errorf("Acquire = %v, want exhausted with dial cause", err)
		}

		if want := []time.Duration{0, 0, time.Second, 3 * time.Second}; !slices.Equal(attempts, want) {
			t.Fatalf("initial dial and reconnects at %v, want %v", attempts, want)
		}
	})
}

func TestReconnectTotalWindowBoundsIO(t *testing.T) {
	for _, stage := range []string{"dial", "probe"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const window = 150 * time.Millisecond

				fresh := &cancelWatchSession{onProbe: func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}}
				dials := 0
				dial := func(ctx context.Context, endpoint string, logger *slog.Logger) (Session, error) {
					dials++
					if dials == 1 {
						return &fakeSession{probeErr: errors.New("broken")}, nil
					}

					if stage == "dial" {
						return blackHoleDial(ctx, endpoint, logger)
					}
					return fresh, nil
				}
				policy := DefaultReconnectPolicy
				policy.TotalWindow = window

				p, err := New(t.Context(), []string{"127.0.0.1:1"}, WithDial(dial),
					WithLogger(discardLogger()), WithReconnectPolicy(policy))
				if err != nil {
					t.Fatal(err)
				}

				defer func() { _ = p.Close() }()

				w, err := p.Acquire(t.Context())
				if err != nil {
					t.Fatal(err)
				}

				start := time.Now()

				p.Drain(w)

				_, err = p.Acquire(t.Context())
				if !errors.Is(err, ErrExhausted) || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("Acquire = %v, want exhausted with deadline cause", err)
				}

				if elapsed := time.Since(start); elapsed != window || dials != 2 {
					t.Errorf("%d dials in %s, want startup and one reconnect in %s", dials, elapsed, window)
				}

				if stage == "probe" && fresh.closed.Load() != 1 {
					t.Error("failed probe did not release its session exactly once")
				}
			})
		})
	}
}

func TestReconnectTotalWindowClampsSleep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			if dials.Add(1) == 1 {
				return &fakeSession{probeErr: errors.New("broken")}, nil
			}
			return nil, errors.New("dial failed")
		}

		p, err := New(context.Background(), []string{"127.0.0.1:1"},
			WithDial(dial),
			WithHealthCheck(time.Hour, 50*time.Millisecond, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts:     5,
				InitialInterval: 10 * time.Second,
				BackoffFactor:   1,
				MaxInterval:     10 * time.Second,
				TotalWindow:     150 * time.Millisecond,
			}),
			WithLogger(discardLogger()),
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
		synctest.Wait()

		// Advance past TotalWindow (150ms): backoff sleep must clamp to 150ms
		// rather than sleeping the full 10s InitialInterval.
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()

		if w.State() != StateRemoved {
			t.Fatalf("state after TotalWindow = %v, want removed", w.State())
		}

		if got := dials.Load(); got != 2 {
			t.Fatalf("dials = %d, want 2 (1 initial + 1 immediate retry before window expired)", got)
		}
	})
}

func TestDrainWakesHealthLoopImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := &fakeSession{probeErr: errors.New("broken")}
		fresh := &fakeSession{}

		p, err := New(context.Background(), []string{"127.0.0.1:1"},
			WithDial(dialer(broken, fresh)),
			WithHealthCheck(time.Hour, 50*time.Millisecond, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts:     1,
				InitialInterval: 5 * time.Millisecond,
				BackoffFactor:   1,
				MaxInterval:     5 * time.Millisecond,
				TotalWindow:     time.Second,
			}),
			WithLogger(discardLogger()),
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
		synctest.Wait()

		if stats := p.Stats(); stats.Idle != 1 || stats.Reconnects != 1 {
			t.Fatalf("stats after Drain = %+v, want Idle=1 Reconnects=1 without waiting HealthCheckInterval", stats)
		}
	})
}

func TestReconnectProcessReadyWaitsBeforeBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials      atomic.Int32
			hookCalls  atomic.Int32
			hookDoneAt time.Time
			offsetsMu  sync.Mutex
			offsets    []time.Duration
		)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			n := dials.Add(1)
			if n == 1 {
				return &fakeSession{}, nil
			}

			offsetsMu.Lock()

			offsets = append(offsets, time.Since(hookDoneAt))

			offsetsMu.Unlock()

			if n < 4 {
				return nil, errors.New("replacement not accepting connections yet")
			}

			return &fakeSession{}, nil
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 3, InitialInterval: 200 * time.Millisecond,
				BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 2 * time.Second,
			}),
			WithDial(dial),
			WithLogger(discardLogger()),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				// Exceed TotalWindow on purpose on the initial gate only: the
				// first pre-dial wait must not burn the window, while later
				// in-loop re-checks return immediately here (process alive).
				if hookCalls.Add(1) == 1 {
					time.Sleep(5 * time.Second)

					if err := checkProcessReadyContext(t, ctx, addr); err != nil {
						return err
					}

					hookDoneAt = time.Now()
				}

				return nil
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w := p.workers[0]
		p.startReconnect(w, nil)
		synctest.Wait()

		if hookCalls.Load() != 1 {
			t.Fatalf("ProcessReady calls = %d after synctest.Wait, want 1", hookCalls.Load())
		}

		if w.State() != StateReconnecting {
			t.Fatalf("state while ProcessReady is waiting = %v, want StateReconnecting", w.State())
		}

		time.Sleep(6 * time.Second)
		synctest.Wait()

		stats := p.Stats()
		if w.State() != StateIdle || stats.Reconnects != 1 || stats.Removed != 0 {
			t.Fatalf("after recovery: state=%v stats=%+v, want Idle, Reconnects=1, Removed=0", w.State(), stats)
		}

		want := []time.Duration{0, 200 * time.Millisecond, 600 * time.Millisecond}

		offsetsMu.Lock()
		got := slices.Clone(offsets)
		offsetsMu.Unlock()

		if !slices.Equal(got, want) {
			t.Fatalf("reconnect dial offsets relative to gate completion = %v, want %v", got, want)
		}

		// One initial gate plus one re-check before each of the 2 subsequent dials.
		if calls := hookCalls.Load(); calls != 3 {
			t.Fatalf("ProcessReady calls after 3 dials = %d, want 3", calls)
		}
	})
}

func TestReconnectProcessReadyRecheckRecoversAfterSecondCrash(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			alive     atomic.Bool
			dials     atomic.Int32
			hookCalls atomic.Int32
		)

		alive.Store(true)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			n := dials.Add(1)
			if n == 1 {
				return &fakeSession{}, nil
			}

			if n == 2 {
				// Process passed the initial gate, then crashed again. Standalone
				// supervision needs RestartBackoff plus startup (~5s) before it
				// listens again, longer than a 0/200/600ms dial burst.
				alive.Store(false)

				go func() {
					time.Sleep(5 * time.Second)
					alive.Store(true)
				}()
			}

			if !alive.Load() {
				return nil, errors.New("connection refused")
			}

			return &fakeSession{}, nil
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 3, InitialInterval: 200 * time.Millisecond,
				BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 30 * time.Second,
			}),
			WithDial(dial),
			WithLogger(discardLogger()),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				hookCalls.Add(1)

				for !alive.Load() {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(50 * time.Millisecond):
					}
				}

				return nil
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w := p.workers[0]
		p.startReconnect(w, nil)

		// Without the in-loop re-check, all 3 attempts would fail at 0/200/600ms
		// (virtual) and remove the worker long before supervision restarts the
		// process at 5s.
		time.Sleep(6 * time.Second)
		synctest.Wait()

		stats := p.Stats()
		if w.State() != StateIdle || stats.Reconnects != 1 || stats.Removed != 0 {
			t.Fatalf("after second-crash recovery: state=%v stats=%+v, want Idle, Reconnects=1, Removed=0", w.State(), stats)
		}

		if got := dials.Load(); got != 3 {
			t.Fatalf("total dials = %d (1 initial + 2 reconnect), want 3", got)
		}

		if got := hookCalls.Load(); got != 2 {
			t.Fatalf("ProcessReady calls = %d (initial + 1 re-check), want 2", got)
		}
	})
}

func TestReconnectProcessReadyRecheckSupervisionStopRemovesWithoutMoreDials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials          atomic.Int32
			reconnectDials atomic.Int32
			hookCalls      atomic.Int32
		)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			if dials.Add(1) == 1 {
				return &fakeSession{}, nil
			}

			reconnectDials.Add(1)
			return nil, errors.New("connection refused")
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithDial(dial),
			WithLogger(discardLogger()),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				if hookCalls.Add(1) == 1 {
					return nil
				}

				return errors.New("supervision stopped")
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w := p.workers[0]
		p.startReconnect(w, nil)
		time.Sleep(time.Second)
		synctest.Wait()

		if w.State() != StateRemoved {
			t.Fatalf("worker state = %v, want StateRemoved after re-check supervision stop", w.State())
		}

		if got := reconnectDials.Load(); got != 1 {
			t.Fatalf("reconnect dials = %d, want 1 (stopped after first failed dial + failed re-check)", got)
		}

		if got := hookCalls.Load(); got != 2 {
			t.Fatalf("ProcessReady calls = %d, want 2", got)
		}
	})
}

func TestReconnectProcessReadyErrorRemovesWithoutDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials          atomic.Int32
			reconnectDials atomic.Int32
		)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			if dials.Add(1) == 1 {
				return &fakeSession{}, nil
			}

			reconnectDials.Add(1)
			return &fakeSession{}, nil
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithDial(dial),
			WithLogger(discardLogger()),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				return errors.New("supervision stopped")
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w := p.workers[0]
		p.startReconnect(w, nil)
		synctest.Wait()

		if w.State() != StateRemoved {
			t.Fatalf("worker state = %v, want StateRemoved after ProcessReady error", w.State())
		}

		if got := reconnectDials.Load(); got != 0 {
			t.Fatalf("reconnect dial count = %d, want 0 when ProcessReady fails", got)
		}

		if stats := p.Stats(); stats.Reconnects != 0 {
			t.Fatalf("stats.Reconnects = %d, want 0", stats.Reconnects)
		}
	})
}

func TestReconnectProcessReadyRecheckPoolCloseCancelsWithoutFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials     atomic.Int32
			hookCalls atomic.Int32
		)

		recheckStarted := make(chan struct{})
		records := make(chan slog.Record, 16)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			if dials.Add(1) == 1 {
				return &fakeSession{}, nil
			}

			return nil, errors.New("connection refused")
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithDial(dial),
			WithLogger(slog.New(poolRecordHandler{records: records})),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				if hookCalls.Add(1) == 1 {
					return nil
				}

				close(recheckStarted)
				<-ctx.Done()

				return ctx.Err()
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		w := p.workers[0]
		p.startReconnect(w, nil)

		select {
		case <-recheckStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("in-loop ProcessReady re-check did not start")
		}

		start := time.Now()

		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("Close took virtual %v, want 0", elapsed)
		}

		synctest.Wait()

		for {
			select {
			case rec := <-records:
				if rec.Level >= slog.LevelError && rec.Message == "pool: worker removed after recovery failure" {
					t.Fatalf("unexpected failure log on Pool.Close during re-check: %q", rec.Message)
				}
			default:
				return
			}
		}
	})
}

func TestReconnectProcessReadyRecheckKeepsTotalWindowBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			dials          atomic.Int32
			reconnectDials atomic.Int32
			hookCalls      atomic.Int32
		)

		dial := func(context.Context, string, *slog.Logger) (Session, error) {
			if dials.Add(1) == 1 {
				return &fakeSession{}, nil
			}

			reconnectDials.Add(1)
			return nil, errors.New("connection refused")
		}

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithReconnectPolicy(ReconnectPolicy{
				MaxAttempts: 5, InitialInterval: 200 * time.Millisecond,
				BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 2 * time.Second,
			}),
			WithDial(dial),
			WithLogger(discardLogger()),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				if hookCalls.Add(1) == 1 {
					return nil
				}

				// Uses the outer ctx (not window), so it may outlive the remaining
				// TotalWindow, but the loop must then stop without another dial.
				time.Sleep(5 * time.Second)

				return checkProcessReadyContext(t, ctx, addr)
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = p.Close() }()

		w := p.workers[0]
		p.startReconnect(w, nil)
		time.Sleep(6 * time.Second)
		synctest.Wait()

		if w.State() != StateRemoved {
			t.Fatalf("worker state = %v, want StateRemoved after re-check consumed TotalWindow", w.State())
		}

		if got := reconnectDials.Load(); got != 1 {
			t.Fatalf("reconnect dials = %d, want 1 (no dial after TotalWindow expired)", got)
		}

		if got := hookCalls.Load(); got != 2 {
			t.Fatalf("ProcessReady calls = %d, want 2", got)
		}

		p.mu.Lock()
		lastErr := p.lastErr
		p.mu.Unlock()

		if !errors.Is(lastErr, context.DeadlineExceeded) {
			t.Fatalf("p.lastErr = %v, want wrapping context.DeadlineExceeded", lastErr)
		}
	})
}

func TestReconnectProcessReadyPoolCloseCancelsWithoutFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		records := make(chan slog.Record, 16)

		p, err := New(t.Context(), []string{"127.0.0.1:1"},
			WithHealthCheck(time.Hour, time.Second, 3),
			WithDial(dialer(&fakeSession{})),
			WithLogger(slog.New(poolRecordHandler{records: records})),
			WithProcessReady(func(ctx context.Context, addr string) error {
				if err := checkProcessReadyContext(t, ctx, addr); err != nil {
					return err
				}

				close(started)
				<-ctx.Done()

				return ctx.Err()
			}),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		w := p.workers[0]
		p.startReconnect(w, nil)

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("ProcessReady hook did not start")
		}

		start := time.Now()

		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("Close took virtual %v, want 0", elapsed)
		}

		synctest.Wait()

		for {
			select {
			case rec := <-records:
				if rec.Level >= slog.LevelError && rec.Message == "pool: worker removed after recovery failure" {
					t.Fatalf("unexpected failure log on Pool.Close cancellation: %q", rec.Message)
				}
			default:
				return
			}
		}
	})
}

func TestReconnectProcessReadySkippedWhenRestartSet(t *testing.T) {
	t.Run("restart success skips ProcessReady", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var hookCalls atomic.Int32

			p, err := New(t.Context(), []string{"127.0.0.1:1"},
				WithHealthCheck(time.Hour, time.Second, 3),
				WithDial(dialer(&fakeSession{}, &fakeSession{})),
				WithLogger(discardLogger()),
				WithProcessReady(func(context.Context, string) error {
					hookCalls.Add(1)
					return nil
				}),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			defer func() { _ = p.Close() }()

			w := p.workers[0]
			p.startReconnect(w, func(context.Context) error { return nil })
			synctest.Wait()

			if hookCalls.Load() != 0 {
				t.Fatalf("ProcessReady called %d times with non-nil restart, want 0", hookCalls.Load())
			}

			if w.State() != StateIdle || p.Stats().Reconnects != 1 {
				t.Fatalf("state=%v stats=%+v, want StateIdle and Reconnects=1", w.State(), p.Stats())
			}
		})
	})

	t.Run("restart failure skips ProcessReady and removes worker", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var hookCalls atomic.Int32

			p, err := New(t.Context(), []string{"127.0.0.1:1"},
				WithHealthCheck(time.Hour, time.Second, 3),
				WithDial(dialer(&fakeSession{}, &fakeSession{})),
				WithLogger(discardLogger()),
				WithProcessReady(func(context.Context, string) error {
					hookCalls.Add(1)
					return nil
				}),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			defer func() { _ = p.Close() }()

			w := p.workers[0]
			p.startReconnect(w, func(context.Context) error { return errors.New("planned restart failed") })
			synctest.Wait()

			if hookCalls.Load() != 0 {
				t.Fatalf("ProcessReady called %d times after failed restart, want 0", hookCalls.Load())
			}

			if w.State() != StateRemoved || p.Stats().Reconnects != 0 {
				t.Fatalf("state=%v stats=%+v, want StateRemoved and Reconnects=0", w.State(), p.Stats())
			}
		})
	})

	t.Run("nil ProcessReady with nil restart reconnects directly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p, err := New(t.Context(), []string{"127.0.0.1:1"},
				WithHealthCheck(time.Hour, time.Second, 3),
				WithDial(dialer(&fakeSession{}, &fakeSession{})),
				WithLogger(discardLogger()),
				WithProcessReady(nil),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			defer func() { _ = p.Close() }()

			w := p.workers[0]
			p.startReconnect(w, nil)
			synctest.Wait()

			if w.State() != StateIdle || p.Stats().Reconnects != 1 {
				t.Fatalf("state=%v stats=%+v, want StateIdle and Reconnects=1 with nil gate", w.State(), p.Stats())
			}
		})
	})
}

// checkProcessReadyContext asserts that ProcessReady is invoked with the outer
// pool lifetime ctx (no deadline, not canceled) and the worker endpoint. It
// returns ctx.Err() when canceled so hooks honor cancellation.
func checkProcessReadyContext(t *testing.T, ctx context.Context, addr string) error {
	t.Helper()

	if err := ctx.Err(); err != nil {
		t.Errorf("ProcessReady ctx already ended when the hook ran: %v", err)
		return err
	}

	if _, ok := ctx.Deadline(); ok {
		t.Error("ProcessReady ctx has a deadline, want the outer pool lifetime ctx without one")
	}

	if addr != "127.0.0.1:1" {
		t.Errorf("ProcessReady addr = %q, want the worker endpoint 127.0.0.1:1", addr)
	}

	return nil
}

// blackHoleDial blocks until the dial context expires, simulating an endpoint
// that accepts TCP but never answers the URP handshake.
func blackHoleDial(ctx context.Context, _ string, _ *slog.Logger) (Session, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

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

// poolRecordHandler forwards slog records to a buffered channel.
type poolRecordHandler struct {
	records chan slog.Record
}

func (h poolRecordHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h poolRecordHandler) Handle(_ context.Context, r slog.Record) error { //nolint:gocritic // hugeParam: slog.Handler mandates slog.Record by value.
	select {
	case h.records <- r.Clone():
	default:
	}
	return nil
}

func (h poolRecordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h poolRecordHandler) WithGroup(string) slog.Handler { return h }
