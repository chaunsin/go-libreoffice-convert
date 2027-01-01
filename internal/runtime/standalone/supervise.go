// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"time"
)

// supervise watches one worker's process and restarts it on the same loopback
// port after an unexpected exit, so the engine's reconnect re-establishes the
// UNO session without a new endpoint (design.md §6.1 fault recovery, §18.4).
// Restarts after unexpected exits are bounded by RestartLimit and spaced by
// RestartBackoff. A single failed restart attempt (start or readiness wait)
// stops supervision and leaves that worker down, even if w.restarts is still
// below RestartLimit. It never restarts a process during Close, and never
// touches a process it did not start.
func (r *Runtime) supervise(w *worker) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Track the stopCh watcher in wg so Close's wg.Wait does not return before
	// it exits. supervise's own wg count keeps Add concurrent with Wait safe.
	r.wg.Go(func() {
		select {
		case <-r.stopCh:
			cancel()
		case <-ctx.Done():
		}
	})

	for {
		r.mu.Lock()
		proc := w.proc
		r.mu.Unlock()

		if proc == nil {
			return
		}

		select {
		case <-proc.done:
		case <-r.stopCh:
			return
		}

		r.mu.Lock()
		if r.closing {
			r.mu.Unlock()
			return
		}

		recycled := w.recycling

		w.recycling = nil
		if recycled == nil && w.restarts >= r.cfg.RestartLimit {
			restarts := w.restarts
			r.mu.Unlock()

			r.cfg.Logger.ErrorContext(ctx, "standalone: restart limit reached, worker stays down",
				"worker", w.id, "endpoint", endpoint(w.port), "restarts", restarts)
			return
		}

		if recycled == nil {
			w.restarts++
		}
		r.mu.Unlock()

		err := r.restartWorker(ctx, w)
		if recycled != nil {
			recycled <- err
		}

		if err != nil {
			return
		}
	}
}

// restartWorker publishes only an acceptor that has passed the readiness check.
func (r *Runtime) restartWorker(ctx context.Context, w *worker) error {
	if r.cfg.RestartBackoff > 0 {
		select {
		case <-time.After(r.cfg.RestartBackoff):
		case <-r.stopCh:
			return context.Canceled
		}
	}

	restarted, err := startProcess(r.exe, w.port, w.dirs)
	if err != nil {
		if ctx.Err() == nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restart failed, worker stays down",
				"worker", w.id, "endpoint", endpoint(w.port), "error", err)
		}
		return err
	}

	if err := waitReady(ctx, restarted, w.port, r.cfg.StartupTimeout); err != nil {
		if stopErr := restarted.stop(r.cfg.ShutdownTimeout); stopErr != nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restarted worker cleanup failed",
				"worker", w.id, "endpoint", endpoint(w.port), "error", stopErr)
		}

		if ctx.Err() == nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restarted worker not ready, worker stays down",
				"worker", w.id, "endpoint", endpoint(w.port), "error", err)
		}
		return err
	}

	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()

		if stopErr := restarted.stop(r.cfg.ShutdownTimeout); stopErr != nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restarted worker cleanup failed",
				"worker", w.id, "endpoint", endpoint(w.port), "error", stopErr)
		}
		return context.Canceled
	}

	w.proc = restarted
	r.mu.Unlock()
	return nil
}
