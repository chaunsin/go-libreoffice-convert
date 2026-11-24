// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// Sentinel errors reported by Pool operations. The converter package maps them
// onto its public error contract; callers should use errors.Is.
var (
	// ErrClosed reports that the pool is closed and accepts no new work.
	ErrClosed = errors.New("pool: closed")
	// ErrExhausted reports that no worker can ever serve again (every worker
	// reached the removed state and no reconnection is in flight).
	ErrExhausted = errors.New("pool: no usable worker")
)

// Stats is a point-in-time observability snapshot of the worker.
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

// lastErrBox wraps errors for atomic.Value: background failures arrive with
// different concrete types, and atomic.Value panics on inconsistent stores.
type lastErrBox struct{ err error }

// Pool owns a fixed set of workers, one per endpoint, and the health/reconnect
// machinery arbitrating their availability.
type Pool struct {
	cfg Config

	mu      sync.Mutex
	workers []*Worker
	idle    []*Worker
	closed  bool
	// change is closed and replaced on every state transition, waking waiters.
	change chan struct{}
	// reconnecting guards the per-worker singleflight.
	reconnecting map[*Worker]bool

	reconnects atomic.Int64
	lastErr    atomic.Value // lastErrBox wrapping the last background error
	closeOnce  sync.Once
	closeErr   error // set inside closeOnce, safe to read after Do returns
	healthStop chan struct{}
	healthDone chan struct{}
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
			cfg:          cfg,
			change:       make(chan struct{}),
			reconnecting: make(map[*Worker]bool),
			healthStop:   make(chan struct{}),
			healthDone:   make(chan struct{}),
		}
	)

	for i, endpoint := range endpoints {
		wg.Add(1)
		go func(i int, endpoint string) {
			defer wg.Done()

			results[i].conn, results[i].err = p.dialOnce(ctx, endpoint)
		}(i, endpoint)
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
		w.conn.Store(results[i].conn)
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

		if n := len(p.idle); n > 0 {
			// FIFO keeps leases fair: the longest-idle worker is handed out
			// first instead of repeatedly reusing the most recently released
			// one (which would let the others go cold). copy shifts within the
			// existing backing array so Release's append reuses it (no alloc).
			w := p.idle[0]
			copy(p.idle, p.idle[1:])
			p.idle = p.idle[:n-1]

			if w.State() == StateIdle {
				w.state.Store(int32(StateBusy))
				p.mu.Unlock()

				return w, nil
			}
			// Stale entry; retry the scan.
			p.mu.Unlock()

			continue
		}

		prospects := false

		for _, w := range p.workers {
			if s := w.State(); s != StateRemoved {
				prospects = true
				break
			}
		}

		if !prospects {
			p.mu.Unlock()
			return nil, ErrExhausted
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

// Release returns a busy worker to the idle set. It is a no-op for workers
// that are no longer busy (defensive against double release). A worker that
// reached a recycling threshold is rebuilt through the reconnect path instead
// of returning to idle (design.md §19).
func (p *Pool) Release(w *Worker) {
	p.mu.Lock()

	if w.State() != StateBusy {
		p.mu.Unlock()
		return
	}

	w.tasks.Add(1)

	if p.shouldRecycle(w) {
		w.state.Store(int32(StateReconnecting))
		w.failures.Store(0)
		p.signalChange()
		p.mu.Unlock()

		p.startReconnect(w)
		return
	}

	w.state.Store(int32(StateIdle))
	w.failures.Store(0)
	p.idle = append(p.idle, w)
	p.signalChange()
	p.mu.Unlock()
}

// Drain removes a busy worker from service and lets the health checker
// arbitrate whether it comes back (FR-08: any failure release lands here).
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
}

// Capabilities returns a healthy worker together with its cached capability
// snapshot, or (nil, nil) when no worker is currently available. The worker
// identity matters to callers that surface the endpoint and connection time
// alongside the snapshot (FR-14).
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
		wg.Add(1)

		go func(i int, w *Worker) {
			defer wg.Done()

			if _, err := w.Conn().RefreshCapabilities(ctx); err != nil {
				errs[i] = fmt.Errorf("pool: refresh %s: %w", w.endpoint, err)
			}
		}(i, w)
	}

	wg.Wait()
	return errors.Join(errs...)
}

// WorkerStats returns a point-in-time detail per worker. It takes the pool
// lock only to copy the worker set, then reads atomic fields, so a slow reader
// cannot stall Acquire/Release. The order follows endpoint order.
func (p *Pool) WorkerStats() []WorkerStat {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]WorkerStat, 0, len(p.workers))
	for _, w := range p.workers {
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
	if box, ok := p.lastErr.Load().(lastErrBox); ok {
		s.LastError = box.err
	}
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
	for i, cand := range p.idle {
		if cand == w {
			p.idle = append(p.idle[:i], p.idle[i+1:]...)
			return
		}
	}
}

func (p *Pool) recordErr(err error) {
	if err == nil {
		return
	}

	p.lastErr.Store(lastErrBox{err: err})
}

