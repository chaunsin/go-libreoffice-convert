// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package worker schedules conversion work across one Worker per LibreOffice
// endpoint: acquisition, periodic health arbitration, failure isolation and
// configurable reconnection (FR-08 / FR-09). It contains no protocol codecs
// and no conversion business logic.
package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// Sentinel errors reported by Pool operations. The engine package maps them
// onto its public error contract; callers should use errors.Is.
var (
	// ErrClosed reports that the pool is closed and accepts no new work.
	ErrClosed = errors.New("pool: closed")
	// ErrExhausted reports that no worker can ever serve again (every worker
	// reached the removed state and no reconnection is in flight).
	ErrExhausted = errors.New("pool: no usable worker")
)

// Stats is a point-in-time observability snapshot of the pool.
type Stats struct {
	Idle, Busy, Unhealthy, Reconnecting, Removed int
	// Reconnects counts successful reconnections since pool creation.
	Reconnects int
	// LastError is the most recent dial/discovery/probe failure observed by
	// the health machinery, for diagnostics only.
	LastError error
}

// WorkerStat is one worker's point-in-time detail for observability. It is a
// snapshot; callers must not treat repeated reads as a consistent view.
type WorkerStat struct {
	Endpoint    string
	State       State
	Tasks       int64 // tasks served since the last connect (recycling counter)
	ConnectedAt time.Time
}

// Pool owns a fixed set of workers, one per endpoint, and the health/reconnect
// machinery arbitrating their availability.
type Pool struct {
	cfg Config

	mu      sync.Mutex
	workers []*Worker
	idle    []*Worker // FIFO of leaseable workers, excluding those awaiting RSS checks
	closed  bool
	// change is closed and replaced on every state transition, waking waiters.
	change chan struct{}

	reconnects  atomic.Int64
	lastErr     error // guarded by mu, published with the final removal
	closeOnce   sync.Once
	closeErr    error // set inside closeOnce, safe to read after Do returns
	drainNotify chan struct{}
	healthStop  chan struct{}
	healthDone  chan struct{}
}

// New dials every endpoint concurrently, builds the initial capability
// snapshot (AC-023: discovery failure is a hard error) and starts the health
// checker. Startup is all-or-nothing: the pool is usable only when every
// configured endpoint connects, so a conversion never runs against an
// unexpected subset of workers. Concurrent dialing bounds startup to one
// DialTimeout rather than N sequential timeouts.
func New(ctx context.Context, endpoints []string, opts ...Option) (*Pool, error) {
	endpoints, err := ValidateEndpoints(endpoints)
	if err != nil {
		return nil, err
	}

	cfg := defaultConfig()
	for _, opt := range opts {
		opt(&cfg)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	type dialResult struct {
		conn Session
		err  error
	}

	var (
		wg      sync.WaitGroup
		results = make([]dialResult, len(endpoints))
		p       = &Pool{
			cfg:         cfg,
			change:      make(chan struct{}),
			drainNotify: make(chan struct{}, 1),
			healthStop:  make(chan struct{}),
			healthDone:  make(chan struct{}),
		}
	)

	for i, endpoint := range endpoints {
		wg.Go(func() {
			results[i].conn, results[i].err = p.dialOnce(ctx, endpoint)
		})
	}

	wg.Wait()

	var errs []error

	for _, r := range results {
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}

	if len(errs) > 0 {
		// No pool is published, so every successful dial must be torn down.
		for _, r := range results {
			if r.conn != nil {
				_ = r.conn.Close()
			}
		}
		return nil, errors.Join(errs...)
	}

	// Commit workers in endpoint order, independent of dial completion order.
	for i, endpoint := range endpoints {
		w := &Worker{endpoint: endpoint, pool: p}
		w.conn.Store(new(results[i].conn))
		w.state.Store(int32(StateIdle))
		w.connected.Store(time.Now().UnixNano())

		p.workers = append(p.workers, w)
		p.idle = append(p.idle, w)
	}

	go p.healthLoop()

	return p, nil
}

// Acquire leases a healthy worker. It blocks while workers are busy or being
// arbitrated, fails fast with ErrExhausted when no worker can come back, and
// unblocks with ErrClosed when the pool closes. ctx bounds the wait; its
// expiration is returned so callers can classify (FR-09 waiting-task outcomes).
func (p *Pool) Acquire(ctx context.Context) (*Worker, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, ErrClosed
		}

		if w := p.leaseIdle(""); w != nil {
			p.mu.Unlock()
			return w, nil
		}

		prospects := slices.ContainsFunc(p.workers, func(w *Worker) bool {
			return w.State() != StateRemoved
		})

		if !prospects {
			cause := p.lastErr
			p.mu.Unlock()
			return nil, errors.Join(ErrExhausted, cause)
		}

		ch := p.change
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

// TryAcquire leases an already idle worker other than the excluded endpoint.
// Task replay never waits for a worker reconnect or requeues for admission.
func (p *Pool) TryAcquire(exclude string) *Worker {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil
	}
	return p.leaseIdle(exclude)
}

