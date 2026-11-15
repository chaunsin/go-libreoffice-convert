// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"log/slog"
	"time"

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

// Config is the full Converter configuration (design.md §8.3). Build it with
// WithConfig or set fields directly; New validates the result.
type Config struct {
	Mode       Mode
	Standalone StandaloneConfig
	Remote     RemoteConfig
	Pool       PoolConfig
	Timeout    TimeoutConfig

	logger *slog.Logger
}

// StandaloneConfig configures the local-process runtime (design.md §8.4).
// RestartLimit bounds how many times a worker process is restarted after an
// unexpected exit (<=0 defaults to 3); RestartBackoff spaces those restarts
// (<=0 defaults to 1s). Restarts reuse the same loopback port so the engine's
// reconnect re-establishes the UNO session (design.md §6.1, §18.4).
type StandaloneConfig struct {
	Executable      string
	WorkerCount     int
	RuntimeDir      string
	ProfileDir      string
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
	RestartLimit    int
	RestartBackoff  time.Duration
}

// RemoteConfig configures the tunneled runtime (design.md §8.5). SSH and a
// custom Transport are mutually exclusive; without a secure transport New
// refuses to fall back to plaintext TCP.
type RemoteConfig struct {
	Endpoints      []Endpoint
	SSH            transport.SSHConfig
	Transport      transport.Transport
	ConnectTimeout time.Duration
}

// Endpoint is one remote UNO target reachable from the SSH server
// (design.md §7.2). Address is what the SSH server can reach, not a public
// address of the Go client.
type Endpoint struct {
	ID      string
	Network string
	Address string
}

// PoolConfig bounds concurrency and queueing (design.md §10.4). QueueSize must
// be positive; the pool never queues without bound. MaxTasksPerWorker and
// MaxWorkerLifetime are optional recycling thresholds (design.md §19); zero
// disables them.
type PoolConfig struct {
	MaxWorkers        int
	QueueSize         int
	MaxTasksPerWorker int
	MaxWorkerLifetime time.Duration
}

// TimeoutConfig holds the conversion deadline (design.md §8.3). TaskTimeout is
// the per-task ceiling combined with the caller's context; zero leaves the
// engine default. Connection timeouts live in RemoteConfig and SSHConfig.
type TimeoutConfig struct {
	TaskTimeout time.Duration
}

// Option mutates Config.
type Option func(*Config)

// WithConfig replaces the configuration. A logger set with WithLogger is
// preserved so option order does not silently drop it.
func WithConfig(cfg Config) Option { //nolint:gocritic // hugeParam: Config is a value-type option argument (design.md §8.3).
	return func(c *Config) {
		logger := c.logger
		*c = cfg
		c.logger = logger
	}
}

// WithLogger injects the structured logger. Defaults to slog.Default().
func WithLogger(log *slog.Logger) Option {
	return func(c *Config) { c.logger = log }
}
