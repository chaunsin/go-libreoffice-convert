// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"fmt"
	"time"
)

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