// Release returns a busy worker to the idle set. It is a no-op for workers
// that are no longer busy (defensive against double release). A worker that
// reached a recycling threshold is rebuilt through the reconnect path instead
// of returning to idle (design.md §19).
func (p *Pool) Release(w *Worker) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if w.State() != StateBusy {
		return
	}

	w.tasks.Add(1)

	if p.cfg.RecycleProcess == nil && p.shouldRecycle(w) {
		p.startReconnectLocked(w, nil)
		return
	}

	w.state.Store(int32(StateIdle))
	w.failures.Store(0)

	if p.cfg.RecycleProcess != nil {
		// The health loop checks RSS and the other recycling thresholds
		// before returning this worker to the lease queue.
		select {
		case p.drainNotify <- struct{}{}:
		default:
		}
	} else {
		p.idle = append(p.idle, w)
	}

	p.signalChange()
}

// Drain marks a busy or idle worker unhealthy and lets the health checker
// arbitrate whether it recovers. Per FR-08, callers route only non-reusable
// failures (protocol, connection, timeout, cleanup) here; reusable request
// failures go back through Release.
func (p *Pool) Drain(w *Worker) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if s := w.State(); s != StateBusy && s != StateIdle {
		return
	}

	w.state.Store(int32(StateUnhealthy))
	w.failures.Store(0)
	p.removeIdle(w)
	p.signalChange()

	select {
	case p.drainNotify <- struct{}{}:
	default:
	}
}

// Capabilities returns the first idle or busy worker together with its cached
// capability snapshot, or (nil, nil) when no worker is in idle or busy state.
// The worker is not leased by this call and may be busy; its snapshot may be
// nil before capabilities have been loaded. The worker identity matters to
// callers that surface the endpoint and connection time alongside the
// snapshot (FR-14).
func (p *Pool) Capabilities() (*Worker, *uno.Capabilities) {
	p.mu.Lock()

	var found *Worker

	for _, w := range p.workers {
		if w.State() == StateIdle || w.State() == StateBusy {
			found = w
			break
		}
	}
	p.mu.Unlock()

	if found == nil {
		return nil, nil
	}
	// Call outside p.mu, as RefreshCapabilities does, so a slow session
	// cannot stall Acquire/Release/Drain/Stats behind the pool lock.
	return found, found.Conn().Capabilities()
}

