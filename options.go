// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Mode selects how the Converter reaches LibreOffice (docs/design.md §8.2).
type Mode uint8

const (
	// ModeStandalone discovers, starts and manages local LibreOffice processes.
	ModeStandalone Mode = iota
	// ModeRemote connects to separately deployed LibreOffice through a tunnel.
	ModeRemote
)

// Limits are the security caps (FR-12 / AC-018), a pure-value view of the
// engine limits. MaxInputSize treats 0 as unlimited. MaxOutputSize keeps the
// engine's conservative 512MiB default when the Config is built without
// WithLimits; WithLimits(..., 0, ...) disables the cap explicitly. AllowedDirs
// is an optional path whitelist applied to path-based inputs and destinations.
type Limits = engine.Limits

// Config is the full Converter configuration (design.md §8.3). Build it with
// WithConfig or set fields directly; New validates the result. Zero values in
// Limits, Stream, Health and Reconnect keep the engine defaults.
type Config struct {
	Mode       Mode
	Standalone StandaloneConfig
	Remote     RemoteConfig
	Pool       PoolConfig
	Timeout    TimeoutConfig
	Limits     Limits
	Stream     StreamConfig
	Health     HealthConfig
	Reconnect  ReconnectPolicy
	Retry      RetryPolicy
	// CapabilityRefreshInterval enables background capability reloads when
	// positive. A zero interval keeps explicit and reconnect-driven refresh.
	CapabilityRefreshInterval time.Duration

	// interactionHandler is the process-wide default interaction policy (SPEC
	// M6b Q1). A request-level Request.InteractionHandler overrides it.
	interactionHandler InteractionHandler

	logger *slog.Logger
	// limitsSet records an explicit WithLimits call so MaxOutputSize=0 can
	// mean "disable the cap" there while a zero-value Config keeps the safe
	// engine default.
	limitsSet bool
}

// StandaloneConfig configures the local-process runtime (design.md §8.4).
// RuntimeDir and ProfileDir select the private base directory (created and
// forced to 0700): ProfileDir wins when both are set, otherwise RuntimeDir is
// used, and os.TempDir()/go-libreoffice-convert is the fallback. Each runtime
// creates its session-* directory under that base, with per-worker profile,
// tmp and logs directories below it. RestartLimit bounds cumulative restart
// attempts after unexpected process exits: each attempt consumes 1, successes
// never reset the counter. Planned RSS-driven recycles do not use or check
// RestartLimit; each RSS event gets a single restart attempt so its wall time
// stays bounded by one restart cycle, and it stops immediately if the action's
// context is canceled. Every restart attempt (including the first after a loss)
// waits RestartBackoff before starting, cancellable by Close or (for RSS) by
// the action context; for unexpected exits, a failed start or readiness check
// consumes one attempt and retries with the remaining budget. Once the budget is
// exhausted, supervision logs "restart limit" and stops restarting that worker
// permanently (RSS supervision likewise exits if its single attempt fails or
// the event is canceled). RestartLimit <= 0 defaults to 3 (0 does
// not disable restarts); RestartBackoff <= 0 defaults to 1s. Restarts reuse the
// same loopback port so the engine's reconnect re-establishes the UNO session
// (design.md §6.1, §18.4). Non-RSS Standalone reconnects (unexpected
// disconnects, health-check failures, MaxTasksPerWorker/MaxWorkerLifetime
// recycling) first wait for the managed process to become ready — returning
// immediately if it is already alive and ready — or for supervision to stop,
// before counting MaxAttempts and TotalWindow.
type StandaloneConfig struct {
	Executable      string
	WorkerCount     int
	RuntimeDir      string
	ProfileDir      string
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
	RestartLimit    int
	RestartBackoff  time.Duration
	Metadata        RuntimeMetadata
}

// RemoteConfig selects a default SSH tunnel or custom Transport, with
// optional endpoint overrides. Each endpoint needs a transport or a local
// pipe address. The worker pool bounds connection attempts.
type RemoteConfig struct {
	Endpoints []Endpoint
	SSH       transport.SSHConfig
	Transport transport.Transport
	// TransferFiles carries input and output bytes over the SSH-backed UNO
	// connection, so local paths need not exist on the LibreOffice host.
	TransferFiles bool
	// SharedPaths maps local mount roots to the LibreOffice host's roots.
	SharedPaths []SharedPath
}

// SharedPath maps one local filesystem root to the same directory on the
// LibreOffice host. RemoteRoot uses slash-separated absolute paths.
type SharedPath = engine.SharedPath

