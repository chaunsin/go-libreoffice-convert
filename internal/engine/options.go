// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// ReconnectPolicy is the reconnect tuning shared with the public SDK. The
// alias lets the root package configure reconnection without importing
// internal/worker directly (C2).
type ReconnectPolicy = worker.ReconnectPolicy

// MaxTaskRetries bounds opt-in task replay independently of worker reconnects.
const MaxTaskRetries = 3

// RetryPolicy bounds task retries before any document operation is dispatched.
type RetryPolicy struct {
	// MaxAttempts counts additional attempts. Zero disables task replay.
	MaxAttempts int
}

// Limits are the optional security caps (FR-12 / A11). MaxInputSize treats 0
// as unlimited; MaxOutputSize defaults to a conservative cap and 0 disables it
// explicitly. The directory whitelist is off by default and only applies to
// path-based Request.Source / Request.Destination.
type Limits struct {
	// MaxInputSize caps the input file size in bytes before any URP call.
	MaxInputSize int64
	// MaxOutputSize caps the export size in bytes, enforced while LibreOffice
	// writes the export and again at validation. Defaults to 512MiB; set 0 to
	// disable the cap explicitly.
	MaxOutputSize int64
	// AllowedDirs is the optional path whitelist. Paths are compared after
	// normalization and symlink resolution.
	AllowedDirs []string
}

// Options is the converter configuration after option application. Use the
// With* functions or set fields directly; New validates the result (FR-02 /
// AC-013: every configuration error is reported by New, never deferred to the
// first conversion).
type Options struct {
	// Endpoints are the URP endpoints, one Worker each. WithEndpoint and
	// WithEndpoints are mutually exclusive.
	Endpoints []string
	// MaxWorkers caps concurrent conversions; defaults to the endpoint count.
	MaxWorkers int
	// QueueSize bounds the number of tasks waiting for a free Worker. When the
	// queue is full Convert fails fast with ErrQueueFull instead of growing
	// without bound (design.md §10.4). Defaults to 1024.
	QueueSize int
	// MaxTasksPerWorker recycles a Worker connection after this many tasks;
	// zero disables the count threshold (design.md §19).
	MaxTasksPerWorker int
	// MaxWorkerLifetime recycles a Worker connection once it reaches this age;
	// zero disables the lifetime threshold (design.md §19).
	MaxWorkerLifetime time.Duration
	// WorkerTimeout is the L3 per-task deadline; combined with the L1 context
	// and the L2 Request.Timeout the effective deadline is the strictest of
	// the three (FR-12 / A9). Defaults to 90s.
	WorkerTimeout time.Duration
	// ExportWatchInterval is the initial gap between Stat polls of a remote
	// export. It backs off exponentially while the file is stable; active
	// growth returns to this interval. Defaults to 100ms, minimum 1ms (B7).
	ExportWatchInterval time.Duration
	// ReconnectPolicy configures FR-09 reconnection. A zero ReconnectPolicy
	// is replaced by worker.DefaultReconnectPolicy during validation.
	ReconnectPolicy worker.ReconnectPolicy
	// Retry is opt-in and independent of worker reconnection.
	Retry          RetryPolicy
	RecycleProcess func(context.Context, string) (func(context.Context) error, error)
	// ProcessReady is an internal Standalone pre-dial gate for non-RSS
	// reconnects (restart == nil: unexpected disconnects, health-check failures
	// and MaxTasksPerWorker/MaxWorkerLifetime recycling). It is not exposed on
	// the public loconvert.Config and defaults to nil (disabled, e.g. Remote).
	ProcessReady  func(context.Context, string) error
	TransferFiles bool
	SharedPaths   []SharedPath
	// Logger receives structured logs (FR-15). Defaults to slog.Default().
	Logger *slog.Logger
	// Limits hold the optional security caps.
	Limits Limits

	// StreamBufferSize is the staging/copy chunk size in bytes. Defaults to
	// 64KiB.
	StreamBufferSize int
	// MaxBufferSize is the upper bound for StreamBufferSize. Defaults to 8MiB.
	MaxBufferSize int
	// SpillThreshold is the byte count above which staged input counts as an
	// L3 spill (FR-20). Defaults to 8MiB.
	SpillThreshold int64
	// MaxTempFileSize caps a single staging file. Defaults to 256MiB.
	MaxTempFileSize int64
	// TempFileQuota is the total staging bytes all tasks may hold at once;
	// over-quota tasks wait (backpressure) instead of growing unbounded.
	// Defaults to 1GiB.
	TempFileQuota int64
	// TempDir is the private staging directory. It must exist, be writable and
	// have 0700 permissions. When empty, New creates a 0700 subdirectory of
	// the system temporary directory and removes it on Close.
	TempDir string
	// StreamPrefetch is the number of stream results buffered ahead of a slow
	// consumer (FR-19). It is independent of MaxWorkers; zero uses the default
	// of 2 (B15).
	StreamPrefetch int

	// HealthCheck overrides the FR-08 arbitration tuning (A9 defaults: 10s
	// period, 5s probe timeout, 3 consecutive failures). Exposed so tests and
	// deployments can shorten the post-drain arbitration delay.
	HealthCheckInterval time.Duration
	HealthCheckTimeout  time.Duration
	HealthCheckFailures int

	// InteractionHandler is the process-wide default interaction policy (SPEC
	// M6b Q1 / FR-24). A request-level Request.InteractionHandler overrides it.
	// nil means no handler is exported and behavior matches v1.0 (AC-036).
	InteractionHandler interaction.Policy

	// PoolDial optionally replaces the per-endpoint session factory. The root
	// loconvert package uses it to inject Transport-backed connections
	// (design.md §5.1); when nil the default TCP URP dial is used.
	PoolDial func(ctx context.Context, endpoint string, log *slog.Logger) (worker.Session, error)

	// endpointSet / endpointsSet record which endpoint option was applied, so
	// New can reject combined WithEndpoint/WithEndpoints calls (A2).
	endpointSet  bool
	endpointsSet bool
}

