// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package engine is the internal conversion engine over URP (FR-03~FR-20):
// single Convert, ConvertBatch, streaming (channel and iter.Seq2), capability
// queries, output validation, security limits and a scheduled worker pool. It
// contains no protocol logic: everything below it lives in the worker, uno and
// urp packages. The public SDK surface is the root loconvert package.
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// Converter owns the worker pool, the staging directory and the concurrency
// cap. Build it with New; Close releases everything.
type Converter struct {
	opts  Options
	p     *worker.Pool
	temp  *tempSpace
	sem   chan struct{}
	queue chan struct{}
	// maxWorkers is the single concurrency cap used by batch/stream executor
	// pools. The single-task path uses sem/queue; each task passes through
	// exactly one gate.
	maxWorkers int
	log        *slog.Logger
	ownsTemp   bool
	// allowedDirs holds the whitelist bases resolved once at construction
	// (FR-12). Whether the whitelist is enabled is still decided by
	// opts.Limits.AllowedDirs, so a configured-but-unresolvable whitelist keeps
	// denying every path instead of silently turning the feature off.
	allowedDirs []string
	// exec is the per-task conversion unit (the test seam for batch/stream
	// dispatch tests; production uses runAdmitted).
	exec Executor
	// m carries the cumulative resource counters exposed via Metrics.
	m metricsCounters

	closed    atomic.Bool
	closeOnce sync.Once
	// closeErr holds the one pool Close result so repeated Close calls return
	// the same error instead of re-running (or re-reporting) the shutdown.
	closeErr error
}

// New validates the options, establishes one session per endpoint (including
// the first capability probe — AC-023 reports discovery failures instead of
// building a degraded instance) and starts the health machinery. The staging
// directory is created or verified here as well. Startup uses
// context.Background(); use NewWithContext to bound or cancel it.
func New(opts ...Option) (*Converter, error) {
	return NewWithContext(context.Background(), opts...)
}

// NewWithContext is New with a caller-supplied context that bounds and cancels
// startup (the per-endpoint dial and capability probe). On cancellation or
// deadline expiry it releases the resources already acquired and returns the
// resulting error.
func NewWithContext(ctx context.Context, opts ...Option) (*Converter, error) {
	o := defaultOptions()
	for _, opt := range opts {
		opt(&o)
	}

	endpoints, err := worker.ValidateEndpoints(o.Endpoints)
	if err != nil {
		return nil, chainedError{sentinel: ErrInvalidConfig, cause: err}
	}

	o.Endpoints = endpoints
	if err = o.validate(len(endpoints)); err != nil {
		return nil, chainedError{sentinel: ErrInvalidConfig, cause: err}
	}

	o.SharedPaths, err = resolveSharedPaths(o.SharedPaths)
	if err != nil {
		return nil, chainedError{sentinel: ErrInvalidConfig, cause: err}
	}

	dir, owned, err := setupTempDir(o.TempDir)
	if err != nil {
		// An explicit path is configuration. Failure to create an automatic
		// staging directory is a runtime failure.
		if o.TempDir != "" {
			return nil, chainedError{sentinel: ErrInvalidConfig, cause: err}
		}
		return nil, err
	}

	poolOpts := []worker.Option{
		worker.WithHealthCheck(o.HealthCheckInterval, o.HealthCheckTimeout, o.HealthCheckFailures),
		worker.WithReconnectPolicy(o.ReconnectPolicy),
		worker.WithRecycling(o.MaxTasksPerWorker, o.MaxWorkerLifetime),
		worker.WithMemoryRecycle(o.RecycleProcess),
		worker.WithProcessReady(o.ProcessReady),
		worker.WithLogger(o.Logger),
	}
	if o.PoolDial != nil {
		poolOpts = append(poolOpts, worker.WithDial(o.PoolDial))
	}

	p, err := worker.New(ctx, endpoints, poolOpts...)
	if err != nil {
		if owned {
			_ = os.RemoveAll(dir)
		}
		return nil, fmt.Errorf("converter: %w", err)
	}

	maxWorkers := o.maxWorkers(len(endpoints))

	c := &Converter{
		opts:        o,
		p:           p,
		temp:        newTempSpace(dir, o.TempFileQuota),
		sem:         make(chan struct{}, maxWorkers),
		queue:       make(chan struct{}, o.QueueSize),
		maxWorkers:  maxWorkers,
		log:         o.Logger,
		ownsTemp:    owned,
		allowedDirs: resolveAllowedDirs(o.Limits.AllowedDirs),
	}
	// Batch/stream executor pools are the single admission gate for their
	// tasks; using run here would apply sem/queue a second time (B15).
	c.exec = c.runAdmitted
	return c, nil
}

