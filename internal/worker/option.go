// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// ReconnectPolicy configures FR-09 reconnection. Defaults come from
// DefaultReconnectPolicy; WithReconnectPolicy replaces the whole policy, so
// every field must be set explicitly.
type ReconnectPolicy struct {
	// MaxAttempts is the total number of dial attempts in a reconnect loop,
	// counting the first immediate dial as attempt 1 (with the default policy,
	// 3 attempts dial at about 0/200/600ms). Must be >= 1: zero would remove
	// the worker without dialing.
	MaxAttempts int
	// InitialInterval is the wait before the first retry.
	InitialInterval time.Duration
	// BackoffFactor multiplies the interval after each failed attempt.
	BackoffFactor float64
	// MaxInterval caps the backoff interval.
	MaxInterval time.Duration
	// TotalWindow bounds dial attempts, probes and backoff waits; exhausted
	// when either the attempt count or the window is reached first (A7).
	// Standalone pre-dial ProcessReady waits are excluded from the window: an
	// initial gate waits outside it, and an in-loop re-check already running
	// when the window expires is not interrupted (the loop stops dialing once
	// the deadline has passed, so a slow re-check can make a reconnect outlast
	// TotalWindow).
	TotalWindow time.Duration
}

// Validate checks an explicit policy. The SDK and engine resolve their
// zero-value defaults before requiring a complete policy from the pool.
func (p ReconnectPolicy) Validate() error {
	if p.MaxAttempts < 1 {
		return errors.New("reconnect attempts must be >= 1")
	}

	if p.InitialInterval <= 0 {
		return errors.New("reconnect initial interval must be positive")
	}

	if p.BackoffFactor < 1 || math.IsNaN(p.BackoffFactor) || math.IsInf(p.BackoffFactor, 0) {
		return errors.New("reconnect backoff factor must be finite and >= 1")
	}

	if p.MaxInterval < p.InitialInterval {
		return errors.New("reconnect max interval must be >= initial interval")
	}

	if p.TotalWindow <= 0 {
		return errors.New("reconnect total window must be positive")
	}
	return nil
}

// DefaultReconnectPolicy is the A7 default.
var DefaultReconnectPolicy = ReconnectPolicy{
	MaxAttempts:     3,
	InitialInterval: 200 * time.Millisecond,
	BackoffFactor:   2,
	MaxInterval:     5 * time.Second,
	TotalWindow:     30 * time.Second,
}

// Config is the pool configuration after option application and validation.
type Config struct {
	HealthCheckInterval time.Duration
	HealthCheckTimeout  time.Duration
	HealthCheckFailures int
	ReconnectPolicy     ReconnectPolicy
	DialTimeout         time.Duration
	Logger              *slog.Logger
	Dial                func(ctx context.Context, endpoint string, log *slog.Logger) (Session, error)

	// MaxTasksPerWorker recycles a worker's connection after it serves this
	// many tasks; zero disables the count threshold (design.md §19).
	MaxTasksPerWorker int
	// MaxWorkerLifetime recycles a worker's connection once it reaches this
	// age; zero disables the lifetime threshold (design.md §19).
	MaxWorkerLifetime time.Duration
	// RecycleProcess samples RSS and returns a restart action on a breach.
	// The action waits for a new process under the pool's lifetime context.
	RecycleProcess func(context.Context, string) (func(context.Context) error, error)
	// ProcessReady is an optional pre-dial gate for Standalone non-RSS
	// reconnects (restart == nil: unexpected disconnects, health-check
	// failures and connection-level recycling). It runs once before the
	// reconnect budget starts and again before each subsequent dial attempt
	// inside the budget loop (after backoff, before MaxAttempts is spent; the
	// re-check uses the pool lifetime ctx and does not extend TotalWindow).
	// The hook must honor ctx: one that ignores cancellation blocks the
	// reconnect goroutine until it returns (Pool.Close itself does not wait
	// for reconnect goroutines, so an unresponsive hook leaks that goroutine
	// instead of hanging Close).
	// It returns nil immediately when the managed process is alive and ready,
	// and a non-nil error when supervision has permanently stopped, the
	// runtime closed, the endpoint is unknown to the runtime, or ctx was
	// canceled. nil disables the gate and is the default for Remote.
	ProcessReady func(context.Context, string) error
}

// Option mutates Config.
type Option func(*Config)

// WithHealthCheck overrides the periodic health check tuning (A9 defaults:
// 10s period, 5s probe timeout, 3 consecutive failures).
func WithHealthCheck(interval, timeout time.Duration, failures int) Option {
	return func(c *Config) {
		c.HealthCheckInterval = interval
		c.HealthCheckTimeout = timeout
		c.HealthCheckFailures = failures
	}
}

// WithReconnectPolicy overrides the reconnection policy (A7).
func WithReconnectPolicy(p ReconnectPolicy) Option {
	return func(c *Config) { c.ReconnectPolicy = p }
}

// WithMemoryRecycle delegates an idle worker's RSS handling to its owner.
func WithMemoryRecycle(recycle func(context.Context, string) (func(context.Context) error, error)) Option {
	return func(c *Config) { c.RecycleProcess = recycle }
}

// WithProcessReady sets the optional pre-dial process readiness gate for
// non-RSS reconnects (initial gate and pre-dial re-checks inside the loop;
// skipped when restart != nil); nil disables it. See Config.ProcessReady.
func WithProcessReady(ready func(context.Context, string) error) Option {
	return func(c *Config) { c.ProcessReady = ready }
}