// Option mutates Options.
type Option func(*Options)

// WithEndpoint sets a single URP endpoint. It is mutually exclusive with
// WithEndpoints.
func WithEndpoint(addr string) Option {
	return func(o *Options) {
		o.Endpoints = []string{addr}
		o.endpointSet = true
	}
}

// WithEndpoints sets the URP endpoint list. It is mutually exclusive with
// WithEndpoint.
func WithEndpoints(addrs []string) Option {
	return func(o *Options) {
		o.Endpoints = slices.Clone(addrs)
		o.endpointsSet = true
	}
}

// WithMaxWorkers caps concurrent conversions (>=0; 0 uses the endpoint count,
// which is also the default). Values above the endpoint count are rejected.
func WithMaxWorkers(n int) Option {
	return func(o *Options) { o.MaxWorkers = n }
}

// WithQueueSize bounds the waiting-task queue (>=1). A full queue makes Convert
// fail fast with ErrQueueFull (design.md §10.4). Defaults to 1024.
func WithQueueSize(n int) Option {
	return func(o *Options) { o.QueueSize = n }
}

// WithRecycling enables Worker connection recycling (design.md §19). Zero
// disables the corresponding threshold. Recycling rebuilds the UNO connection,
// not the LibreOffice process.
func WithRecycling(maxTasks int, maxLifetime time.Duration) Option {
	return func(o *Options) {
		o.MaxTasksPerWorker = maxTasks
		o.MaxWorkerLifetime = maxLifetime
	}
}

// WithWorkerTimeout sets the L3 per-task deadline (FR-12 / A9).
func WithWorkerTimeout(d time.Duration) Option {
	return func(o *Options) { o.WorkerTimeout = d }
}

// WithExportWatchInterval sets the initial export watchdog poll interval (B7).
// Values below 1ms are rejected by New; the default is 100ms.
func WithExportWatchInterval(d time.Duration) Option {
	return func(o *Options) { o.ExportWatchInterval = d }
}

// WithReconnectPolicy configures FR-09 reconnection (A7). Leaving it zero
// selects worker.DefaultReconnectPolicy; otherwise the complete policy must
// pass worker.ReconnectPolicy.Validate.
func WithReconnectPolicy(p worker.ReconnectPolicy) Option {
	return func(o *Options) { o.ReconnectPolicy = p }
}

// WithRetryPolicy sets the maximum number of additional task attempts.
func WithRetryPolicy(p RetryPolicy) Option {
	return func(o *Options) { o.Retry = p }
}

// WithMemoryRecycle applies the Standalone runtime's drained-worker RSS check.
func WithMemoryRecycle(recycle func(context.Context, string) (func(context.Context) error, error)) Option {
	return func(o *Options) { o.RecycleProcess = recycle }
}

// WithProcessReady sets the internal Standalone pre-dial readiness gate. It
// runs only for non-RSS reconnects (restart == nil: unexpected disconnects,
// health-check failures, MaxTasksPerWorker/MaxWorkerLifetime recycling), not
// RSS restarts, and is independent of MaxMemoryBytes. The initial call runs
// before MaxAttempts/TotalWindow start; subsequent calls re-check readiness
// before later dial attempts under the fixed TotalWindow deadline (returning
// immediately when the process is alive). In loconvert Standalone mode it is
// wired to Runtime.WaitProcessReady; nil (default, e.g. Remote) disables it.
func WithProcessReady(ready func(context.Context, string) error) Option {
	return func(o *Options) { o.ProcessReady = ready }
}

