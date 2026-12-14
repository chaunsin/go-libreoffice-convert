// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"iter"
	"sync"
)

// defaultStreamPrefetch is the input/output buffering depth when no explicit
// StreamPrefetch is configured. It is independent of MaxWorkers: buffering
// smooths producer/consumer bursts rather than admitting extra conversions.
const defaultStreamPrefetch = 2

// Executor converts one request already admitted by the batch or stream
// worker pool. Adapters may skip it when input validation fails.
type Executor func(ctx context.Context, req Request) Result

// ConvertBatch converts every request through the identical Convert lifecycle
// (FR-10). Results are equal length and same order; a failing item does not
// stop the others. ctx cancellation stops dispatch: undelivered items are
// marked with the context error, while in-flight tasks are detached from batch
// cancellation and converge on their own deadline (the strictest of the
// caller's remaining deadline, Request.Timeout and WorkerTimeout). The returned
// error carries only wholesale unavailability (ErrClosed / ErrWorkerUnavailable);
// single-item failures live in Result.Err.
func (c *Converter) ConvertBatch(ctx context.Context, requests []Request) ([]Result, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}

	results := make([]Result, len(requests))
	if len(requests) == 0 {
		return results, nil
	}

	if err := ctx.Err(); err != nil {
		for i := range requests {
			results[i] = failedResult(requests[i], classify(OpAcquire, requests[i].Source, err))
		}
		return results, nil
	}

	// Per-task deadlines are fixed at dispatch time from the caller's
	// remaining budget and the request/worker timeouts. Each task is detached
	// from batch cancellation, so a cancel stops dispatch but in-flight tasks
	// converge on their own deadline (which still includes the caller's).
	taskCtxs := make([]context.Context, len(requests))

	cancels := make([]context.CancelFunc, len(requests))
	defer func() {
		for _, cancel := range cancels {
			if cancel != nil {
				cancel()
			}
		}
	}()

	// WithoutCancel detaches in-flight work from batch cancellation, but it also
	// drops the caller's deadline. Re-attach that deadline so each task stays
	// bounded by the caller's remaining budget (taskContext takes the strictest
	// of it, Request.Timeout and WorkerTimeout); a batch cancel alone still does
	// not abort work already in flight.
	base := context.WithoutCancel(ctx)
	if d, ok := ctx.Deadline(); ok {
		var baseCancel context.CancelFunc

		base, baseCancel = context.WithDeadline(base, d)
		defer baseCancel()
	}

	for i, req := range requests {
		taskCtx, cancel, err := taskContext(base, req, c.opts.WorkerTimeout)
		if err != nil {
			results[i] = failedResult(req, classify(OpAcquire, req.Source, err))
			continue
		}

		//nolint:fatcontext // intentional: each iteration stores its own detached per-task context, not a shared nested one.
		taskCtxs[i], cancels[i] = taskCtx, cancel
	}

	// processed[i] and results[i] are written by exactly one worker per index
	// and read only after execWG.Wait(), which orders those writes before the
	// reads. No extra locks are needed (m7).
	var (
		processed = make([]bool, len(requests))
		workers   = min(len(requests), c.workerLimit())
		jobs      = make(chan int)
		pumpWG    sync.WaitGroup
		execWG    sync.WaitGroup
	)

	pumpWG.Go(func() {
		defer close(jobs)

		for i := range requests {
			if ctx.Err() != nil {
				return
			}

			// Requests whose per-task context could not be built were already
			// marked failed in the pre-loop. Dispatching them with a nil ctx
			// would panic in taskContext; skip them instead (PH3 fix).
			if taskCtxs[i] == nil {
				continue
			}

			select {
			case <-ctx.Done():
				return
			case jobs <- i:
			}
		}
	})

	for range workers {
		execWG.Go(func() {
			for i := range jobs {
				results[i] = c.exec(taskCtxs[i], requests[i])
				processed[i] = true
			}
		})
	}

	execWG.Wait()
	pumpWG.Wait()

	// Undelivered items are marked with the context error, never dropped
	// (FR-10). Items whose task context failed to build were already marked
	// in the pre-loop above.
	for i := range requests {
		if processed[i] || taskCtxs[i] == nil {
			continue
		}

		if err := ctx.Err(); err != nil {
			results[i] = failedResult(requests[i], classify(OpAcquire, requests[i].Source, err))
		}
	}

	return results, overallUnavailable(results)
}