// healthLoop periodically arbitrates drained workers and probes idle ones
// (A9: period 10s, single probe timeout 5s, three consecutive failures).
func (p *Pool) healthLoop() {
	defer close(p.healthDone)

	ticker := time.NewTicker(p.cfg.HealthCheckInterval)
	defer ticker.Stop()

	// Run one arbitration promptly so freshly drained workers do not wait a
	// full period before their first probe.
	p.arbitrate()

	for {
		select {
		case <-p.healthStop:
			return
		case <-ticker.C:
			p.arbitrate()
		}
	}
}

// arbitrate probes every worker whose state allows health decisions.
func (p *Pool) arbitrate() {
	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		select {
		case <-p.healthStop:
			return
		default:
		}

		switch w.State() {
		case StateIdle:
			p.probe(w)
		case StateUnhealthy:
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
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.HealthCheckTimeout)
	defer cancel()

	err := w.Conn().Probe(ctx)
	if err == nil {
		w.failures.Store(0)

		p.mu.Lock()
		if w.State() == StateUnhealthy {
			w.state.Store(int32(StateIdle))
			p.idle = append(p.idle, w)
			p.signalChange()
		}
		p.mu.Unlock()

		return
	}

	p.recordErr(fmt.Errorf("pool: probe %s: %w", w.endpoint, err))

	state := w.State()
	if state == StateUnhealthy {
		// The worker was already drained for cause; a failed probe confirms
		// the damage, so escalate straight to reconnection (singleflight).
		p.startReconnect(w)
		return
	}

	if state != StateIdle || w.failures.Add(1) < int32(p.cfg.HealthCheckFailures) {
		return
	}

	// An in-service idle worker only escalates after three consecutive
	// failures (A9).
	p.mu.Lock()
	if w.State() == StateIdle {
		w.state.Store(int32(StateUnhealthy))
		p.removeIdle(w)
		p.signalChange()
	}
	p.mu.Unlock()

	p.startReconnect(w)
}

// startReconnect launches the reconnect singleflight for w when none is running.
func (p *Pool) startReconnect(w *Worker) {
	p.mu.Lock()
	if w.State() == StateRemoved || p.reconnecting[w] {
		p.mu.Unlock()
		return
	}

	p.reconnecting[w] = true
	p.mu.Unlock()

	go p.reconnect(w)
}

// reconnect rebuilds a drained worker's connection under the configured
// policy (A7). It runs at most once per worker at a time (singleflight).
func (p *Pool) reconnect(w *Worker) {
	defer func() {
		p.mu.Lock()
		delete(p.reconnecting, w)
		p.signalChange()
		p.mu.Unlock()
	}()

	policy := p.cfg.ReconnectPolicy

	p.setWorkerState(w, StateReconnecting)

	var lastErr error

	start := time.Now()
	interval := policy.InitialInterval

	for attempt := range policy.MaxAttempts {
		if time.Since(start) > policy.TotalWindow {
			lastErr = fmt.Errorf("pool: reconnect window %s exceeded", policy.TotalWindow)
			break
		}

		// healthStop cancels the sequence on every attempt, including the
		// first. The first dial is immediate (A7): InitialInterval is the
		// wait before the first retry, so only later attempts back off.
		select {
		case <-p.healthStop:
			return
		default:
		}

		if attempt > 0 {
			select {
			case <-p.healthStop:
				return
			case <-time.After(interval):
			}
		}

		conn, err := p.dialOnce(context.Background(), w.endpoint)
		if err != nil {
			lastErr = err
			p.recordErr(err)

			interval = nextInterval(interval, policy)
			continue
		}

		// Object chain and capability table are rebuilt inside dialOnce;
		// only a clean Runtime (no resident components) may re-enter the worker.
		probeCtx, cancel := context.WithTimeout(context.Background(), p.cfg.HealthCheckTimeout)
		err = conn.Probe(probeCtx)

		cancel()

		if err != nil {
			lastErr = err
			p.recordErr(fmt.Errorf("pool: probe %s: %w", w.endpoint, err))

			_ = conn.Close()

			interval = nextInterval(interval, policy)
			continue
		}

		// Commit under the pool lock and re-check closed: Close may have run
		// while we were dialing/probing. If so, drop the fresh connection
		// instead of leaking it or resurrecting a removed worker (m10).
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()

			_ = conn.Close()

			return
		}

		old := w.Conn()
		w.conn.Store(conn)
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
			"endpoint", w.endpoint, "attempts", attempt+1)
		return
	}

	p.recordErr(lastErr)
	p.setWorkerState(w, StateRemoved)

	p.cfg.Logger.ErrorContext(context.Background(), "pool: reconnect exhausted, worker removed",
		"endpoint", w.endpoint, "error", lastErr)
}

func (p *Pool) setWorkerState(w *Worker, s State) {
	p.mu.Lock()
	w.state.Store(int32(s))
	p.signalChange()
	p.mu.Unlock()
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
	return conn, nil
}

func nextInterval(current time.Duration, policy ReconnectPolicy) time.Duration {
	next := time.Duration(float64(current) * policy.BackoffFactor)
	if next > policy.MaxInterval {
		return policy.MaxInterval
	}
	return next
}
