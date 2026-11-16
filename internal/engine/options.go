// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// RetryPolicy is the configuration slot for FR-13 task-level retries. v1.0
// does not implement task retries (A8): New rejects any non-zero policy with
// "task retry not implemented in v1.0" (fail-fast) and accepts only the zero
// value (a no-op). The type exists so call signatures stay stable when retries
// land in a later version.
type RetryPolicy struct {
	// MaxAttempts is the number of task retries per conversion. Must be >= 0;
	// any positive value is rejected in v1.0.
	MaxAttempts int
	// RetryableCodes lists the error codes a retry may be attempted on. A
	// non-empty list is rejected in v1.0.
	RetryableCodes []Code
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
	// ReconnectPolicy configures FR-09 reconnection. Zero values are replaced
	// by worker.DefaultReconnectPolicy.
	ReconnectPolicy worker.ReconnectPolicy
	// Retry is the FR-13 slot; v1.0 accepts only the zero value and rejects any
	// non-zero policy because task retries are not implemented.
	Retry RetryPolicy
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
	// consumer (FR-19). Defaults to min(MaxWorkers, 2).
	StreamPrefetch int

	// HealthCheck overrides the FR-08 arbitration tuning (A9 defaults: 10s
	// period, 5s probe timeout, 3 consecutive failures). Exposed so tests and
	// deployments can shorten the post-drain arbitration delay.
	HealthCheckInterval time.Duration
	HealthCheckTimeout  time.Duration
	HealthCheckFailures int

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
		o.Endpoints = addrs
		o.endpointsSet = true
	}
}

// WithMaxWorkers caps concurrent conversions (>=1, at most the endpoint
// count). Defaults to the endpoint count.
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

// WithReconnectPolicy configures FR-09 reconnection (A7).
func WithReconnectPolicy(p worker.ReconnectPolicy) Option {
	return func(o *Options) { o.ReconnectPolicy = p }
}

// WithRetryPolicy sets the FR-13 slot. v1.0 does not implement task retries
// (A8): New rejects any non-zero policy, so only the zero value is accepted.
func WithRetryPolicy(p RetryPolicy) Option {
	return func(o *Options) { o.Retry = p }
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
		o.Limits.AllowedDirs = allowedDirs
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

// defaultMaxOutputSize bounds a single export so a malicious input amplified
// by LibreOffice (e.g. a zip bomb) cannot fill the disk. It is deliberately
// generous (2x the default staging file cap) because exports can legitimately
// exceed their input; callers needing more raise it via WithLimits.
const defaultMaxOutputSize int64 = 512 << 20

// defaultOptions returns the documented defaults (A5 / A9 / FR-12).
func defaultOptions() Options {
	return Options{
		WorkerTimeout:       90 * time.Second,
		QueueSize:           1024,
		ReconnectPolicy:     worker.DefaultReconnectPolicy,
		Logger:              slog.Default(),
		Limits:              Limits{MaxOutputSize: defaultMaxOutputSize},
		StreamBufferSize:    64 << 10,
		MaxBufferSize:       8 << 20,
		SpillThreshold:      8 << 20,
		MaxTempFileSize:     256 << 20,
		TempFileQuota:       1 << 30,
		HealthCheckInterval: 10 * time.Second,
		HealthCheckTimeout:  5 * time.Second,
		HealthCheckFailures: 3,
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
		return fmt.Errorf("converter: MaxWorkers must be between 1 and %d, got %d", workerCount, o.MaxWorkers)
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

	if o.Logger == nil {
		return errors.New("converter: logger must not be nil")
	}

	p := o.ReconnectPolicy
	if p != (worker.ReconnectPolicy{}) {
		if p.MaxAttempts < 0 {
			return errors.New("converter: reconnect attempts must be >= 0")
		}

		if p.InitialInterval <= 0 {
			return errors.New("converter: reconnect initial interval must be positive")
		}

		if p.BackoffFactor < 1 {
			return errors.New("converter: reconnect backoff factor must be >= 1")
		}

		if p.MaxInterval < p.InitialInterval {
			return errors.New("converter: reconnect max interval must be >= initial interval")
		}

		if p.TotalWindow <= 0 {
			return errors.New("converter: reconnect total window must be positive")
		}
	}

	if o.Retry.MaxAttempts < 0 {
		return errors.New("converter: retry attempts must be >= 0")
	}

	if o.Retry.MaxAttempts > 0 || len(o.Retry.RetryableCodes) > 0 {
		return errors.New("converter: task retry not implemented in v1.0; leave Retry zero")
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

	if o.StreamPrefetch < 0 || o.StreamPrefetch > o.maxWorkers(workerCount) {
		return fmt.Errorf("converter: stream prefetch must be between 1 and %d", o.maxWorkers(workerCount))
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
		dir, err := os.MkdirTemp("", "lo-convert-")
		if err != nil {
			return "", false, fmt.Errorf("converter: create temp dir: %w", err)
		}
		return dir, true, nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	if !info.IsDir() {
		return "", false, fmt.Errorf("converter: temp dir %q is not a directory", path)
	}

	if info.Mode().Perm() != 0o700 {
		return "", false, fmt.Errorf("converter: temp dir %q must have 0700 permissions, has %o", path, info.Mode().Perm())
	}

	probe, err := os.CreateTemp(path, ".probe-*")
	if err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q is not writable: %w", path, err)
	}

	name := probe.Name()
	if err := probe.Close(); err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	if err := os.Remove(name); err != nil {
		return "", false, fmt.Errorf("converter: temp dir %q: %w", path, err)
	}

	return path, false, nil
}