// WithDialTimeout bounds a single dial attempt during (re)connection.
func WithDialTimeout(d time.Duration) Option {
	return func(c *Config) { c.DialTimeout = d }
}

// WithLogger injects the structured logger (A12).
func WithLogger(log *slog.Logger) Option {
	return func(c *Config) { c.Logger = log }
}

// WithDial replaces the session factory. Production code uses the default
// (*UnoSession over a real URP dial); tests substitute scripted sessions. Pool
// startup dials every endpoint concurrently, so a custom factory must be safe
// for concurrent calls.
func WithDial(dial func(ctx context.Context, endpoint string, log *slog.Logger) (Session, error)) Option {
	return func(c *Config) { c.Dial = dial }
}

// WithRecycling enables connection recycling (design.md §19). A worker that
// serves maxTasks tasks or reaches maxLifetime age has its connection closed
// and rebuilt through the reconnect path before it accepts new work. Zero
// disables the corresponding threshold. Recycling rebuilds the UNO connection
// and capability snapshot; it does not restart the LibreOffice process, which
// the runtime owns.
func WithRecycling(maxTasks int, maxLifetime time.Duration) Option {
	return func(c *Config) {
		c.MaxTasksPerWorker = maxTasks
		c.MaxWorkerLifetime = maxLifetime
	}
}

// ValidateEndpoints validates and normalizes the endpoint list: non-empty,
// unique host:port or pipe://NAME entries (A2 / FR-02). Surrounding whitespace
// is trimmed in the returned slice. host:port uniqueness is checked on a
// canonical key (see endpointDuplicateKey) so equivalent spellings such as
// "host:http"/"host:80" or "::1"/"0:0:0:0:0:0:0:1" are rejected, while the
// endpoint's own spelling (e.g. expanded IPv6) is otherwise preserved.
// pipe://NAME uniqueness folds case only on Windows (named pipes are
// case-insensitive there); Unix domain socket paths are case-sensitive.
func ValidateEndpoints(endpoints []string) ([]string, error) {
	if len(endpoints) == 0 {
		return nil, errors.New("pool: at least one endpoint is required")
	}

	seen := make(map[string]struct{}, len(endpoints))
	out := make([]string, 0, len(endpoints))

	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			return nil, errors.New("pool: endpoint must not be empty")
		}

		if name, pipe := strings.CutPrefix(ep, "pipe://"); pipe {
			if !transport.ValidPipeName(name) {
				return nil, fmt.Errorf("pool: endpoint %q has an invalid pipe name", ep)
			}

			key := "pipe://" + name
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}

			if _, dup := seen[key]; dup {
				return nil, fmt.Errorf("pool: duplicate endpoint %q", ep)
			}

			seen[key] = struct{}{}

			out = append(out, ep)
			continue
		}

		host, port, err := net.SplitHostPort(ep)
		if err != nil || host == "" || port == "" {
			return nil, fmt.Errorf("pool: endpoint %q is not a valid host:port", ep)
		}

		portNum, err := net.LookupPort("tcp", port)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, fmt.Errorf("pool: endpoint %q has an invalid port", ep)
		}

		key := endpointDuplicateKey(host, portNum)
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("pool: duplicate endpoint %q", ep)
		}

		seen[key] = struct{}{}

		out = append(out, ep)
	}
	return out, nil
}

func (c *Config) validate() error {
	if c.HealthCheckInterval <= 0 {
		return errors.New("pool: health check interval must be positive")
	}

	if c.HealthCheckTimeout <= 0 {
		return errors.New("pool: health check timeout must be positive")
	}

	if c.HealthCheckFailures < 1 {
		return errors.New("pool: health check failure threshold must be >= 1")
	}

	if c.DialTimeout <= 0 {
		return errors.New("pool: dial timeout must be positive")
	}

	if c.Logger == nil {
		return errors.New("pool: logger must not be nil")
	}

	if c.Dial == nil {
		return errors.New("pool: dial function must not be nil")
	}

	if c.MaxTasksPerWorker < 0 {
		return errors.New("pool: max tasks per worker must be >= 0")
	}

	if c.MaxWorkerLifetime < 0 {
		return errors.New("pool: max worker lifetime must be >= 0")
	}

	if err := c.ReconnectPolicy.Validate(); err != nil {
		return fmt.Errorf("pool: %w", err)
	}
	return nil
}

// endpointDuplicateKey builds a stable identity for duplicate detection only.
// It lowercases and unbrackets the host, canonicalizes literal IPs via
// net.ParseIP where possible, and uses the numeric port (service names were
// already resolved by net.LookupPort). The input slice and its strings are not
// mutated in place.
func endpointDuplicateKey(host string, port int) string {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if ip := net.ParseIP(h); ip != nil {
		h = ip.String()
	}
	return net.JoinHostPort(h, strconv.Itoa(port))
}

func defaultConfig() Config {
	return Config{
		HealthCheckInterval: 10 * time.Second,
		HealthCheckTimeout:  5 * time.Second,
		HealthCheckFailures: 3,
		ReconnectPolicy:     DefaultReconnectPolicy,
		DialTimeout:         15 * time.Second,
		Logger:              slog.Default(),
		Dial: func(ctx context.Context, endpoint string, log *slog.Logger) (Session, error) {
			return NewUnoSession(ctx, endpoint, log)
		},
	}
}
