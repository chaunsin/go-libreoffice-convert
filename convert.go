// Copyright (c) 2026-2027 chaunsin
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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/remote"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
)

// Capabilities is the runtime capability snapshot (design.md §15.2). It is the
// same immutable view the conversion path uses; no UNO types appear here.
type Capabilities = engine.Capabilities

// FilterView is one capability-table record.
type FilterView = engine.FilterView

// RuntimeInfo describes the connected LibreOffice runtime (FR-14). BuildID
// and Platform are populated from known runtime or deployment metadata.
type RuntimeInfo = engine.RuntimeInfo

// Converter owns a runtime and the shared conversion engine. Build it with New
// and release it with Close.
type Converter struct {
	cfg    Config
	rt     runtime.Runtime
	engine *engine.Converter

	// versionMu guards the snapshot returned by Version.
	versionMu   sync.RWMutex
	version     VersionInfo
	stopRefresh context.CancelFunc
	refreshDone chan struct{}

	closed    atomic.Bool
	closeOnce sync.Once
	// closeErr holds the first Close error so every call reports it (A8).
	closeErr error
}

// New validates the configuration, brings up the selected runtime, connects
// the engine through the runtime's transport and captures the LibreOffice
// version. Any failure releases the resources already acquired. Startup uses
// context.Background(); use NewWithContext to bound or cancel it.
func New(opts ...Option) (*Converter, error) {
	return NewWithContext(context.Background(), opts...)
}

// NewWithContext is New with a caller-supplied context that bounds and cancels
// startup: runtime Start, the engine's per-endpoint dial and the initial
// capabilities probe all honor ctx. On cancellation or deadline expiry it
// releases the resources already acquired and returns the resulting error.
func NewWithContext(ctx context.Context, opts ...Option) (*Converter, error) {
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

	if startErr := rt.Start(ctx); startErr != nil {
		_ = rt.Close()
		return nil, mapRuntimeError(cfg.Mode, startErr)
	}

	eng, err := buildEngine(ctx, &cfg, rt)
	if err != nil {
		_ = rt.Close()
		return nil, mapRuntimeError(cfg.Mode, err)
	}

	caps, err := eng.Capabilities(ctx)
	if err != nil {
		_ = eng.Close()
		_ = rt.Close()
		return nil, mapConverterError(err, "capabilities", "")
	}

	cfg.Remote.Endpoints = slices.Clone(cfg.Remote.Endpoints)
	client := &Converter{
		cfg:    cfg,
		rt:     rt,
		engine: eng,
	}
	client.applyRuntimeMetadata(caps)
	client.version = parseVersion(caps.Version, caps.BuildID)

	if cfg.CapabilityRefreshInterval > 0 {
		// The refresh loop must outlive this call's startup ctx; Close cancels
		// it through stopRefresh and waits for refreshDone (like the runtime's
		// supervision goroutine).
		refreshCtx, stopRefresh := context.WithCancel(context.Background())
		client.stopRefresh = stopRefresh

		client.refreshDone = make(chan struct{})
		go client.refreshCapabilitiesPeriodically(refreshCtx)
	}
	return client, nil
}

// Convert runs one conversion. Validation failures return a nil Result and a
// classified *Error; failures after dispatch return the partial Result together
// with the classified *Error. The cause chain is preserved for errors.Is /
// errors.As.
func (c *Converter) Convert(ctx context.Context, req *Request) (*Result, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "convert", "", engine.ErrClosed)
	}

	creq, err := req.toConverterRequest()
	if err != nil {
		return nil, err
	}

	cres, cerr := c.engine.Convert(ctx, creq)

	res := c.mapResult(req, &cres)
	if res.Err != nil {
		return res, res.Err
	}

	if cerr != nil {
		res.Err = mapConverterError(cerr, "convert", cres.Worker)
		return res, res.Err
	}
	return res, nil
}

