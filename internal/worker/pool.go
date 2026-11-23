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

// State is the worker lifecycle state (FR-08).
type State int32

const (
	// StateIdle means the worker accepts tasks.
	StateIdle State = iota
	// StateBusy means the worker executes exactly one task.
	StateBusy
	// StateUnhealthy means the worker was drained and awaits health arbitration.
	StateUnhealthy
	// StateReconnecting means the worker rebuilds its connection (singleflight).
	StateReconnecting
	// StateRemoved means the worker is permanently out of service.
	StateRemoved
)

func (s State) String() string {
	switch s {
	case StateIdle:
		return "idle"
	case StateBusy:
		return "busy"
	case StateUnhealthy:
		return "unhealthy"
	case StateReconnecting:
		return "reconnecting"
	case StateRemoved:
		return "removed"
	}
	return "unknown"
}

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

// Worker binds one endpoint to one Session. Workers are created by New and
// must not be constructed directly.
type Worker struct {
	endpoint string
	pool     *Pool

	state     atomic.Int32
	conn      atomic.Value // Session
	failures  atomic.Int32
	connected atomic.Int64 // unix nanos of the last successful connect
	tasks     atomic.Int64 // tasks served since the last connect (recycling)
}

// Endpoint returns the worker's endpoint.
func (w *Worker) Endpoint() string { return w.endpoint }

// State returns the current lifecycle state.
func (w *Worker) State() State { return State(w.state.Load()) }

// ConnectedAt returns when the current connection was established.
func (w *Worker) ConnectedAt() time.Time {
	return time.Unix(0, w.connected.Load())
}

// Conn returns the session the worker is bound to.
func (w *Worker) Conn() Session {
	conn, _ := w.conn.Load().(Session)
	return conn
}

// UnoSession unwraps the production *uno.Session, reporting false when the
// pool was built with a custom Dial that is not backed by uno.
func (w *Worker) UnoSession() (*uno.Session, bool) {
	if u, ok := w.Conn().(*UnoSession); ok {
		return u.Sess, true
	}
	return nil, false
}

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

// lastErrBox wraps errors for atomic.Value: background failures arrive with
// different concrete types, and atomic.Value panics on inconsistent stores.
type lastErrBox struct{ err error }

func (p *Pool) recordErr(err error) {
	if err == nil {
		return
	}

	p.lastErr.Store(lastErrBox{err: err})
}
