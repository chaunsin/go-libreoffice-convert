// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// supervise watches one worker's process and restarts it on the same loopback
// port after an unexpected exit, so the engine's reconnect re-establishes the
// UNO session without a new endpoint (design.md §6.1 fault recovery, §18.4).
// Unexpected-exit restart attempts draw on the cumulative w.restarts budget
// (capped by RestartLimit, never reset on success). Every attempt (including
// the first) waits RestartBackoff before starting; a start failure or failed
// readiness check consumes one attempt, stops the unready process and retries
// within the remaining budget. Planned RSS recycling events get a single restart
// attempt per event (bounding one RSS event's wall time) and never touch
// w.restarts. Supervision exits when the unexpected-exit budget is exhausted,
// when a planned RSS event fails or is canceled (a failed process stop leaves
// the request registered so a late exit is claimed as that canceled recycle),
// or on Close/cancellation. It never restarts a process during Close, and never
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

	r.mu.Lock()
	if w.changed == nil {
		w.changed = make(chan struct{})
	}

	w.supervising = true
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		w.supervising = false
		r.signalWorkerLocked(w)
		r.mu.Unlock()
	}()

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

		req := w.recycling
		w.recycling = nil
		r.mu.Unlock()

		if r.recoverWorker(ctx, w, req) != nil {
			return
		}
	}
}

// recoverWorker runs restart attempts for one loss event. req is nil for
// unexpected exits and carries the action's restart context and completion
// channel for planned RSS recycles. It returns nil once a replacement process
// is published and ready; otherwise it reports the terminal outcome to req.done
// (exactly once when req != nil) and returns a non-nil error so supervise exits
// instead of spinning on a dead process. Cancellation keeps its cause: a
// closing Runtime observed before an attempt reports errRuntimeClosed, a
// canceled restartCtx keeps its own error (context.Canceled or
// context.DeadlineExceeded), and an action that exited early maps to
// context.Canceled. Once restartWorker publishes a replacement it returns nil
// and publication wins over a concurrent cancellation: supervision keeps
// watching the live process instead of exiting and leaving it unsupervised.
func (r *Runtime) recoverWorker(ctx context.Context, w *worker, req *recycleRequest) error {
	// eventCtx merges the runtime lifetime ctx with the RSS action's cancellation:
	// closing req.canceled (on restartCtx cancel or action early return) interrupts
	// backoff/waitReady immediately so recoverWorker stops instead of launching
	// processes nobody is waiting for. The bridge goroutine exits on eventCtx.Done
	// (closed by defer cancel on every return path), so it never leaks.
	eventCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if req != nil {
		// Check synchronously first: a failed stop keeps w.recycling registered
		// and the action closes req.canceled before returning, so a late process
		// exit must not race the bridge goroutine into starting a replacement.
		select {
		case <-req.canceled:
			cancel()
		default:
		}

		go func() {
			select {
			case <-req.canceled:
				cancel()
			case <-eventCtx.Done():
			}
		}()
	}

	var (
		finalErr error
		attempts int
	)

	for {
		r.mu.Lock()

		if r.closing {
			r.mu.Unlock()

			finalErr = errRuntimeClosed

			break
		}

		if eventCtx.Err() != nil {
			r.mu.Unlock()

			finalErr = req.cancelOutcome()

			break
		}

		if req == nil && w.restarts >= r.cfg.RestartLimit {
			restarts := w.restarts
			r.mu.Unlock()

			if eventCtx.Err() == nil {
				r.cfg.Logger.ErrorContext(ctx, "standalone: restart limit reached, worker stays down",
					"worker", w.id, "endpoint", endpoint(w.port), "restarts", restarts, "attempts", attempts)
			}

			finalErr = errors.New("standalone: restart limit reached")

			break
		}

		attempts++

		if req == nil {
			w.restarts++
		}
		r.mu.Unlock()

		err := r.restartWorker(eventCtx, w)
		if err == nil {
			// restartWorker checked r.closing and ctx under r.mu before
			// publishing. A cancel that lands after publication must not turn
			// the live replacement into an unsupervised orphan: publication
			// wins and supervision keeps watching w.proc.
			break
		}

		if eventCtx.Err() != nil || errors.Is(err, context.Canceled) {
			finalErr = req.cancelOutcome()

			break
		}

		// A planned RSS event gets one attempt per event so its wall time stays
		// bounded by one restart cycle rather than RestartLimit cycles.
		if req != nil {
			finalErr = fmt.Errorf("standalone: RSS restart failed: %w", err)

			break
		}
	}

	if req != nil {
		req.done <- finalErr
	}

	return finalErr
}

// restartWorker waits RestartBackoff, starts a candidate process and publishes
// it to w only after it passes the readiness check. A failed start or a
// candidate that is not ready within StartupTimeout stops the candidate and
// returns the error. A cancellation returned here means no candidate was
// published; an error other than context.Canceled reports a failed attempt.
func (r *Runtime) restartWorker(ctx context.Context, w *worker) error {
	if r.cfg.RestartBackoff > 0 {
		select {
		case <-time.After(r.cfg.RestartBackoff):
		case <-r.stopCh:
			return context.Canceled
		case <-ctx.Done():
			return context.Canceled
		}
	}

	restarted, err := startProcess(r.exe, w.port, w.dirs)
	if err != nil {
		if ctx.Err() == nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restart attempt failed to start worker",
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
			r.cfg.Logger.ErrorContext(ctx, "standalone: restart attempt failed, restarted worker not ready",
				"worker", w.id, "endpoint", endpoint(w.port), "error", err)
		}
		return err
	}

	r.mu.Lock()
	if r.closing || ctx.Err() != nil {
		r.mu.Unlock()

		if stopErr := restarted.stop(r.cfg.ShutdownTimeout); stopErr != nil {
			r.cfg.Logger.ErrorContext(ctx, "standalone: restarted worker cleanup failed",
				"worker", w.id, "endpoint", endpoint(w.port), "error", stopErr)
		}
		return context.Canceled
	}

	w.proc = restarted
	r.signalWorkerLocked(w)
	r.mu.Unlock()
	return nil
}

// cancelOutcome reports why recovery was canceled. A canceled restartCtx keeps
// its cause (context.Canceled or context.DeadlineExceeded); a nil request
// (unexpected exit) or an action that exited early (e.g. current.stop failed)
// leaves restartCtx untouched and maps to context.Canceled.
func (req *recycleRequest) cancelOutcome() error {
	if req != nil && req.cancelErr != nil {
		if err := req.cancelErr(); err != nil {
			return err
		}
	}

	return context.Canceled
}