// ConvertBatch converts every request through the identical Convert lifecycle.
// Results are equal length and same order; a failing item carries its error in
// Result.Err and does not stop the others. ctx cancellation stops dispatch:
// undelivered items carry the context error, while in-flight tasks are detached
// from cancellation and converge on their own deadline (the strictest of the
// caller's remaining deadline, Request.Timeout and WorkerTimeout). The returned
// error is non-nil only for wholesale unavailability (every item failed with
// SDK_CLOSED or WORKER_UNHEALTHY).
func (c *Converter) ConvertBatch(ctx context.Context, requests []*Request) ([]*Result, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "batch", "", engine.ErrClosed)
	}

	var (
		results = make([]*Result, len(requests))
		valid   = make([]int, 0, len(requests))
		creqs   = make([]engine.Request, 0, len(requests))
	)

	for i, req := range requests {
		creq, err := req.toConverterRequest()
		if err != nil {
			results[i] = c.invalidResult(req, err)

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
	for j := range cresults {
		results[valid[j]] = c.mapResult(requests[valid[j]], &cresults[j])
	}

	if aggErr != nil {
		return results, mapConverterError(aggErr, "batch", "")
	}

	return results, nil
}

// ConvertStream consumes requests from in and emits one Result per request in
// input order. Up to MaxWorkers + Prefetch items can await delivery, including
// results blocked by a slow predecessor. A failing item carries its error in
// Result.Err and never interrupts the stream; a request rejected by root
// validation skips execution and keeps its original error. Canceling ctx
// stops input and cancels running tasks. Closing in lets accepted items finish.
// The result channel closes after workers exit. A closed Converter yields
// exactly one Result carrying SDK_CLOSED, then closes the channel.
func (c *Converter) ConvertStream(ctx context.Context, in <-chan *Request) <-chan *Result {
	if c.closed.Load() {
		out := make(chan *Result, 1)
		out <- &Result{Err: newError(ErrClosed, "stream", "", engine.ErrClosed), Status: TaskFailed}

		close(out)

		return out
	}

	out := make(chan *Result)
	go engine.RunStream(ctx, c.engine, in, out, c.convertStreamItem)
	return out
}

// ConvertIter is the iter.Seq2 form of ConvertStream: it yields (Result, error)
// pairs in input order. Breaking out of the range loop cancels production,
// releasing workers and temporary files.
func (c *Converter) ConvertIter(ctx context.Context, in iter.Seq[*Request]) iter.Seq2[*Result, error] {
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

// Version returns the LibreOffice version captured when the Converter
// connected, refreshed by RefreshCapabilities.
func (c *Converter) Version() VersionInfo {
	c.versionMu.RLock()
	defer c.versionMu.RUnlock()

	return c.version
}

// Capabilities returns a healthy Worker's runtime capability snapshot.
func (c *Converter) Capabilities(ctx context.Context) (*Capabilities, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "capabilities", "", engine.ErrClosed)
	}

	caps, err := c.engine.Capabilities(ctx)
	if err != nil {
		return nil, mapConverterError(err, "capabilities", "")
	}

	c.applyRuntimeMetadata(caps)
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

	metadata := c.runtimeMetadata(info.Endpoint)
	if info.BuildID == "" {
		info.BuildID = metadata.BuildID
	}

	if info.Platform == "" {
		info.Platform = metadata.Platform
	}
	return info, nil
}

// RefreshCapabilities rebuilds every non-removed Worker's capability snapshot
// from the live runtime (FR-04 explicit trigger; reconnection also refreshes).
// It also refreshes the converter-wide snapshot returned by Version.
func (c *Converter) RefreshCapabilities(ctx context.Context) error {
	if c.closed.Load() {
		return newError(ErrClosed, "capabilities", "", engine.ErrClosed)
	}

	if err := c.engine.RefreshCapabilities(ctx); err != nil {
		return mapConverterError(err, "capabilities", "")
	}

	caps, err := c.Capabilities(ctx)
	if err != nil {
		return err
	}

	c.versionMu.Lock()
	c.version = parseVersion(caps.Version, caps.BuildID)
	c.versionMu.Unlock()
	return nil
}

// Close releases the engine and the runtime. It is idempotent: the first
// error, if any, is returned by every call. Standalone stops only the
// processes it started; Remote closes connections only.
func (c *Converter) Close() error {
	if c == nil {
		return nil
	}

	c.closeOnce.Do(func() {
		c.closed.Store(true)

		if c.stopRefresh != nil {
			c.stopRefresh()
		}

		var engErr, rtErr error
		if c.engine != nil {
			engErr = c.engine.Close()
		}

		if c.refreshDone != nil {
			<-c.refreshDone
		}

		if c.rt != nil {
			rtErr = c.rt.Close()
		}

		c.closeErr = errors.Join(engErr, rtErr)
	})
	return c.closeErr
}

func (c *Converter) refreshCapabilitiesPeriodically(ctx context.Context) {
	defer close(c.refreshDone)

	ticker := time.NewTicker(c.cfg.CapabilityRefreshInterval)
	defer ticker.Stop()

	timeout := c.cfg.Health.Timeout
	if timeout == 0 {
		timeout = engine.DefaultHealthTimeout
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(ctx, timeout)
			err := c.RefreshCapabilities(refreshCtx)

			cancel()

			if err != nil && ctx.Err() == nil {
				// Intentional degradation (5.3): log and keep serving the previous
				// capability snapshot until the next refresh tick.
				c.cfg.logger.WarnContext(ctx, "periodic capability refresh failed", "error", err)
			}
		}
	}
}

func (c *Converter) applyRuntimeMetadata(caps *Capabilities) {
	metadata := c.runtimeMetadata(caps.Endpoint)
	if caps.BuildID == "" {
		caps.BuildID = metadata.BuildID
	}

	if caps.Platform == "" {
		caps.Platform = metadata.Platform
	}
}

func (c *Converter) runtimeMetadata(endpoint string) RuntimeMetadata {
	if c.cfg.Mode == ModeStandalone {
		return c.cfg.Standalone.Metadata
	}

	for _, configured := range c.cfg.Remote.Endpoints {
		if strings.TrimSpace(configured.Address) == endpoint {
			return configured.Metadata
		}
	}
	return RuntimeMetadata{}
}

