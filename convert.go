// Copyright (c) 2024-2026 chaunsin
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
	"sync"
	"sync/atomic"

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
		return nil, mapConverterError(err, "")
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
		return res, mapConverterError(cerr, cres.Worker)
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
			results[i] = &Result{InputPath: inputPathOf(req), Err: err}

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
		return results, mapConverterError(aggErr, "")
	}

	return results, nil
}

// ConvertStream consumes requests from in and emits one Result per request in
// input order, applying backpressure. A failing item carries its error in
// Result.Err and never interrupts the stream. Canceling ctx stops production;
// closing in ends the stream. The result channel is closed when production ends.
func (c *Converter) ConvertStream(ctx context.Context, in <-chan *Request) <-chan *Result {
	out := make(chan *Result)
	if c.closed.Load() {
		close(out)

		return out
	}

	creqs := make(chan engine.Request)

	go func() {
		defer close(creqs)

		for req := range in {
			creq, err := toConverterRequest(req)
			if err != nil {
				// An invalid request still occupies its slot so output order
				// matches input order. Preserve the paths so the failed item's
				// Result identifies the input; the engine rejects the missing
				// format/filter and surfaces a per-item Result.Err.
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
	}()

	go func() {
		defer close(out)

		for cres := range c.engine.ConvertStream(ctx, creqs) {
			select {
			case out <- c.mapResult(nil, cres):
			case <-ctx.Done():
				return
			}
		}
	}()

	return out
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
		return mapConverterError(err, "")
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
		return nil, mapConverterError(err, "")
	}
	return caps, nil
}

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
		Size:               cres.Size,
		Duration:           cres.Duration,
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
		res.Err = mapConverterError(cres.Err, cres.Worker)
	}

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
	return nil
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
		})
	case ModeRemote:
		r := cfg.Remote

		endpoints := make([]remote.Endpoint, 0, len(r.Endpoints))
		for _, ep := range r.Endpoints {
			endpoints = append(endpoints, remote.Endpoint{ID: ep.ID, Network: ep.Network, Address: ep.Address})
		}
		return remote.New(remote.Config{
			Endpoints:      endpoints,
			SSH:            r.SSH,
			Transport:      r.Transport,
			ConnectTimeout: r.ConnectTimeout,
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

	return engine.New(opts...)
}