// Close is idempotent. It stops the health machinery and closes every
// session. In-flight conversions are not waited on; their UNO calls fail with
// connection errors once the sessions close. Conversion and capability-query
// entry points return ErrClosed after Close; Metrics and Closed remain readable
// after Close.
func (c *Converter) Close() error {
	// Mark closed before tearing the pool down: a session Close can still run
	// while callers are entering, and they must see ErrClosed from checkOpen
	// rather than acquire a worker that is being shut down (B16).
	c.closed.Store(true)

	c.closeOnce.Do(func() {
		c.closeErr = c.p.Close()

		if c.ownsTemp {
			_ = os.RemoveAll(c.temp.dir)
		}
	})
	return c.closeErr
}

// Closed reports whether the converter has been closed.
func (c *Converter) Closed() bool { return c.closed.Load() }

// Capabilities returns the snapshot of a healthy worker's Runtime (FR-14,
// AC-005). It fails when the pool has no worker carrying a snapshot instead
// of returning a "capability unknown" instance (FR-04 refresh rule).
func (c *Converter) Capabilities(ctx context.Context) (*Capabilities, error) {
	if err := c.checkOpen(); err != nil {
		return nil, classify(OpCapabilities, "", err)
	}

	if err := ctx.Err(); err != nil {
		return nil, classify(OpCapabilities, "", err)
	}

	w, caps := c.p.Capabilities()
	if w == nil || caps == nil {
		return nil, classify(OpCapabilities, "", fmt.Errorf("%w: no worker with a capability snapshot", ErrWorkerUnavailable))
	}
	return capabilitiesView(w.Endpoint(), w.ConnectedAt(), caps), nil
}

// Runtime returns the Runtime identity of the connected LibreOffice (FR-14).
func (c *Converter) Runtime(ctx context.Context) (*RuntimeInfo, error) {
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	return &RuntimeInfo{
		ProductName: caps.ProductName, Version: caps.Version,
		BuildID: caps.BuildID, Platform: caps.Platform, Endpoint: caps.Endpoint,
	}, nil
}

// RefreshCapabilities rebuilds every non-removed worker's snapshot (FR-04
// explicit trigger; FR-09 rebuilds automatically after a reconnection).
func (c *Converter) RefreshCapabilities(ctx context.Context) error {
	if err := c.checkOpen(); err != nil {
		return classify(OpCapabilities, "", err)
	}

	if err := c.p.RefreshCapabilities(ctx); err != nil {
		return classify(OpCapabilities, "", err)
	}
	return nil
}

// Convert runs one conversion through the full FR-03 lifecycle. On failure
// the returned Result is populated as far as the task got, with Err set to
// the same *Error it returns.
func (c *Converter) Convert(ctx context.Context, req Request) (Result, error) {
	res := c.run(ctx, req)
	return res, res.Err
}

// checkOpen reports whether the converter is still usable. Conversion and
// capability-query entry points call it to fail fast with ErrClosed after Close.
func (c *Converter) checkOpen() error {
	if c.closed.Load() {
		return ErrClosed
	}
	return nil
}

// reportIOLeak counts and logs a non-cooperative IO callback that outlived its
// task deadline. The goroutine cannot be killed; observability is the bound.
func (c *Converter) reportIOLeak() {
	c.m.ioLeak()

	if c.log != nil {
		c.log.WarnContext(context.Background(), "converter: io callback outlived task deadline",
			"contract", "io.Reader/io.Writer must return promptly or honor ctx")
	}
}

// run bounds the task by the strictest of the three deadlines (A9), holds the
// MaxWorkers throttle and delegates to convert.
func (c *Converter) run(ctx context.Context, req Request) Result {
	c.m.taskStart()

	res := c.runTask(ctx, req)
	c.m.taskDone(&res)
	return res
}

// taskDeadline applies the closed check and derives the strictest per-task
// deadline. A non-nil result means the task failed before admission.
func (c *Converter) taskDeadline(ctx context.Context, req Request) (context.Context, context.CancelFunc, *Result) {
	if err := c.checkOpen(); err != nil {
		res := failedResult(req, classify(OpAcquire, req.Source, err))
		return nil, nil, &res
	}

	taskCtx, cancel, err := taskContext(ctx, req, c.opts.WorkerTimeout)
	if err != nil {
		res := failedResult(req, classify(OpAcquire, req.Source, err))
		return nil, nil, &res
	}

	if err := taskCtx.Err(); err != nil {
		cancel()

		res := failedResult(req, classify(OpAcquire, req.Source, err))
		return nil, nil, &res
	}

	return taskCtx, cancel, nil
}