// WithRemoteFiles selects stream transport or shared filesystem path mapping.
func WithRemoteFiles(transfer bool, mappings []SharedPath) Option {
	return func(o *Options) {
		o.TransferFiles = transfer
		o.SharedPaths = mappings
	}
}

// WithLogger injects the structured logger (FR-15).
func WithLogger(log *slog.Logger) Option {
	return func(o *Options) { o.Logger = log }
}

// WithLimits sets the security caps (FR-12 / A11), overriding the defaults.
// Sizes of 0 mean unlimited — including MaxOutputSize, which otherwise
// defaults to 512MiB. AllowedDirs entries must be non-empty.
func WithLimits(maxInput, maxOutput int64, allowedDirs ...string) Option {
	return func(o *Options) {
		o.Limits.MaxInputSize = maxInput
		o.Limits.MaxOutputSize = maxOutput
		o.Limits.AllowedDirs = slices.Clone(allowedDirs)
	}
}

// WithStreamBufferSize sets the staging/copy chunk size in bytes (FR-20).
func WithStreamBufferSize(n int) Option {
	return func(o *Options) { o.StreamBufferSize = n }
}

// WithMaxBufferSize sets the upper bound for StreamBufferSize.
func WithMaxBufferSize(n int) Option {
	return func(o *Options) { o.MaxBufferSize = n }
}

// WithSpillThreshold sets the byte count above which staged input counts as
// an L3 spill.
func WithSpillThreshold(n int64) Option {
	return func(o *Options) { o.SpillThreshold = n }
}

// WithMaxTempFileSize caps a single staging file.
func WithMaxTempFileSize(n int64) Option {
	return func(o *Options) { o.MaxTempFileSize = n }
}

// WithTempFileQuota caps the total staging bytes held across tasks at once.
func WithTempFileQuota(n int64) Option {
	return func(o *Options) { o.TempFileQuota = n }
}

// WithTempDir selects the private staging directory (0700 required).
func WithTempDir(path string) Option {
	return func(o *Options) { o.TempDir = path }
}

// WithStreamPrefetch sets the stream result buffering depth (FR-19).
func WithStreamPrefetch(n int) Option {
	return func(o *Options) { o.StreamPrefetch = n }
}

// WithHealthCheck overrides the FR-08 arbitration tuning (A9).
func WithHealthCheck(interval, timeout time.Duration, failures int) Option {
	return func(o *Options) {
		o.HealthCheckInterval = interval
		o.HealthCheckTimeout = timeout
		o.HealthCheckFailures = failures
	}
}

// WithPoolDial replaces the per-endpoint session factory, letting callers
// inject Transport-backed connections (design.md §5.1). It is additive: the
// default TCP URP dial is used when this option is absent.
func WithPoolDial(dial func(ctx context.Context, endpoint string, log *slog.Logger) (worker.Session, error)) Option {
	return func(o *Options) { o.PoolDial = dial }
}

// WithTransportDial wires a public transport.Transport into the worker pool
// through the UNO session factory. It keeps the root SDK free of internal
// worker imports while both run modes share the same UNO bridge (C2).
func WithTransportDial(tr transport.Transport) Option {
	return func(o *Options) {
		o.PoolDial = func(ctx context.Context, endpoint string, log *slog.Logger) (worker.Session, error) {
			conn, err := tr.DialContext(ctx, "tcp", endpoint)
			if err != nil {
				return nil, err
			}
			return worker.NewUnoSessionConn(ctx, conn, log)
		}
	}
}

// WithInteractionHandler sets the process-wide default interaction policy
// (SPEC M6b Q1). A request-level Request.InteractionHandler overrides it. When
// neither is set no XInteractionHandler is exported and behavior is v1.0.
func WithInteractionHandler(p interaction.Policy) Option {
	return func(o *Options) { o.InteractionHandler = p }
}

// The defaults below are the single source of truth shared with the root SDK
// for fail-fast config validation (C5). MaxOutputSize is deliberately generous
// (2x the staging file cap) because exports can legitimately exceed inputs.
const (
	DefaultMaxOutputSize       int64         = 512 << 20
	DefaultStreamBufferSize                  = 64 << 10
	DefaultMaxBufferSize                     = 8 << 20
	DefaultExportWatchInterval time.Duration = 100 * time.Millisecond
	DefaultHealthInterval      time.Duration = 10 * time.Second
	DefaultHealthTimeout       time.Duration = 5 * time.Second
	DefaultHealthFailures                    = 3
)

