// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"iter"
	"sync"
)

// executor converts one request. Tests substitute fakes here; production uses
// run, which applies the effective deadlines and the MaxWorkers throttle.
type executor func(ctx context.Context, req Request) Result

// overallUnavailable reports the FR-10 wholesale conditions: every item failed
// with CLOSED or WORKER_UNAVAILABLE, which makes the result set unusable as a
// whole. The first such error is returned.
func overallUnavailable(results []Result) error {
	if len(results) == 0 {
		return nil
	}

	var first error

	for _, res := range results {
		if res.Err == nil {
			return nil
		}

		if !errors.Is(res.Err, ErrClosed) && !errors.Is(res.Err, ErrWorkerUnavailable) {
			return nil
		}

		if first == nil {
			first = res.Err
		}
	}
	return first
}

// ConvertBatch converts every request through the identical Convert lifecycle
// (FR-10). Results are equal length and same order; a failing item does not
// stop the others. ctx cancellation stops dispatch: undelivered items are
// marked with the context error, while in-flight tasks converge on their own
// deadlines (their task context is detached from batch cancellation at
// dispatch time). The returned error carries only wholesale unavailability
// (ErrClosed / ErrWorkerUnavailable); single-item failures live in Result.Err.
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
	// remaining budget and the request/worker timeouts; afterwards each task
	// is detached from batch cancellation so it converges by its own timeout.
	taskCtxs := make([]context.Context, len(requests))

	cancels := make([]context.CancelFunc, len(requests))
	defer func() {
		for _, cancel := range cancels {
			if cancel != nil {
				cancel()
			}
		}
	}()

	// WithoutCancel keeps the caller's deadline but drops cancellation:
	// a batch cancel must not abort work that is already in flight.
	base := context.WithoutCancel(ctx)
	for i, req := range requests {
		taskCtx, cancel, err := taskContext(base, req, c.opts.WorkerTimeout)
		if err != nil {
			results[i] = failedResult(req, classify(OpAcquire, req.Source, err))
			continue
		}

		//nolint:fatcontext // intentional: each iteration stores its own detached per-task context, not a shared nested one.
		taskCtxs[i], cancels[i] = taskCtx, cancel
	}

	// cursor is owned by the single pump goroutine; processed[i] and results[i]
	// are written by exactly one worker per index and read only after
	// execWG.Wait(), which orders those writes before the reads. No extra locks
	// are needed (m7).
	processed := make([]bool, len(requests))
	cursor := 0

	stopDispatch := func() bool {
		select {
		case <-ctx.Done():
			return true
		default:
			return false
		}
	}

	workers := min(len(requests), cap(c.sem))
	jobs := make(chan int)

	var pumpWG, execWG sync.WaitGroup

	pumpWG.Go(func() {
		defer close(jobs)

		for cursor < len(requests) {
			if stopDispatch() {
				return
			}

			i := cursor
			cursor++

			select {
			case <-ctx.Done():
				cursor--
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

// ConvertStream consumes a request channel and emits results in input order
// (FR-19). Concurrency is capped at MaxWorkers; the input read and the output
// write apply backpressure so in-flight work stays within
// MaxWorkers + StreamPrefetch. ctx cancellation stops reading, in-flight
// tasks fail with the context error, remaining results are drained and the
// result channel is closed. Single-item failures never interrupt the stream.
func (c *Converter) ConvertStream(ctx context.Context, requests <-chan Request) <-chan Result {
	out := make(chan Result, c.prefetch())

	go func() {
		defer close(out)

		tasks := make(chan streamItem, c.prefetch())
		tagged := make(chan taggedResult)

		// Executor pool: at most MaxWorkers conversions run at once.
		var execWG sync.WaitGroup
		for range cap(c.sem) {
			execWG.Go(func() {
				for item := range tasks {
					tagged <- taggedResult{seq: item.seq, res: c.exec(ctx, item.req)}
				}
			})
		}

		go func() {
			execWG.Wait()
			close(tagged)
		}()

		// Dispatcher: reads the input with a prefetch-window backlog.
		go func() {
			defer close(tasks)

			for seq := 0; ; seq++ {
				select {
				case <-ctx.Done():
					return
				case req, ok := <-requests:
					if !ok {
						return
					}

					select {
					case tasks <- streamItem{seq: seq, req: req}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()

		// Reordering emitter: results leave the stream in input order; a
		// blocked consumer backs the whole chain up.
		c.emit(ctx, tagged, out)
	}()

	return out
}

type streamItem struct {
	seq int
	req Request
}

type taggedResult struct {
	seq int
	res Result
}

// emit forwards results in sequence order and keeps draining the executor
// output even after the consumer stops, so no executor goroutine is left
// blocked. Each item produces exactly one result with a monotonic sequence
// number, so the reorder buffer always drains without gaps; out-of-order
// results are buffered until their predecessors arrive.
func (c *Converter) emit(ctx context.Context, tagged <-chan taggedResult, out chan<- Result) {
	next := 0
	buf := make(map[int]Result)
	canceled := false

	write := func(res Result) bool {
		select {
		case out <- res:
			return true
		case <-ctx.Done():
			return false
		}
	}

	for {
		tag, ok := <-tagged
		if !ok {
			break
		}

		buf[tag.seq] = tag.res

		for {
			res, ok := buf[next]
			if !ok {
				break
			}

			delete(buf, next)
			next++

			if !canceled && !write(res) {
				canceled = true
			}
		}
	}

	// tagged closed: flush what the reorder buffer still holds unless the
	// consumer already canceled.
	for !canceled {
		res, ok := buf[next]
		if !ok {
			break
		}

		delete(buf, next)
		next++

		if !write(res) {
			canceled = true
		}
	}
}

// prefetch resolves the configured stream buffering depth (1..MaxWorkers,
// default min(MaxWorkers, 2)).
func (c *Converter) prefetch() int {
	if c.opts.StreamPrefetch > 0 {
		return c.opts.StreamPrefetch
	}
	return min(cap(c.sem), 2)
}

// ConvertIter is the iter.Seq2 form of the stream (Q8): a thin adapter over
// ConvertStream yielding (Result, error) pairs. Breaking out of the range
// loop cancels the underlying production, which stops the input pump and the
// in-flight tasks, releasing workers and temporary files.
func (c *Converter) ConvertIter(ctx context.Context, in func(yield func(Request) bool)) iter.Seq2[Result, error] {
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

		for res := range c.ConvertStream(iterCtx, requests) {
			if !yield(res, res.Err) {
				return
			}
		}
	}
}