// Endpoint identifies one UNO target. For SSH, Address is the host:port
// reachable from the SSH server. A pipe://NAME address is local to the SDK.
type Endpoint struct {
	// Transport overrides the Remote default. A pipe://NAME address selects
	// a local LibreOffice pipe when the override is nil.
	Transport transport.Transport
	ID        string
	Address   string
	Metadata  RuntimeMetadata
}

// RuntimeMetadata describes the LibreOffice installation as supplied by its
// deployment operator. Omit values that cannot be verified.
type RuntimeMetadata struct {
	BuildID  string
	Platform string
}

// PoolConfig bounds concurrency and queueing (design.md §10.4). Zero QueueSize
// keeps the engine default (1024); positive values set the queue bound (the pool
// never queues without bound). MaxTasksPerWorker and MaxWorkerLifetime are
// optional recycling thresholds (design.md §19); zero disables them.
type PoolConfig struct {
	MaxWorkers        int
	QueueSize         int
	MaxTasksPerWorker int
	MaxWorkerLifetime time.Duration
	// MaxMemoryBytes is the RSS ceiling of one owned Standalone process tree.
	// Zero disables RSS-driven recycling.
	MaxMemoryBytes int64
}

// TimeoutConfig holds the conversion deadline (design.md §8.3). TaskTimeout is
// the per-task ceiling combined with the caller's context; zero leaves the
// engine default. SSH connection timeouts live in SSHConfig.
type TimeoutConfig struct {
	TaskTimeout time.Duration
}

// StreamConfig tunes byte-stream staging and backpressure (FR-19 / FR-20).
// Every zero field keeps the engine default: BufferSize 64KiB, SpillThreshold
// 8MiB, MaxTempFileSize 256MiB, TempFileQuota 1GiB, Prefetch 2. TempDir selects
// a private staging directory (must exist, be writable and have 0700
// permissions); empty creates and owns one. Prefetch is queue depth, independent
// of MaxWorkers; zero uses the engine default of 2.
type StreamConfig struct {
	BufferSize      int
	SpillThreshold  int64
	MaxTempFileSize int64
	TempFileQuota   int64
	Prefetch        int
	TempDir         string
	// ExportWatchInterval is the initial poll gap for export watchdogs. Zero
	// keeps the engine default (100ms); values below 1ms are rejected.
	ExportWatchInterval time.Duration
}

// HealthConfig tunes the FR-08 worker health arbitration. Zero fields keep
// the engine defaults (10s period, 5s probe timeout, 3 consecutive failures).
// Idle workers remain leasable until consecutive probe failures reach
// Failures; a task leasing a stale broken session may fail with a connection
// error and trigger Drain (which accelerates the next failing probe into
// reconnection).
type HealthConfig struct {
	Interval time.Duration
	Timeout  time.Duration
	Failures int
}

// ReconnectPolicy configures FR-09 reconnection after a connection failure.
// The zero value keeps the engine default (3 attempts, 200ms initial interval,
// factor 2, 5s max interval, 30s total window). When set, MaxAttempts must be
// >= 1, InitialInterval > 0, BackoffFactor finite and >= 1, MaxInterval >=
// InitialInterval, and TotalWindow > 0. In Standalone mode, non-RSS reconnects
// (unexpected disconnects, health-check failures, MaxTasksPerWorker/
// MaxWorkerLifetime recycling) first wait for the managed process to become
// ready — returning immediately if it already is — or for supervision to stop,
// before counting MaxAttempts and TotalWindow, and re-check readiness before
// each subsequent dial attempt inside the loop (a re-check already in progress
// is not interrupted by the deadline, and the re-check never extends
// TotalWindow: the loop stops dialing once the window expires, so a slow
// re-check can make a reconnect outlast TotalWindow); Remote starts counting
// immediately. MaxAttempts is the total dial count including the first
// immediate dial.
type ReconnectPolicy struct {
	MaxAttempts     int
	InitialInterval time.Duration
	BackoffFactor   float64
	MaxInterval     time.Duration
	TotalWindow     time.Duration
}

// RetryPolicy configures opt-in replay on a different idle worker. Only path
// requests with a confirmed disconnect before the first task call can replay.
type RetryPolicy = engine.RetryPolicy

// Option mutates Config.
type Option func(*Config)

