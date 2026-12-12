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
	"net"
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
// and Platform stay empty until a stable remote source is confirmed (M2):
// client-local installation facts must not be presented as remote truth.
type RuntimeInfo = engine.RuntimeInfo

// Metrics is the cumulative counter snapshot (AC-030): task counts, staging
// accounting and live temp-file state. Pure values, no UNO types.
type Metrics = engine.Metrics

// Converter owns a runtime and the shared conversion engine. Build it with New
// and release it with Close.
type Converter struct {
	cfg    Config
	rt     runtime.Runtime
	engine *engine.Converter

	// versionMu guards version: RefreshCapabilities replaces the snapshot
	// while Version and mapResult may read it concurrently.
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
		return nil, mapRuntimeBuildError(cfg.Mode, err)
	}

	if startErr := rt.Start(ctx); startErr != nil {
		_ = rt.Close()
		return nil, mapRuntimeError(cfg.Mode, startErr)
	}

	eng, err := buildEngine(ctx, &cfg, rt)
	if err != nil {
		_ = rt.Close()
		return nil, mapEngineBuildError(cfg.Mode, err)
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
		var refreshCtx context.Context

		refreshCtx, client.stopRefresh = context.WithCancel(context.Background())

		client.refreshDone = make(chan struct{})
		go client.refreshCapabilitiesPeriodically(refreshCtx)
	}
	return client, nil
}