// RefreshCapabilities rebuilds the snapshot on every non-removed worker
// concurrently and joins every failure (FR-14 explicit refresh trigger). The
// worker set is snapshotted under the lock, then refreshed outside it so a slow
// UNO round-trip never blocks Acquire/Release/Drain/Stats (M3). Each goroutine
// writes its own errors slot, so aggregation stays race-free and deterministic
// in endpoint order; N workers now cost one round-trip instead of N (C9).
func (p *Pool) RefreshCapabilities(ctx context.Context) error {
	p.mu.Lock()

	workers := make([]*Worker, 0, len(p.workers))
	for _, w := range p.workers {
		if w.State() != StateRemoved {
			workers = append(workers, w)
		}
	}
	p.mu.Unlock()

	errs := make([]error, len(workers))

	var wg sync.WaitGroup

	for i, w := range workers {
		wg.Go(func() {
			if _, err := w.Conn().RefreshCapabilities(ctx); err != nil {
				errs[i] = fmt.Errorf("pool: refresh %s: %w", w.endpoint, err)
			}
		})
	}

	wg.Wait()
	return errors.Join(errs...)
}

// WorkerStats returns a point-in-time detail per worker. It takes the pool
// lock only to copy the worker set, then reads atomic fields, so a slow reader
// cannot stall Acquire/Release. The order follows endpoint order.
func (p *Pool) WorkerStats() []WorkerStat {
	p.mu.Lock()
	workers := slices.Clone(p.workers)
	p.mu.Unlock()

	out := make([]WorkerStat, 0, len(workers))
	for _, w := range workers {
		out = append(out, WorkerStat{
			Endpoint:    w.endpoint,
			State:       w.State(),
			Tasks:       w.tasks.Load(),
			ConnectedAt: w.ConnectedAt(),
		})
	}
	return out
}

// Stats returns the observability snapshot.
func (p *Pool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()

	var s Stats

	for _, w := range p.workers {
		switch w.State() {
		case StateIdle:
			s.Idle++
		case StateBusy:
			s.Busy++
		case StateUnhealthy:
			s.Unhealthy++
		case StateReconnecting:
			s.Reconnecting++
		case StateRemoved:
			s.Removed++
		}
	}

	s.Reconnects = int(p.reconnects.Load())
	s.LastError = p.lastErr
	return s
}

// Close stops the health checker and closes every session. It is idempotent;
// blocked acquirers wake with ErrClosed. Sessions are closed outside p.mu so a
// slow Close never stalls Acquire/Release/Stats behind the pool lock.
func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		close(p.healthStop)

		p.mu.Lock()

		p.closed = true

		workers := p.workers
		for _, w := range workers {
			w.state.Store(int32(StateRemoved))
		}

		p.idle = nil
		p.signalChange()
		p.mu.Unlock()

		var errs []error

		for _, w := range workers {
			if e := w.Conn().Close(); e != nil {
				errs = append(errs, e)
			}
		}

		p.closeErr = errors.Join(errs...)
		<-p.healthDone
	})
	return p.closeErr
}

// leaseIdle preserves the FIFO order of the remaining workers. Hold p.mu.
func (p *Pool) leaseIdle(exclude string) *Worker {
	index := slices.IndexFunc(p.idle, func(w *Worker) bool {
		return w.State() == StateIdle && w.Endpoint() != exclude
	})
	if index < 0 {
		return nil
	}

	w := p.idle[index]
	p.idle = slices.Delete(p.idle, index, index+1)

	w.state.Store(int32(StateBusy))
	return w
}

// shouldRecycle reports whether w hit a recycling threshold. It must be called
// with p.mu held.
func (p *Pool) shouldRecycle(w *Worker) bool {
	if p.cfg.MaxTasksPerWorker > 0 && w.tasks.Load() >= int64(p.cfg.MaxTasksPerWorker) {
		return true
	}

	if p.cfg.MaxWorkerLifetime > 0 && time.Since(w.ConnectedAt()) >= p.cfg.MaxWorkerLifetime {
		return true
	}
	return false
}

// signalChange must be called with p.mu held.
func (p *Pool) signalChange() {
	close(p.change)
	p.change = make(chan struct{})
}