// WithConfig replaces the configuration. A logger set with WithLogger and an
// interaction handler set with WithInteractionHandler are preserved so option
// order does not silently drop them.
func WithConfig(cfg Config) Option { //nolint:gocritic // hugeParam: Config is a value-type option argument (design.md §8.3).
	return func(c *Config) {
		logger := c.logger
		handler := c.interactionHandler
		*c = cfg
		c.logger = logger
		c.interactionHandler = handler
	}
}

// WithLogger injects the structured logger. Defaults to slog.Default().
func WithLogger(log *slog.Logger) Option {
	return func(c *Config) { c.logger = log }
}

// WithLimits sets the security caps (FR-12 / AC-018). maxInput 0 means
// unlimited; maxOutput 0 disables the export cap explicitly (a Config built
// without WithLimits keeps the 512MiB default instead). AllowedDirs entries
// must be non-empty; the slice is cloned.
func WithLimits(maxInput, maxOutput int64, allowedDirs ...string) Option {
	return func(c *Config) {
		c.Limits = Limits{MaxInputSize: maxInput, MaxOutputSize: maxOutput, AllowedDirs: slices.Clone(allowedDirs)}
		c.limitsSet = true
	}
}

// WithStreamBufferSize sets the staging/copy chunk size in bytes (FR-20).
func WithStreamBufferSize(n int) Option {
	return func(c *Config) { c.Stream.BufferSize = n }
}

// WithSpillThreshold sets the byte count above which staged input counts as
// an L3 spill. Must be >= the effective buffer size.
func WithSpillThreshold(n int64) Option {
	return func(c *Config) { c.Stream.SpillThreshold = n }
}

// WithMaxTempFileSize caps a single staging file.
func WithMaxTempFileSize(n int64) Option {
	return func(c *Config) { c.Stream.MaxTempFileSize = n }
}

// WithTempFileQuota caps the total staging bytes held across tasks at once.
func WithTempFileQuota(n int64) Option {
	return func(c *Config) { c.Stream.TempFileQuota = n }
}

// WithStreamPrefetch sets the stream result buffering depth (FR-19). It is
// independent of MaxWorkers; zero uses the engine default of 2.
func WithStreamPrefetch(n int) Option {
	return func(c *Config) { c.Stream.Prefetch = n }
}

// WithTempDir selects the private staging directory (0700 required).
func WithTempDir(path string) Option {
	return func(c *Config) { c.Stream.TempDir = path }
}

// WithExportWatchInterval sets the initial poll gap for export watchdogs (B7).
// Zero keeps the engine default (100ms); values below 1ms are rejected. The
// watchdog still backs off exponentially once the export size stabilizes.
func WithExportWatchInterval(d time.Duration) Option {
	return func(c *Config) { c.Stream.ExportWatchInterval = d }
}

// WithHealthCheck tunes the FR-08 worker health arbitration (A9).
func WithHealthCheck(interval, timeout time.Duration, failures int) Option {
	return func(c *Config) {
		c.Health = HealthConfig{Interval: interval, Timeout: timeout, Failures: failures}
	}
}

// WithReconnectPolicy configures FR-09 reconnection (A7).
func WithReconnectPolicy(p ReconnectPolicy) Option {
	return func(c *Config) { c.Reconnect = p }
}

// WithTaskTimeout sets the per-task deadline (FR-12 / A9), combined with the
// caller's context and any per-request timeout.
func WithTaskTimeout(d time.Duration) Option {
	return func(c *Config) { c.Timeout.TaskTimeout = d }
}

// WithInteractionHandler sets the process-wide default interaction policy
// (SPEC M6b Q1 / FR-24). A request-level Request.InteractionHandler overrides
// it. Without either no XInteractionHandler is exported and behavior matches
// v1.0 (AC-036).
func WithInteractionHandler(h InteractionHandler) Option {
	return func(c *Config) { c.interactionHandler = h }
}

func hasSSHConfig(cfg transport.SSHConfig) bool {
	return cfg.Address != "" ||
		cfg.User != "" ||
		cfg.PrivateKeyPath != "" ||
		len(cfg.PrivateKeyPassphrase) > 0 ||
		cfg.KnownHostsPath != "" ||
		cfg.ConnectTimeout != 0 ||
		cfg.HandshakeTimeout != 0 ||
		cfg.KeepAliveInterval != 0
}