// runTask is the run body without the metrics bookkeeping. It owns the
// single-task admission gate (running slot + bounded queue).
func (c *Converter) runTask(ctx context.Context, req Request) Result {
	taskCtx, cancel, failed := c.taskDeadline(ctx, req)
	if failed != nil {
		return *failed
	}
	defer cancel()

	// Take a running slot immediately when one is free; otherwise wait in the
	// bounded queue. A full queue fails fast instead of growing without bound
	// (design.md §10.4).
	select {
	case c.sem <- struct{}{}:
	default:
		select {
		case c.queue <- struct{}{}:
		default:
			return failedResult(req, classify(OpAcquire, req.Source, ErrQueueFull))
		}

		select {
		case <-taskCtx.Done():
			<-c.queue
			return failedResult(req, classify(OpAcquire, req.Source, taskCtx.Err()))
		case c.sem <- struct{}{}:
			<-c.queue
		}
	}

	defer func() { <-c.sem }()

	return c.convertWithRetry(taskCtx, req)
}

// runAdmitted is the executor used by batch/stream. It applies metrics and the
// same deadline rules as run but no sem/queue gate: those paths already bound
// in-flight work with an executor pool of workerLimit goroutines, so adding a
// second gate would be redundant (B15).
func (c *Converter) runAdmitted(ctx context.Context, req Request) Result {
	c.m.taskStart()
	res := c.convertWithoutAdmission(ctx, req)
	c.m.taskDone(&res)
	return res
}

// convertWithoutAdmission applies deadlines and conversion, nothing else.
func (c *Converter) convertWithoutAdmission(ctx context.Context, req Request) Result {
	taskCtx, cancel, failed := c.taskDeadline(ctx, req)
	if failed != nil {
		return *failed
	}
	defer cancel()

	return c.convertWithRetry(taskCtx, req)
}

func (c *Converter) convertWithRetry(ctx context.Context, req Request) Result {
	start := time.Now()

	res := c.convert(ctx, req, nil)
	for attempt := range c.opts.Retry.MaxAttempts {
		if !res.retryBeforeDispatch || ctx.Err() != nil {
			break
		}

		next := c.p.TryAcquire(res.Worker)
		if next == nil {
			break
		}

		c.m.taskRetries.Add(1)

		if attempt == 0 {
			c.m.tasksRetried.Add(1)
		}

		if c.log != nil {
			c.log.DebugContext(ctx, "replaying conversion before dispatch", "attempt", attempt+2)
		}

		res = c.convert(ctx, req, next)
		res.Duration = time.Since(start)
	}
	return res
}

// workerLimit is the single concurrency cap for batch/stream executor pools.
// Hand-built test Converters that omit maxWorkers fall back to the sem cap.
func (c *Converter) workerLimit() int {
	if c.maxWorkers > 0 {
		return c.maxWorkers
	}
	return cap(c.sem)
}

// taskContext derives the effective per-task deadline: the strictest of the
// caller's remaining context deadline, Request.Timeout (L2) and
// WorkerTimeout (L3). Cancellation of the parent stays attached.
func taskContext(ctx context.Context, req Request, workerTimeout time.Duration) (context.Context, context.CancelFunc, error) {
	deadline := time.Time{}
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}

	for _, d := range []time.Duration{req.Timeout, workerTimeout} {
		if d <= 0 {
			continue
		}

		if cand := time.Now().Add(d); deadline.IsZero() || cand.Before(deadline) {
			deadline = cand
		}
	}

	if deadline.IsZero() {
		cctx, cancel := context.WithCancel(ctx)
		return cctx, cancel, nil
	}

	if !time.Now().Before(deadline) {
		return nil, nil, context.DeadlineExceeded
	}

	cctx, cancel := context.WithDeadline(ctx, deadline)
	return cctx, cancel, nil
}

// failedResult builds the error result for a task that never started work.
// Nothing was dispatched, so the outcome is Canceled or Failed, never Unknown.
func failedResult(req Request, err *Error) Result {
	return Result{
		Source:      req.Source,
		Destination: req.Destination,
		Format:      uno.NormalizeFormat(req.Format),
		Err:         err,
		Status:      err.taskStatus(false),
	}
}