// defaultOptions returns the documented defaults (A5 / A9 / FR-12).
func defaultOptions() Options {
	return Options{
		WorkerTimeout:       90 * time.Second,
		ExportWatchInterval: DefaultExportWatchInterval,
		QueueSize:           1024,
		ReconnectPolicy:     worker.DefaultReconnectPolicy,
		Logger:              slog.Default(),
		Limits:              Limits{MaxOutputSize: DefaultMaxOutputSize},
		StreamBufferSize:    DefaultStreamBufferSize,
		MaxBufferSize:       DefaultMaxBufferSize,
		SpillThreshold:      8 << 20,
		MaxTempFileSize:     256 << 20,
		TempFileQuota:       1 << 30,
		HealthCheckInterval: DefaultHealthInterval,
		HealthCheckTimeout:  DefaultHealthTimeout,
		HealthCheckFailures: DefaultHealthFailures,
	}
}

func (o *Options) validate(workerCount int) error {
	if o.endpointSet && o.endpointsSet {
		return errors.New("converter: WithEndpoint and WithEndpoints are mutually exclusive")
	}

	if len(o.Endpoints) == 0 {
		return errors.New("converter: at least one endpoint is required")
	}

	if o.MaxWorkers < 0 || o.MaxWorkers > workerCount {
		return fmt.Errorf("converter: MaxWorkers must be between 0 and %d, got %d", workerCount, o.MaxWorkers)
	}

	if o.QueueSize < 1 {
		return errors.New("converter: queue size must be >= 1")
	}

	if o.MaxTasksPerWorker < 0 {
		return errors.New("converter: max tasks per worker must be >= 0")
	}

	if o.MaxWorkerLifetime < 0 {
		return errors.New("converter: max worker lifetime must be >= 0")
	}

	if o.WorkerTimeout <= 0 {
		return errors.New("converter: worker timeout must be positive")
	}

	if o.ExportWatchInterval < time.Millisecond {
		return errors.New("converter: export watch interval must be >= 1ms")
	}

	if o.Logger == nil {
		return errors.New("converter: logger must not be nil")
	}

	if o.ReconnectPolicy == (ReconnectPolicy{}) {
		o.ReconnectPolicy = worker.DefaultReconnectPolicy
	}

	if err := o.ReconnectPolicy.Validate(); err != nil {
		return fmt.Errorf("converter: %w", err)
	}

	if o.Retry.MaxAttempts < 0 || o.Retry.MaxAttempts > MaxTaskRetries {
		return fmt.Errorf("converter: task retries must be between 0 and %d", MaxTaskRetries)
	}

	if o.Limits.MaxInputSize < 0 || o.Limits.MaxOutputSize < 0 {
		return errors.New("converter: size limits must be >= 0")
	}

	for _, dir := range o.Limits.AllowedDirs {
		if strings.TrimSpace(dir) == "" {
			return errors.New("converter: allowed directories must not be empty")
		}
	}

	if o.StreamBufferSize <= 0 {
		return errors.New("converter: stream buffer size must be positive")
	}

	if o.MaxBufferSize < o.StreamBufferSize {
		return errors.New("converter: max buffer size must be >= stream buffer size")
	}

	if o.SpillThreshold < int64(o.StreamBufferSize) {
		return errors.New("converter: spill threshold must be >= stream buffer size")
	}

	if o.MaxTempFileSize <= 0 {
		return errors.New("converter: max temp file size must be positive")
	}

	if o.TempFileQuota <= 0 {
		return errors.New("converter: temp file quota must be positive")
	}

	if o.StreamPrefetch < 0 || o.StreamPrefetch > math.MaxInt-o.maxWorkers(workerCount) {
		return errors.New("converter: stream prefetch must be non-negative and fit in the worker window")
	}

	if o.HealthCheckInterval <= 0 || o.HealthCheckTimeout <= 0 || o.HealthCheckFailures < 1 {
		return errors.New("converter: health check tuning must be positive")
	}

	return nil
}

// maxWorkers resolves the effective concurrency cap. When unset it is the
// endpoint count (A2).
func (o *Options) maxWorkers(workerCount int) int {
	if o.MaxWorkers > 0 {
		return o.MaxWorkers
	}
	return workerCount
}

// setupTempDir resolves or creates the private staging directory and reports
// whether the converter owns (and must remove) it.
func setupTempDir(path string) (string, bool, error) {
	if path == "" {
		base, err := realPath(os.TempDir())
		if err != nil {
			return "", false, err
		}

		dir, err := os.MkdirTemp(base, "loctl-")
		if err != nil {
			return "", false, fmt.Errorf("converter: create temp dir: %w", err)
		}
		return dir, true, nil
	}

	path, err := realPath(path)
	if err != nil {
		return "", false, err
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	if !info.IsDir() {
		return "", false, fmt.Errorf("converter: temp dir %q is not a directory", path)
	}

	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		return "", false, fmt.Errorf("converter: temp dir %q must have 0700 permissions, has %o", path, info.Mode().Perm())
	}

	probe, err := os.CreateTemp(path, ".probe-*")
	if err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q is not writable: %w", path, err)
	}

	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	if err := os.Remove(name); err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	return path, false, nil
}