func (c *Config) validate() error {
	var effectiveWorkers int

	switch c.Mode {
	case ModeStandalone:
		effectiveWorkers = max(1, c.Standalone.WorkerCount)
	case ModeRemote:
		if len(c.Remote.Endpoints) == 0 {
			return newError(ErrInvalidConfig, "config", "", errors.New("remote mode requires at least one endpoint"))
		}

		for _, ep := range c.Remote.Endpoints {
			if strings.TrimSpace(ep.Address) == "" {
				return newError(ErrInvalidConfig, "config", "", fmt.Errorf("remote endpoint %q requires an address", ep.ID))
			}
		}

		hasSSH := hasSSHConfig(c.Remote.SSH)
		if hasSSH && c.Remote.Transport != nil {
			return newError(ErrInvalidConfig, "config", "", errors.New("remote SSH and custom Transport are mutually exclusive"))
		}

		if !hasSSH && c.Remote.Transport == nil {
			for _, ep := range c.Remote.Endpoints {
				if ep.Transport == nil && !strings.HasPrefix(strings.TrimSpace(ep.Address), "pipe://") {
					return newError(ErrInvalidConfig, "config", "", errors.New("remote mode requires SSH or a custom Transport"))
				}
			}
		}

		if c.Pool.MaxMemoryBytes != 0 {
			return newError(ErrInvalidConfig, "config", "", errors.New("worker RSS recycling requires Standalone mode"))
		}

		if hasSSH && strings.TrimSpace(c.Remote.SSH.Address) == "" {
			return newError(ErrInvalidConfig, "config", "", errors.New("remote SSH address is required"))
		}

		if c.Remote.TransferFiles && (!hasSSH || len(c.Remote.SharedPaths) > 0) {
			return newError(ErrInvalidConfig, "config", "", errors.New("remote file transfer requires SSH and is exclusive with shared path mapping"))
		}

		if c.Remote.TransferFiles {
			for _, ep := range c.Remote.Endpoints {
				if ep.Transport != nil || strings.HasPrefix(strings.TrimSpace(ep.Address), "pipe://") {
					return newError(ErrInvalidConfig, "config", "", errors.New("file transfer endpoints must use the configured SSH transport"))
				}
			}
		}

		effectiveWorkers = len(c.Remote.Endpoints)
	default:
		return newError(ErrInvalidConfig, "config", "", fmt.Errorf("unknown mode %d", c.Mode))
	}

	if c.Standalone.WorkerCount < 0 || c.Pool.MaxWorkers < 0 || c.Pool.QueueSize < 0 ||
		c.Pool.MaxTasksPerWorker < 0 || c.Pool.MaxWorkerLifetime < 0 ||
		c.Pool.MaxMemoryBytes < 0 || c.Timeout.TaskTimeout < 0 {
		return newError(ErrInvalidConfig, "config", "", errors.New("worker counts, queue size, recycling thresholds and timeouts must be >= 0"))
	}

	if c.Pool.MaxWorkers > effectiveWorkers {
		return newError(ErrInvalidConfig, "config", "", fmt.Errorf("pool max workers (%d) exceeds effective worker count (%d)", c.Pool.MaxWorkers, effectiveWorkers))
	}

	if err := c.validateTuning(); err != nil {
		return newError(ErrInvalidConfig, "config", "", err)
	}
	return nil
}

// validateTuning checks the limits, streaming, health and reconnect fields
// with the same rules the engine applies, so illegal values fail New with
// INVALID_CONFIG instead of a misclassified connect error.
func (c *Config) validateTuning() error {
	if c.CapabilityRefreshInterval < 0 {
		return errors.New("capability refresh interval must be >= 0")
	}

	if c.Retry.MaxAttempts < 0 || c.Retry.MaxAttempts > engine.MaxTaskRetries {
		return fmt.Errorf("task retries must be between 0 and %d", engine.MaxTaskRetries)
	}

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

	if s.ExportWatchInterval < 0 || (s.ExportWatchInterval > 0 && s.ExportWatchInterval < time.Millisecond) {
		return errors.New("export watch interval must be >= 1ms")
	}

	buffer := s.BufferSize
	if buffer == 0 {
		buffer = engine.DefaultStreamBufferSize
	}

	if buffer > engine.DefaultMaxBufferSize {
		return fmt.Errorf("stream buffer size must be <= %d bytes", engine.DefaultMaxBufferSize)
	}

	if s.SpillThreshold > 0 && s.SpillThreshold < int64(buffer) {
		return errors.New("spill threshold must be >= stream buffer size")
	}

	if c.Health.Interval < 0 || c.Health.Timeout < 0 || c.Health.Failures < 0 {
		return errors.New("health check tuning must be >= 0")
	}

	if c.Reconnect != (ReconnectPolicy{}) {
		return engine.ReconnectPolicy(c.Reconnect).Validate()
	}
	return nil
}
