// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package loconvert is the root public SDK for LibreOffice document conversion
// (docs/design.md §8). It selects a run mode — Standalone (the SDK starts and
// manages local LibreOffice processes) or Remote (the SDK tunnels to separately
// deployed processes) — and reuses the same UNO/URP conversion engine for both.
//
// The conversion engine, worker pool and UNO/URP protocol live in internal/
// packages; this root package is the public SDK surface and keeps UNO types out
// of it. The transport package stays public for custom transports.
package loconvert

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/remote"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// Capabilities is the runtime capability snapshot (design.md §15.2). It is the
// same immutable view the conversion path uses; no UNO types appear here.
type Capabilities = engine.Capabilities

// FilterView is one capability-table record.
type FilterView = engine.FilterView

// RuntimeInfo describes the connected LibreOffice runtime (FR-14). BuildID
// and Platform stay empty until a stable remote source is confirmed (M2):
// client-local installation facts must not be presented as remote truth.
type RuntimeInfo = engine.RuntimeInfo

// Metrics is the cumulative counter snapshot (AC-030): task counts, staging
// accounting and live temp-file state. Pure values, no UNO types.
type Metrics = engine.Metrics

// Converter owns a runtime and the shared conversion engine. Build it with New
// and release it with Close.
type Converter struct {
	cfg     Config
	rt      runtime.Runtime
	engine  *engine.Converter
	version VersionInfo

	closed    atomic.Bool
	closeOnce sync.Once
}

// New validates the configuration, brings up the selected runtime, connects
// the engine through the runtime's transport and captures the LibreOffice
// version. Any failure releases the resources already acquired.
func New(opts ...Option) (*Converter, error) {
	var cfg Config
	for _, opt := range opts {
		opt(&cfg)
	}

	if cfg.logger == nil {
		cfg.logger = slog.Default()
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	rt, err := buildRuntime(&cfg)
	if err != nil {
		return nil, mapRuntimeError(cfg.Mode, err)
	}

	ctx := context.Background()
	if startErr := rt.Start(ctx); startErr != nil {
		_ = rt.Close()
		return nil, mapRuntimeError(cfg.Mode, startErr)
	}

	eng, err := buildEngine(&cfg, rt)
	if err != nil {
		_ = rt.Close()
		return nil, newError(ErrUNOConnect, "runtime", "", err)
	}

	caps, err := eng.Capabilities(ctx)
	if err != nil {
		_ = eng.Close()
		_ = rt.Close()
		return nil, mapConverterError(err, "capabilities", "")
	}

	return &Converter{
		cfg:     cfg,
		rt:      rt,
		engine:  eng,
		version: parseVersion(caps.Version, caps.BuildID),
	}, nil
}

// Convert runs one conversion. On failure it returns the partial Result and a
// classified *Error; the cause chain is preserved for errors.Is / errors.As.
func (c *Converter) Convert(ctx context.Context, req *Request) (*Result, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "convert", "", engine.ErrClosed)
	}

	creq, err := toConverterRequest(req)
	if err != nil {
		return nil, err
	}

	cres, cerr := c.engine.Convert(ctx, creq)

	res := c.mapResult(req, cres)
	if cerr != nil {
		return res, mapConverterError(cerr, "convert", cres.Worker)
	}
	return res, nil
}

// ConvertBatch converts every request through the identical Convert lifecycle.
// Results are equal length and same order; a failing item carries its error in
// Result.Err and does not stop the others. The returned error is non-nil only
// for wholesale unavailability (every item CLOSED or WORKER_UNAVAILABLE).
func (c *Converter) ConvertBatch(ctx context.Context, requests []*Request) ([]*Result, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "batch", "", engine.ErrClosed)
	}

	results := make([]*Result, len(requests))
	valid := make([]int, 0, len(requests))
	creqs := make([]engine.Request, 0, len(requests))

	for i, req := range requests {
		creq, err := toConverterRequest(req)
		if err != nil {
			results[i] = &Result{InputPath: inputPathOf(req), Err: err, Status: TaskFailed}

			continue
		}

		valid = append(valid, i)
		creqs = append(creqs, creq)
	}

	// A batch with no valid request needs no worker; every Result already
	// carries its validation error in input order.
	if len(creqs) == 0 {
		return results, nil
	}

	cresults, aggErr := c.engine.ConvertBatch(ctx, creqs)
	for j, cres := range cresults {
		results[valid[j]] = c.mapResult(requests[valid[j]], cres)
	}

	if aggErr != nil {
		return results, mapConverterError(aggErr, "batch", "")
	}

	return results, nil
}