// Convert runs one conversion. On failure it returns the partial Result and a
// classified *Error; the cause chain is preserved for errors.Is / errors.As.
func (c *Converter) Convert(ctx context.Context, req *Request) (*Result, error) {
	if c.closed.Load() {
		return nil, newError(ErrClosed, "convert", "", engine.ErrClosed)
	}

	creq, err := req.toConverterRequest()
	if err != nil {
		return nil, err
	}

	cres, cerr := c.engine.Convert(ctx, creq)

	res := c.mapResult(req, cres)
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
// error is non-nil only for wholesale unavailability (every item CLOSED or
// WORKER_UNAVAILABLE).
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
// validation is returned directly without entering the engine. Canceling ctx
// stops production and releases the input pump; closing in ends the stream. The
// result channel is closed when production ends. A closed Converter yields
// exactly one Result carrying SDK_CLOSED, then closes the channel.
func (c *Converter) ConvertStream(ctx context.Context, in <-chan *Request) <-chan *Result {
	if c.closed.Load() {
		out := make(chan *Result, 1)
		out <- &Result{Err: newError(ErrClosed, "stream", "", engine.ErrClosed), Status: TaskFailed}

		close(out)

		return out
	}

	var (
		out       = make(chan *Result)
		creqs     = make(chan engine.Request)
		invalidCh = make(chan taggedStreamResult)
		slots     = &streamSlots{}
	)

	go func() {
		defer close(creqs)
		defer close(invalidCh)

		for seq := 0; ; seq++ {
			select {
			case <-ctx.Done():
				return
			case req, ok := <-in:
				if !ok {
					return
				}

				creq, err := req.toConverterRequest()
				if err != nil {
					select {
					case invalidCh <- taggedStreamResult{seq: seq, res: c.invalidResult(req, err)}:
					case <-ctx.Done():
						return
					}

					continue
				}

				// Record the slot before sending to creqs so the consumer
				// always finds the matching request even if the engine finishes
				// concurrently.
				slots.push(streamSlot{seq: seq, req: req})

				select {
				case creqs <- creq:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	engOut := c.engine.ConvertStream(ctx, creqs)

	go func() {
		defer close(out)

		var (
			next     = 0
			buf      = make(map[int]*Result)
			canceled = false
			invOpen  = true
			engOpen  = true
		)

		for invOpen || engOpen {
			var (
				invCh <-chan taggedStreamResult
				engCh <-chan engine.Result
			)

			if invOpen {
				invCh = invalidCh
			}

			if engOpen {
				engCh = engOut
			}

			select {
			case item, ok := <-invCh:
				if !ok {
					invOpen = false
					continue
				}

				if !canceled {
					buf[item.seq] = item.res
				}
			case cres, ok := <-engCh:
				if !ok {
					engOpen = false
					continue
				}

				slot := slots.pop()
				if !canceled {
					buf[slot.seq] = c.mapResult(slot.req, cres)
				}
			}

			for !canceled {
				res, ok := buf[next]
				if !ok {
					break
				}

				delete(buf, next)
				next++

				select {
				case out <- res:
				case <-ctx.Done():
					// Keep draining invalidCh and engOut until closed so the
					// upstream engine stream never blocks on an unread channel.
					canceled = true

					clear(buf)
				}
			}
		}
	}()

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
// It also refreshes the version snapshot returned by Version and carried in
// Result.LibreOfficeVersion, so reconnecting to a different LO build does not
// leave a stale version behind (A7).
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

// Metrics returns the cumulative counter snapshot (AC-030). It remains
// readable after Close so callers can report final resource usage.
func (c *Converter) Metrics() Metrics {
	if c == nil || c.engine == nil {
		return Metrics{}
	}
	return c.engine.Metrics()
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

// mapResult builds a public Result from an engine result, classifying any
// per-task failure. It is the single mapper for Convert, ConvertBatch and
// ConvertStream/Iter. req may be nil for stream/iter, where the engine result
// already carries the source and destination paths; when present it supplies
// the authoritative input paths and InputFormat.
func (c *Converter) mapResult(req *Request, cres engine.Result) *Result {
	c.versionMu.RLock()
	version := c.version
	c.versionMu.RUnlock()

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

	if standaloneRuntime, ok := rt.(*standalone.Runtime); ok && cfg.Pool.MaxMemoryBytes > 0 {
		limit := cfg.Pool.MaxMemoryBytes

		opts = append(opts, engine.WithMemoryRecycle(func(ctx context.Context, endpoint string) (bool, error) {
			return standaloneRuntime.RecycleAboveRSS(ctx, endpoint, limit)
		}))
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

	if p := cfg.Reconnect; p != (ReconnectPolicy{}) {
		opts = append(opts, engine.WithReconnectPolicy(engine.ReconnectPolicy{
			MaxAttempts:     p.MaxAttempts,
			InitialInterval: p.InitialInterval,
			BackoffFactor:   p.BackoffFactor,
			MaxInterval:     p.MaxInterval,
			TotalWindow:     p.TotalWindow,
		}))
	}

	return engine.NewWithContext(ctx, opts...)
}

func mapRuntimeBuildError(mode Mode, err error) *Error {
	if code, ok := startupCode(err); ok {
		return newError(code, "runtime", "", err)
	}

	if mode == ModeRemote && strings.HasPrefix(err.Error(), "remote: ") {
		return newError(ErrInvalidConfig, "config", "", err)
	}

	return mapRuntimeError(mode, err)
}

func mapEngineBuildError(mode Mode, err error) *Error {
	if code, ok := startupCode(err); ok {
		return newError(code, "runtime", "", err)
	}

	if errors.Is(err, engine.ErrInvalidRequest) || isEngineConfigError(err) {
		return newError(ErrInvalidConfig, "config", "", err)
	}

	return mapRuntimeError(mode, err)
}

func isEngineConfigError(err error) bool {
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return false
	}

	msg := err.Error()
	return !strings.Contains(msg, "pool: dial ") && !strings.HasPrefix(msg, "converter: create temp dir:")
}

type taggedStreamResult struct {
	seq int
	res *Result
}

// streamSlot records one valid input request and its monotonic sequence number
// so the stream consumer can match the engine's FIFO results back to their
// original sequence position.
type streamSlot struct {
	seq int
	req *Request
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
	q.slots[0] = streamSlot{}
	q.slots = q.slots[1:]

	return s
}