// ConvertStream consumes requests in input order and buffers up to Prefetch
// delivered results. Each failure belongs to one result (FR-19).
func (c *Converter) ConvertStream(ctx context.Context, requests <-chan Request) <-chan Result {
	out := make(chan Result, c.prefetch())
	go RunStream(ctx, c, requests, out, func(ctx context.Context, req Request, exec Executor) Result {
		return exec(ctx, req)
	})
	return out
}

// RunStream schedules both engine and SDK streams. A single window covers
// queued inputs, running conversions and results waiting for an earlier item,
// including SDK validation failures. It closes out after the workers exit.
func RunStream[In, Out any](ctx context.Context, c *Converter, in <-chan In, out chan<- Out, convert func(context.Context, In, Executor) Out) {
	type job struct {
		seq int
		req In
	}

	type completion struct {
		seq int
		res Out
	}

	workers := c.workerLimit()
	window := workers + c.prefetch()
	jobs := make(chan job, window)
	completed := make(chan completion)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for item := range jobs {
				if ctx.Err() != nil {
					return
				}

				res := convert(ctx, item.req, c.exec)
				select {
				case completed <- completion{seq: item.seq, res: res}:
				case <-ctx.Done():
					return
				}
			}
		})
	}

	defer close(out)
	defer wg.Wait()
	defer close(jobs)

	pending := make(map[int]Out)

	sent, next := 0, 0

	inputOpen := true
	for inputOpen || next < sent {
		if ctx.Err() != nil {
			return
		}

		var read <-chan In
		if inputOpen && sent-next < window {
			read = in
		}

		var write chan<- Out

		res, ready := pending[next]
		if ready {
			write = out
		}

		select {
		case <-ctx.Done():
			return
		case req, ok := <-read:
			if !ok {
				inputOpen = false
				continue
			}
			// The queue normally has room because sent-next is bounded by the
			// window. Keep the send cancelable because workers may observe ctx.Done
			// and exit between the receive and this enqueue.
			select {
			case jobs <- job{seq: sent, req: req}:
				sent++
			case <-ctx.Done():
				return
			}
		case item := <-completed:
			pending[item.seq] = item.res
		case write <- res:
			delete(pending, next)
			next++
		}
	}
}

// ConvertIter is the iter.Seq2 form of the stream (Q8): a thin adapter over
// ConvertStream yielding (Result, error) pairs. Breaking out of the range
// loop cancels the underlying production, which stops the input pump and the
// in-flight tasks, releasing workers and temporary files.
func (c *Converter) ConvertIter(ctx context.Context, in iter.Seq[Request]) iter.Seq2[Result, error] {
	return func(yield func(Result, error) bool) {
		iterCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		requests := make(chan Request)
		go func() {
			defer close(requests)

			in(func(r Request) bool {
				select {
				case requests <- r:
					return true
				case <-iterCtx.Done():
					return false
				}
			})
		}()

		out := c.ConvertStream(iterCtx, requests)
		for res := range out {
			if !yield(res, res.Err) {
				cancel()

				for range out {
				}
				return
			}
		}
	}
}

// prefetch resolves the configured stream buffering depth. It is deliberately
// independent of the worker limit: prefetch is queue depth, not concurrency.
func (c *Converter) prefetch() int {
	if c.opts.StreamPrefetch > 0 {
		return c.opts.StreamPrefetch
	}
	return defaultStreamPrefetch
}

// overallUnavailable reports the FR-10 wholesale conditions: every item failed
// with CLOSED or WORKER_UNAVAILABLE, which makes the result set unusable as a
// whole. The first such error is returned.
func overallUnavailable(results []Result) error {
	if len(results) == 0 {
		return nil
	}

	var first error

	for i := range results {
		err := results[i].Err
		if err == nil {
			return nil
		}

		if !errors.Is(err, ErrClosed) && !errors.Is(err, ErrWorkerUnavailable) {
			return nil
		}

		if first == nil {
			first = err
		}
	}
	return first
}