// removeIdle drops w from the idle list. It must be called with p.mu held.
func (p *Pool) removeIdle(w *Worker) {
	if i := slices.Index(p.idle, w); i >= 0 {
		p.idle = slices.Delete(p.idle, i, i+1)
	}
}

// healthLoop periodically arbitrates drained workers and probes idle ones
// (A9 defaults: period 10s, single probe timeout 5s, three consecutive
// failures, configurable via Config.HealthCheck*).
func (p *Pool) healthLoop() {
	defer close(p.healthDone)

	ticker := time.NewTicker(p.cfg.HealthCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.healthStop:
			return
		case <-p.drainNotify:
		case <-ticker.C:
		}

		// Re-check healthStop before arbitrating in case select picked a
		// concurrent tick or drain signal alongside shutdown.
		select {
		case <-p.healthStop:
			return
		default:
		}

		p.arbitrate()
	}
}

// arbitrate probes every worker whose state allows health decisions.
func (p *Pool) arbitrate() {
	p.mu.Lock()
	workers := slices.Clone(p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		select {
		case <-p.healthStop:
			return
		default:
		}

		switch w.State() {
		case StateIdle, StateUnhealthy:
			// A drained worker gets one immediate chance to come back alive;
			// only a failing probe escalates to reconnection.
			p.probe(w)
		default:
			// Busy: the task in flight decides via Release/Drain.
			// Reconnecting/Removed: the reconnect loop owns the state.
		}
	}
}