// invalidResult builds a failed Result for a request rejected by root-level
// validation before reaching the engine, preserving request metadata.
func (c *Converter) invalidResult(req *Request, err error) *Result {
	res := &Result{
		LibreOfficeVersion: c.Version(),
		Err:                err,
		Status:             TaskFailed,
	}
	if req != nil {
		res.InputPath = req.InputPath
		res.OutputPath = req.OutputPath
		res.InputFormat = req.InputFormat
		res.OutputFormat = req.OutputFormat
		res.FilterName = req.FilterName
	}
	return res
}

// convertStreamItem keeps validation failures in order without charging them
// to the engine's task counters or acquiring a LibreOffice worker.
func (c *Converter) convertStreamItem(ctx context.Context, req *Request, exec engine.Executor) *Result {
	creq, err := req.toConverterRequest()
	if err != nil {
		return c.invalidResult(req, err)
	}

	result := exec(ctx, creq)
	return c.mapResult(req, &result)
}

// mapResult builds a public Result from an engine result, classifying any
// per-task failure. It is the single mapper for Convert, ConvertBatch and
// ConvertStream/Iter. The original request supplies the input format and a
// fallback output format when the engine could not resolve one.
func (c *Converter) mapResult(req *Request, cres *engine.Result) *Result {
	var version VersionInfo
	if cres.Worker == "" {
		version = c.Version()
	} else {
		buildID := cres.BuildID
		if buildID == "" {
			buildID = c.runtimeMetadata(cres.Worker).BuildID
		}

		version = parseVersion(cres.Version, buildID)
	}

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
		LibreOfficeVersion: version,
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
			endpoints = append(endpoints, remote.Endpoint{ID: ep.ID, Address: ep.Address, Transport: ep.Transport})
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
func buildEngine(ctx context.Context, cfg *Config, rt runtime.Runtime) (*engine.Converter, error) {
	return engine.NewWithContext(ctx, engineOptions(cfg, rt)...)
}

// engineOptions translates the public Config and the active runtime into engine
// options. It is separate from buildEngine so tests can assert run-mode wiring
// (for example ProcessReady only for Standalone) without launching a process.
func engineOptions(cfg *Config, rt runtime.Runtime) []engine.Option {
	opts := []engine.Option{
		engine.WithEndpoints(rt.Endpoints()),
		engine.WithLogger(cfg.logger),
		engine.WithTransportDial(rt.Transport()),
		engine.WithRecycling(cfg.Pool.MaxTasksPerWorker, cfg.Pool.MaxWorkerLifetime),
		engine.WithRetryPolicy(cfg.Retry),
		engine.WithInteractionHandler(toInternalPolicy(cfg.interactionHandler)),
	}
	if cfg.Pool.MaxWorkers > 0 {
		opts = append(opts, engine.WithMaxWorkers(cfg.Pool.MaxWorkers))
	}

	// In Standalone mode non-RSS reconnects first wait for the managed process
	// to be ready (or supervision to stop) before spending
	// MaxAttempts/TotalWindow, and re-check readiness before subsequent dial
	// attempts under the fixed TotalWindow. ProcessReady is independent of
	// MaxMemoryBytes; Remote is not gated.
	if standaloneRuntime, ok := rt.(*standalone.Runtime); ok {
		if cfg.Pool.MaxMemoryBytes > 0 {
			limit := cfg.Pool.MaxMemoryBytes

			opts = append(opts, engine.WithMemoryRecycle(func(ctx context.Context, endpoint string) (func(context.Context) error, error) {
				return standaloneRuntime.RecycleAboveRSS(ctx, endpoint, limit)
			}))
		}

		opts = append(opts, engine.WithProcessReady(standaloneRuntime.WaitProcessReady))
	}

	if cfg.Pool.QueueSize > 0 {
		opts = append(opts, engine.WithQueueSize(cfg.Pool.QueueSize))
	}

	if cfg.Mode == ModeRemote {
		opts = append(opts, engine.WithRemoteFiles(cfg.Remote.TransferFiles, cfg.Remote.SharedPaths))
	}

	if cfg.Timeout.TaskTimeout > 0 {
		opts = append(opts, engine.WithWorkerTimeout(cfg.Timeout.TaskTimeout))
	}

	limits := cfg.Limits
	if !cfg.limitsSet && limits.MaxOutputSize == 0 {
		limits.MaxOutputSize = engine.DefaultMaxOutputSize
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

	if s.ExportWatchInterval > 0 {
		opts = append(opts, engine.WithExportWatchInterval(s.ExportWatchInterval))
	}

	if h := cfg.Health; h != (HealthConfig{}) {
		interval, timeout, failures := h.Interval, h.Timeout, h.Failures
		if interval == 0 {
			interval = engine.DefaultHealthInterval
		}

		if timeout == 0 {
			timeout = engine.DefaultHealthTimeout
		}

		if failures == 0 {
			failures = engine.DefaultHealthFailures
		}

		opts = append(opts, engine.WithHealthCheck(interval, timeout, failures))
	}

	if cfg.Reconnect != (ReconnectPolicy{}) {
		opts = append(opts, engine.WithReconnectPolicy(engine.ReconnectPolicy(cfg.Reconnect)))
	}

	return opts
}