// ConvertStream consumes requests from in and emits one Result per request in
// input order, applying backpressure. A failing item carries its error in
// Result.Err and never interrupts the stream; a request rejected by root
// validation keeps that original error. Canceling ctx stops production and
// releases the input pump; closing in ends the stream. The result channel is
// closed when production ends. A closed Converter yields exactly one Result
// carrying SDK_CLOSED, then closes the channel.
func (c *Converter) ConvertStream(ctx context.Context, in <-chan *Request) <-chan *Result {
	if c.closed.Load() {
		out := make(chan *Result, 1)
		out <- &Result{Err: newError(ErrClosed, "stream", "", engine.ErrClosed), Status: TaskFailed}

		close(out)

		return out
	}

	out := make(chan *Result)
	creqs := make(chan engine.Request)
	slots := &streamSlots{}

	go func() {
		defer close(creqs)

		for {
			select {
			case <-ctx.Done():
				return
			case req, ok := <-in:
				if !ok {
					return
				}

				creq, err := toConverterRequest(req)
				// Every input slot occupies one engine result so output order
				// matches input order. Invalid requests still go through the
				// engine (which rejects the empty format/filter); the slot
				// queue restores the original validation error below.
				slots.push(streamSlot{req: req, err: err})

				if err != nil {
					creq = engine.Request{}
					if req != nil {
						creq.Source = req.InputPath
						creq.Destination = req.OutputPath
					}
				}

				select {
				case creqs <- creq:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	go func() {
		defer close(out)

		for cres := range c.engine.ConvertStream(ctx, creqs) {
			slot := slots.pop()

			res := c.mapResult(slot.req, cres)
			if slot.err != nil {
				res.Err = slot.err
				res.Status = TaskFailed
			}

			select {
			case out <- res:
			case <-ctx.Done():
				return
			}
		}
	}()

	return out
}

// streamSlot records one input request and its root validation error so the
// stream consumer can restore the original error on the matching result.
type streamSlot struct {
	req *Request
	err error
}

// streamSlots is the FIFO of input slots. The producer pushes before
// forwarding the request, so the consumer's pop (after the engine result
// arrives) always sees the matching slot.
type streamSlots struct {
	mu    sync.Mutex
	slots []streamSlot
}

func (q *streamSlots) push(s streamSlot) {
	q.mu.Lock()
	q.slots = append(q.slots, s)
	q.mu.Unlock()
}

func (q *streamSlots) pop() streamSlot {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.slots) == 0 {
		return streamSlot{}
	}

	s := q.slots[0]
	q.slots = q.slots[1:]

	return s
}

// ConvertIter is the iter.Seq2 form of ConvertStream: it yields (Result, error)
// pairs in input order. Breaking out of the range loop cancels production,
// releasing workers and temporary files.
func (c *Converter) ConvertIter(ctx context.Context, in func(yield func(*Request) bool)) iter.Seq2[*Result, error] {
	return func(yield func(*Result, error) bool) {
		iterCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		requests := make(chan *Request)

		go func() {
			defer close(requests)

			in(func(r *Request) bool {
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

// HealthCheck reports whether a healthy Worker is reachable. It fails when the
// pool has no usable Worker rather than reporting a degraded instance.
func (c *Converter) HealthCheck(ctx context.Context) error {
	if c.closed.Load() {
		return newError(ErrClosed, "health", "", engine.ErrClosed)
	}

	if _, err := c.engine.Capabilities(ctx); err != nil {
		return mapConverterError(err, "health", "")
	}
	return nil
}

// Version returns the LibreOffice version captured when the Converter connected.
func (c *Converter) Version() VersionInfo { return c.version }

// Capabilities returns a healthy Worker's runtime capability snapshot.
func (c *Converter) Capabilities(ctx context.Context) (*Capabilities, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "capabilities", "", engine.ErrClosed)
	}

	caps, err := c.engine.Capabilities(ctx)
	if err != nil {
		return nil, mapConverterError(err, "capabilities", "")
	}
	return caps, nil
}

// Runtime returns the identity of the connected LibreOffice runtime (FR-14).
func (c *Converter) Runtime(ctx context.Context) (*RuntimeInfo, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "runtime", "", engine.ErrClosed)
	}

	info, err := c.engine.Runtime(ctx)
	if err != nil {
		return nil, mapConverterError(err, "runtime", "")
	}
	return info, nil
}

// RefreshCapabilities rebuilds every non-removed Worker's capability snapshot
// from the live runtime (FR-04 explicit trigger; reconnection also refreshes).
func (c *Converter) RefreshCapabilities(ctx context.Context) error {
	if c.closed.Load() {
		return newError(ErrClosed, "capabilities", "", engine.ErrClosed)
	}

	if err := c.engine.RefreshCapabilities(ctx); err != nil {
		return mapConverterError(err, "capabilities", "")
	}
	return nil
}

// Metrics returns the cumulative counter snapshot (AC-030). It remains
// readable after Close so callers can report final resource usage.
func (c *Converter) Metrics() Metrics { return c.engine.Metrics() }

// Close releases the engine and the runtime. It is idempotent. Standalone
// stops only the processes it started; Remote closes connections only.
func (c *Converter) Close() error {
	var err error

	c.closeOnce.Do(func() {
		c.closed.Store(true)
		err = errors.Join(c.engine.Close(), c.rt.Close())
	})
	return err
}

// mapResult builds a public Result from an engine result, classifying any
// per-task failure. It is the single mapper for Convert, ConvertBatch and
// ConvertStream/Iter. req may be nil for stream/iter, where the engine result
// already carries the source and destination paths; when present it supplies
// the authoritative input paths and InputFormat.
func (c *Converter) mapResult(req *Request, cres engine.Result) *Result {
	res := &Result{
		InputPath:          cres.Source,
		OutputPath:         cres.Destination,
		OutputFormat:       cres.Format,
		FilterName:         cres.FilterName,
		Size:               cres.Size,
		Duration:           cres.Duration,
		LoadDuration:       cres.LoadDuration,
		ExportDuration:     cres.ExportDuration,
		OutputValidated:    cres.OutputValidated,
		WorkerID:           cres.Worker,
		LibreOfficeVersion: c.version,
	}

	if req != nil {
		res.InputFormat = req.InputFormat
		if res.OutputFormat == "" {
			res.OutputFormat = req.OutputFormat
		}
	}

	if cres.Err != nil {
		res.Err = mapConverterError(cres.Err, "convert", cres.Worker)
	}

	res.Status = taskStatusOf(cres.Status)

	return res
}

func inputPathOf(req *Request) string {
	if req == nil {
		return ""
	}

	return req.InputPath
}

func (c *Config) validate() error {
	switch c.Mode {
	case ModeStandalone, ModeRemote:
	default:
		return newError(ErrInvalidConfig, "config", "", fmt.Errorf("unknown mode %d", c.Mode))
	}

	if c.Standalone.WorkerCount < 0 || c.Pool.MaxWorkers < 0 || c.Pool.QueueSize < 0 ||
		c.Pool.MaxTasksPerWorker < 0 || c.Pool.MaxWorkerLifetime < 0 || c.Timeout.TaskTimeout < 0 {
		return newError(ErrInvalidConfig, "config", "", errors.New("worker counts, queue size, recycling thresholds and timeouts must be >= 0"))
	}

	if err := c.validateTuning(); err != nil {
		return newError(ErrInvalidConfig, "config", "", err)
	}
	return nil
}

// Engine defaults mirrored for root-side fail-fast validation and limit
// resolution (internal/engine defaultOptions).
const (
	defaultMaxOutputSize    int64         = 512 << 20
	defaultStreamBufferSize               = 64 << 10
	defaultMaxBufferSize                  = 8 << 20
	defaultHealthInterval   time.Duration = 10 * time.Second
	defaultHealthTimeout    time.Duration = 5 * time.Second
	defaultHealthFailures                 = 3
)

// validateTuning checks the limits, streaming, health and reconnect fields
// with the same rules the engine applies, so illegal values fail New with
// INVALID_CONFIG instead of a misclassified connect error.
func (c *Config) validateTuning() error {
	if c.Limits.MaxInputSize < 0 || c.Limits.MaxOutputSize < 0 {
		return errors.New("size limits must be >= 0")
	}

	for _, dir := range c.Limits.AllowedDirs {
		if strings.TrimSpace(dir) == "" {
			return errors.New("allowed directories must not be empty")
		}
	}

	s := c.Stream
	if s.BufferSize < 0 || s.SpillThreshold < 0 || s.MaxTempFileSize < 0 || s.TempFileQuota < 0 || s.Prefetch < 0 {
		return errors.New("stream settings must be >= 0")
	}

	buffer := s.BufferSize
	if buffer == 0 {
		buffer = defaultStreamBufferSize
	}

	if buffer > defaultMaxBufferSize {
		return fmt.Errorf("stream buffer size must be <= %d bytes", defaultMaxBufferSize)
	}

	if s.SpillThreshold > 0 && s.SpillThreshold < int64(buffer) {
		return errors.New("spill threshold must be >= stream buffer size")
	}

	if s.Prefetch > c.maxWorkers() {
		return fmt.Errorf("stream prefetch must be between 1 and %d", c.maxWorkers())
	}

	if c.Health.Interval < 0 || c.Health.Timeout < 0 || c.Health.Failures < 0 {
		return errors.New("health check tuning must be >= 0")
	}

	p := c.Reconnect
	if p != (ReconnectPolicy{}) {
		if p.MaxAttempts < 1 {
			return errors.New("reconnect attempts must be >= 1")
		}

		if p.InitialInterval <= 0 {
			return errors.New("reconnect initial interval must be positive")
		}

		if p.BackoffFactor < 1 {
			return errors.New("reconnect backoff factor must be >= 1")
		}

		if p.MaxInterval < p.InitialInterval {
			return errors.New("reconnect max interval must be >= initial interval")
		}

		if p.TotalWindow <= 0 {
			return errors.New("reconnect total window must be positive")
		}
	}

	return nil
}

// maxWorkers resolves the effective concurrency cap the same way the engine
// does: MaxWorkers when set, otherwise one worker per endpoint.
func (c *Config) maxWorkers() int {
	if c.Pool.MaxWorkers > 0 {
		return c.Pool.MaxWorkers
	}

	n := c.Standalone.WorkerCount
	if c.Mode == ModeRemote {
		n = len(c.Remote.Endpoints)
	}
	return max(n, 1)
}

func buildRuntime(cfg *Config) (runtime.Runtime, error) {
	switch cfg.Mode {
	case ModeStandalone:
		s := cfg.Standalone
		return standalone.New(standalone.Config{
			Executable:      s.Executable,
			WorkerCount:     s.WorkerCount,
			RuntimeDir:      s.RuntimeDir,
			ProfileDir:      s.ProfileDir,
			StartupTimeout:  s.StartupTimeout,
			ShutdownTimeout: s.ShutdownTimeout,
			RestartLimit:    s.RestartLimit,
			RestartBackoff:  s.RestartBackoff,
			Logger:          cfg.logger,
		})
	case ModeRemote:
		r := cfg.Remote

		endpoints := make([]remote.Endpoint, 0, len(r.Endpoints))
		for _, ep := range r.Endpoints {
			endpoints = append(endpoints, remote.Endpoint{ID: ep.ID, Address: ep.Address})
		}
		return remote.New(remote.Config{
			Endpoints: endpoints,
			SSH:       r.SSH,
			Transport: r.Transport,
		})
	default:
		return nil, fmt.Errorf("loconvert: unknown mode %d", cfg.Mode)
	}
}

// buildEngine wires the runtime's transport into the shared engine through the
// pool dial seam, so both run modes use the identical UNO bridge and conversion
// path (design.md §5.1).
func buildEngine(cfg *Config, rt runtime.Runtime) (*engine.Converter, error) {
	tr := rt.Transport()
	dial := func(ctx context.Context, endpoint string, log *slog.Logger) (worker.Session, error) {
		conn, err := tr.DialContext(ctx, "tcp", endpoint)
		if err != nil {
			return nil, err
		}
		return worker.NewUnoSessionConn(ctx, conn, log)
	}

	opts := []engine.Option{
		engine.WithEndpoints(rt.Endpoints()),
		engine.WithLogger(cfg.logger),
		engine.WithPoolDial(dial),
		engine.WithRecycling(cfg.Pool.MaxTasksPerWorker, cfg.Pool.MaxWorkerLifetime),
	}
	if cfg.Pool.MaxWorkers > 0 {
		opts = append(opts, engine.WithMaxWorkers(cfg.Pool.MaxWorkers))
	}

	if cfg.Pool.QueueSize > 0 {
		opts = append(opts, engine.WithQueueSize(cfg.Pool.QueueSize))
	}

	if cfg.Timeout.TaskTimeout > 0 {
		opts = append(opts, engine.WithWorkerTimeout(cfg.Timeout.TaskTimeout))
	}

	limits := cfg.Limits
	if !cfg.limitsSet && limits.MaxOutputSize == 0 {
		limits.MaxOutputSize = defaultMaxOutputSize
	}

	opts = append(opts, engine.WithLimits(limits.MaxInputSize, limits.MaxOutputSize, limits.AllowedDirs...))

	s := cfg.Stream
	if s.BufferSize > 0 {
		opts = append(opts, engine.WithStreamBufferSize(s.BufferSize))
	}

	if s.SpillThreshold > 0 {
		opts = append(opts, engine.WithSpillThreshold(s.SpillThreshold))
	}

	if s.MaxTempFileSize > 0 {
		opts = append(opts, engine.WithMaxTempFileSize(s.MaxTempFileSize))
	}

	if s.TempFileQuota > 0 {
		opts = append(opts, engine.WithTempFileQuota(s.TempFileQuota))
	}

	if s.Prefetch > 0 {
		opts = append(opts, engine.WithStreamPrefetch(s.Prefetch))
	}

	if s.TempDir != "" {
		opts = append(opts, engine.WithTempDir(s.TempDir))
	}

	if h := cfg.Health; h != (HealthConfig{}) {
		interval, timeout, failures := h.Interval, h.Timeout, h.Failures
		if interval == 0 {
			interval = defaultHealthInterval
		}

		if timeout == 0 {
			timeout = defaultHealthTimeout
		}

		if failures == 0 {
			failures = defaultHealthFailures
		}

		opts = append(opts, engine.WithHealthCheck(interval, timeout, failures))
	}

	if p := cfg.Reconnect; p != (ReconnectPolicy{}) {
		opts = append(opts, engine.WithReconnectPolicy(worker.ReconnectPolicy{
			MaxAttempts:     p.MaxAttempts,
			InitialInterval: p.InitialInterval,
			BackoffFactor:   p.BackoffFactor,
			MaxInterval:     p.MaxInterval,
			TotalWindow:     p.TotalWindow,
		}))
	}

	return engine.New(opts...)
}