// probe runs one cleanliness check and routes the worker accordingly.
func (p *Pool) probe(w *Worker) {
	if p.cfg.RecycleProcess != nil {
		sampleCtx, cancelSample := context.WithTimeout(p.stopContext(), p.cfg.HealthCheckTimeout)
		handled := p.checkProcessMemory(sampleCtx, w)

		cancelSample()

		if handled {
			return
		}
	}

	ctx, cancel := context.WithTimeout(p.stopContext(), p.cfg.HealthCheckTimeout)
	defer cancel()

	err := w.Conn().Probe(ctx)
	if err != nil {
		err = fmt.Errorf("pool: probe %s: %w", w.endpoint, err)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := w.State()
	if state != StateIdle && state != StateUnhealthy {
		return
	}

	// A failed probe confirms a fault reported by Drain immediately. Idle
	// workers require consecutive failures even when reserved for RSS sampling.
	if err == nil {
		w.failures.Store(0)
	} else {
		p.lastErr = err
		if state == StateUnhealthy || w.failures.Add(1) >= int32(p.cfg.HealthCheckFailures) {
			p.startReconnectLocked(w, nil)
			return
		}
	}

	if p.cfg.RecycleProcess != nil && p.shouldRecycle(w) {
		p.startReconnectLocked(w, nil)
		return
	}

	if state == StateUnhealthy || p.cfg.RecycleProcess != nil {
		w.state.Store(int32(StateIdle))
		p.idle = append(p.idle, w)
		p.signalChange()
	}
}

// checkProcessMemory reserves a probeable worker (Idle or Unhealthy) and asks
// RecycleProcess whether it needs a restart. It reports whether this probe is
// already handled: true means the worker was outside Idle/Unhealthy (skipped
// here) or a restart was started; false means the worker was probeable and no
// restart was requested, so probe should continue with its normal check.
// RecycleProcess errors (restart == nil) intentionally degrade best-effort (5.3):
// non-canceled errors log a WARN and no restart is triggered, so probe continues
// with the normal UNO session check rather than failing worker health.
func (p *Pool) checkProcessMemory(ctx context.Context, w *Worker) bool {
	p.mu.Lock()
	if state := w.State(); state != StateIdle && state != StateUnhealthy {
		p.mu.Unlock()
		return true
	}
	// Reserve the worker through the probe without changing its health state.
	p.removeIdle(w)
	p.mu.Unlock()

	restart, err := p.cfg.RecycleProcess(ctx, w.endpoint)
	if err != nil && ctx.Err() == nil && p.cfg.Logger != nil {
		p.cfg.Logger.WarnContext(ctx, "worker memory check failed", "endpoint", w.endpoint, "error", err)
	}

	if restart == nil {
		return false
	}

	p.startReconnect(w, restart)
	return true
}

// startReconnect launches the reconnect singleflight for w when none is running.
func (p *Pool) startReconnect(w *Worker, restart func(context.Context) error) {
	p.mu.Lock()
	p.startReconnectLocked(w, restart)
	p.mu.Unlock()
}

// startReconnectLocked transitions w into StateReconnecting and spawns the
// singleflight reconnect goroutine. It must be called with p.mu held.
func (p *Pool) startReconnectLocked(w *Worker, restart func(context.Context) error) {
	s := w.State()
	if p.closed || s == StateRemoved || s == StateReconnecting {
		return
	}

	w.state.Store(int32(StateReconnecting))
	w.failures.Store(0)
	p.removeIdle(w)
	p.signalChange()

	go p.reconnect(w, restart)
}

// reconnect rebuilds a drained worker's connection under the configured
// policy (A7). It runs at most once per worker at a time (singleflight).
func (p *Pool) reconnect(w *Worker, restart func(context.Context) error) {
	ctx := p.stopContext()
	// waitReady reports whether dialing may proceed. A failed ProcessReady
	// during Pool shutdown is not a recovery failure; otherwise it removes w.
	waitReady := func() bool {
		err := p.cfg.ProcessReady(ctx, w.endpoint)
		if err == nil {
			return true
		}

		if ctx.Err() == nil {
			p.failReconnect(w, fmt.Errorf("pool: wait process ready %s: %w", w.endpoint, err))
		}

		return false
	}

	if restart != nil {
		if err := restart(ctx); err != nil {
			if ctx.Err() == nil {
				p.failReconnect(w, fmt.Errorf("pool: restart %s: %w", w.endpoint, err))
			}
			return
		}
	} else if p.cfg.ProcessReady != nil {
		if !waitReady() {
			return
		}
	}

	// Planned process shutdown/startup (restart) and the first Standalone
	// pre-dial process readiness wait (ProcessReady) run outside the reconnect
	// budget. Dial attempts and their time window start only after the managed
	// process is ready; later ProcessReady re-checks inside the loop still fall
	// under the fixed TotalWindow deadline.
	policy := p.cfg.ReconnectPolicy
	deadline := time.Now().Add(policy.TotalWindow)

	window, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var (
		lastErr  error
		attempts int
		interval = policy.InitialInterval
	)
	for attempts < policy.MaxAttempts {
		// The first dial is immediate. Increase the delay only after it
		// has been used, whether the previous dial or its probe failed.
		if attempts > 0 {
			select {
			case <-window.Done():
			case <-time.After(interval):
			}

			interval = nextInterval(interval, policy)
		}

		if window.Err() != nil || !time.Now().Before(deadline) {
			break
		}

		// The managed process may have exited again after the pre-dial gate
		// (crash loop) while RestartBackoff is still pending in supervision.
		// Re-check before spending another dial attempt on a dead port. This
		// wait uses the outer ctx (not window) and does not extend deadline:
		// if it consumes the rest of TotalWindow, the loop breaks below and
		// converges on TotalWindow exhaustion. Because the re-check itself is
		// not interrupted by the deadline, a reconnect can outlast TotalWindow
		// by however long ProcessReady waits for supervision.
		if attempts > 0 && restart == nil && p.cfg.ProcessReady != nil {
			if !waitReady() {
				return
			}

			if window.Err() != nil || !time.Now().Before(deadline) {
				break
			}
		}

		attempts++

		conn, err := p.dialAndProbe(window, w.endpoint)
		if err != nil {
			lastErr = err

			p.mu.Lock()
			p.lastErr = err
			p.mu.Unlock()
			continue
		}

		// Commit under the pool lock and re-check closed: Close may have run
		// while we were dialing/probing. If so, drop the fresh connection
		// instead of leaking it or resurrecting a removed worker (m10).
		p.mu.Lock()
		if p.closed || w.State() != StateReconnecting {
			p.mu.Unlock()

			_ = conn.Close()

			return
		}

		if !time.Now().Before(deadline) {
			p.mu.Unlock()

			_ = conn.Close()
			lastErr = context.DeadlineExceeded
			break
		}

		old := w.Conn()
		w.conn.Store(new(conn))
		w.connected.Store(time.Now().UnixNano())
		w.failures.Store(0)
		w.tasks.Store(0)
		p.reconnects.Add(1)
		w.state.Store(int32(StateIdle))
		p.idle = append(p.idle, w)
		p.signalChange()
		p.mu.Unlock()

		_ = old.Close()

		p.cfg.Logger.InfoContext(context.Background(), "pool: worker reconnected",
			"endpoint", w.endpoint, "attempts", attempts)
		return
	}

	if ctx.Err() != nil {
		return // Pool shutdown is not a recovery failure.
	}

	if !time.Now().Before(deadline) && !errors.Is(lastErr, context.DeadlineExceeded) {
		lastErr = errors.Join(lastErr, context.DeadlineExceeded)
	}

	p.failReconnect(w, fmt.Errorf("pool: reconnect %s failed after %d attempts: %w", w.endpoint, attempts, lastErr))
}

// dialAndProbe only returns a session that accepts new loads. Both operations
// share the remaining recovery budget, with their own shorter timeouts.
func (p *Pool) dialAndProbe(ctx context.Context, endpoint string) (Session, error) {
	conn, err := p.dialOnce(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, p.cfg.HealthCheckTimeout)
	defer cancel()

	if err = probeCtx.Err(); err == nil {
		err = conn.Probe(probeCtx)
	}

	if err == nil {
		err = probeCtx.Err()
	}

	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("pool: probe %s: %w", endpoint, err)
	}
	return conn, nil
}

func (p *Pool) failReconnect(w *Worker, err error) {
	p.mu.Lock()
	if !p.closed && w.State() == StateReconnecting {
		p.lastErr = err

		w.state.Store(int32(StateRemoved))
		p.signalChange()
	}
	p.mu.Unlock()

	p.cfg.Logger.ErrorContext(context.Background(), "pool: worker removed after recovery failure",
		"endpoint", w.endpoint, "error", err)
}

func (p *Pool) stopContext() context.Context {
	return stopContext{done: p.healthStop}
}

// dialOnce bounds one dial+handshake+discovery with DialTimeout. The caller's
// ctx may be context.Background (engine.New passes it), so DialTimeout is the
// hard stop that keeps a black-hole endpoint from hanging the caller forever.
func (p *Pool) dialOnce(ctx context.Context, endpoint string) (Session, error) {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.DialTimeout)
	defer cancel()

	conn, err := p.cfg.Dial(ctx, endpoint, p.cfg.Logger)
	if err != nil {
		return nil, fmt.Errorf("pool: dial %s: %w", endpoint, err)
	}

	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// stopContext adapts a stop channel into a read-only context.Context so Close
// cancels in-flight probes and dials without storing a Context in Pool.
type stopContext struct {
	done <-chan struct{}
}

func (c stopContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c stopContext) Done() <-chan struct{}       { return c.done }

func (c stopContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func (c stopContext) Value(any) any { return nil }

func nextInterval(current time.Duration, policy ReconnectPolicy) time.Duration {
	// Clamp before converting to Duration. An out-of-range float-to-int
	// conversion has an implementation-dependent result.
	next := float64(current) * policy.BackoffFactor
	if next <= 0 || next >= float64(policy.MaxInterval) {
		return policy.MaxInterval
	}
	return time.Duration(next)
}
