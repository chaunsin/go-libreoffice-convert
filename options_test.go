// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

func TestReconnectBackoffFactor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		factor float64
		valid  bool
	}{
		{"constant", 1, true},
		{"exponential", 2, true},
		{"decreasing", 0.5, false},
		{"NaN", math.NaN(), false},
		{"infinite", math.Inf(1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Reconnect: ReconnectPolicy{
				MaxAttempts: 2, InitialInterval: time.Second, BackoffFactor: tc.factor,
				MaxInterval: time.Minute, TotalWindow: time.Minute,
			}}

			err := cfg.validate()
			if (err == nil) != tc.valid || (err != nil && !errors.Is(err, &Error{Code: ErrInvalidConfig})) {
				t.Fatalf("factor %v: err = %v, want valid=%v", tc.factor, err, tc.valid)
			}
		})
	}
}

func TestConfigValidate(t *testing.T) {
	valid := []Config{
		{Mode: ModeStandalone},
		{
			Mode: ModeRemote,
			Remote: RemoteConfig{
				Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}},
				Transport: transport.NewTCP(),
			},
		},
		{
			Mode:       ModeStandalone,
			Standalone: StandaloneConfig{WorkerCount: 2},
			Pool:       PoolConfig{MaxWorkers: 2, QueueSize: 8, MaxTasksPerWorker: 10, MaxWorkerLifetime: time.Minute},
		},
		{
			Mode: ModeRemote,
			Remote: RemoteConfig{
				Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}, {Address: "127.0.0.1:2003"}},
				SSH:       transport.SSHConfig{Address: "ssh.example.com:22"},
			},
			Pool: PoolConfig{MaxWorkers: 2},
		},
	}
	for i, cfg := range valid {
		if err := cfg.validate(); err != nil {
			t.Errorf("valid case %d rejected: %v", i, err)
		}
	}

	invalid := []Config{
		{Mode: Mode(99)},
		{Mode: ModeRemote},
		{Mode: ModeRemote, Remote: RemoteConfig{Transport: transport.NewTCP()}},
		{Mode: ModeRemote, Remote: RemoteConfig{Endpoints: []Endpoint{{Address: "  "}}, Transport: transport.NewTCP()}},
		{Mode: ModeRemote, Remote: RemoteConfig{Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}}}},
		{Mode: ModeRemote, Remote: RemoteConfig{
			Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}},
			SSH:       transport.SSHConfig{Address: "ssh.example.com:22"},
			Transport: transport.NewTCP(),
		}},
		{Mode: ModeRemote, Remote: RemoteConfig{
			Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}},
			SSH:       transport.SSHConfig{User: "uno"},
		}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkers: 2}},
		{Mode: ModeStandalone, Standalone: StandaloneConfig{WorkerCount: 2}, Pool: PoolConfig{MaxWorkers: 3}},
		{Mode: ModeRemote, Remote: RemoteConfig{
			Endpoints: []Endpoint{{Address: "127.0.0.1:2002"}},
			Transport: transport.NewTCP(),
		}, Pool: PoolConfig{MaxWorkers: 2}},
		{Mode: ModeStandalone, Standalone: StandaloneConfig{WorkerCount: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkers: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{QueueSize: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxTasksPerWorker: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkerLifetime: -time.Second}},
		{Mode: ModeStandalone, Timeout: TimeoutConfig{TaskTimeout: -time.Second}},
		{Mode: ModeStandalone, Limits: Limits{MaxInputSize: -1}},
		{Mode: ModeStandalone, Limits: Limits{MaxOutputSize: -1}},
		{Mode: ModeStandalone, Limits: Limits{AllowedDirs: []string{" "}}},
		{Mode: ModeStandalone, Stream: StreamConfig{BufferSize: -1}},
		{Mode: ModeStandalone, Stream: StreamConfig{SpillThreshold: -1}},
		{Mode: ModeStandalone, Stream: StreamConfig{MaxTempFileSize: -1}},
		{Mode: ModeStandalone, Stream: StreamConfig{TempFileQuota: -1}},
		{Mode: ModeStandalone, Stream: StreamConfig{Prefetch: -1}},
		{Mode: ModeStandalone, Stream: StreamConfig{ExportWatchInterval: -time.Second}},
		{Mode: ModeStandalone, Stream: StreamConfig{ExportWatchInterval: 500 * time.Microsecond}},
		{Mode: ModeStandalone, Stream: StreamConfig{BufferSize: 16 << 20}},
		{Mode: ModeStandalone, Stream: StreamConfig{SpillThreshold: 1024}},
		{Mode: ModeStandalone, Health: HealthConfig{Interval: -time.Second}},
		{Mode: ModeStandalone, Health: HealthConfig{Timeout: -time.Second}},
		{Mode: ModeStandalone, Health: HealthConfig{Failures: -1}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 0, InitialInterval: time.Second}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 3, InitialInterval: 0}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 3, InitialInterval: time.Second, BackoffFactor: 0.5}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 3, InitialInterval: time.Second, BackoffFactor: 2, MaxInterval: time.Millisecond}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 3, InitialInterval: time.Second, BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 0}},
	}
	for i, cfg := range invalid {
		if err := cfg.validate(); err == nil {
			t.Errorf("invalid case %d accepted", i)
		} else if !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
			t.Errorf("invalid case %d code = %v, want INVALID_CONFIG", i, err)
		}
	}
}

// TestConfigValidateTuningAccepts checks legal tuning combinations, including
// a prefetch independent of MaxWorkers and a fully specified reconnect policy.
func TestConfigValidateTuningAccepts(t *testing.T) {
	valid := []Config{
		{Mode: ModeStandalone, Limits: Limits{MaxInputSize: 1 << 20, MaxOutputSize: 1 << 20, AllowedDirs: []string{"/tmp"}}},
		{Mode: ModeStandalone, Stream: StreamConfig{Prefetch: 2}},
		{Mode: ModeStandalone, Stream: StreamConfig{ExportWatchInterval: time.Second}},
		{Mode: ModeStandalone, Stream: StreamConfig{BufferSize: 1 << 20, SpillThreshold: 1 << 20, MaxTempFileSize: 1 << 20, TempFileQuota: 1 << 20, Prefetch: 1}},
		{Mode: ModeRemote, Remote: RemoteConfig{Endpoints: []Endpoint{{Address: "a:1"}, {Address: "b:2"}}, Transport: transport.NewTCP()}, Stream: StreamConfig{Prefetch: 2}},
		{Mode: ModeStandalone, Health: HealthConfig{Interval: 5 * time.Second, Timeout: 2 * time.Second, Failures: 3}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 5, InitialInterval: 200 * time.Millisecond, BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 30 * time.Second}},
		{Mode: ModeStandalone, Reconnect: ReconnectPolicy{MaxAttempts: 1, InitialInterval: time.Second, BackoffFactor: 1, MaxInterval: time.Second, TotalWindow: time.Second}},
	}
	for i, cfg := range valid {
		if err := cfg.validate(); err != nil {
			t.Errorf("valid case %d rejected: %v", i, err)
		}
	}
}

// TestWithLimitsExplicitZero checks the MaxOutputSize semantics: a zero-value
// Config keeps the 512MiB engine default, while WithLimits(..., 0, ...)
// disables the cap explicitly.
func TestWithLimitsExplicitZero(t *testing.T) {
	var cfg Config
	if cfg.limitsSet {
		t.Fatal("zero Config must not mark limits as explicitly set")
	}

	WithLimits(0, 0)(&cfg)

	if !cfg.limitsSet || cfg.Limits.MaxOutputSize != 0 {
		t.Fatalf("WithLimits(0,0) = %+v, limitsSet=%t", cfg.Limits, cfg.limitsSet)
	}

	WithLimits(1<<20, 2<<20, "/tmp")(&cfg)

	if cfg.Limits.MaxInputSize != 1<<20 || cfg.Limits.MaxOutputSize != 2<<20 || len(cfg.Limits.AllowedDirs) != 1 {
		t.Fatalf("WithLimits = %+v", cfg.Limits)
	}
}

// TestWithLimitsClonesAllowedDirs checks that mutating the caller's slice after
// WithLimits does not change the configured whitelist.
func TestWithLimitsClonesAllowedDirs(t *testing.T) {
	dirs := []string{"/tmp/first"}

	var cfg Config

	WithLimits(1<<20, 2<<20, dirs...)(&cfg)

	dirs[0] = "/tmp/mutated"

	if got := cfg.Limits.AllowedDirs; len(got) != 1 || got[0] != "/tmp/first" {
		t.Fatalf("AllowedDirs = %v, want caller slice isolated", got)
	}
}

// TestWithTuningOptions checks the remaining tuning options mutate Config.
func TestWithTuningOptions(t *testing.T) {
	var cfg Config
	WithStreamBufferSize(1024)(&cfg)
	WithSpillThreshold(2048)(&cfg)
	WithMaxTempFileSize(4096)(&cfg)
	WithTempFileQuota(8192)(&cfg)
	WithStreamPrefetch(1)(&cfg)
	WithTempDir("/tmp/staging")(&cfg)
	WithHealthCheck(time.Second, time.Second, 2)(&cfg)
	WithReconnectPolicy(ReconnectPolicy{MaxAttempts: 3})(&cfg)
	WithTaskTimeout(time.Minute)(&cfg)

	if cfg.Stream.BufferSize != 1024 || cfg.Stream.SpillThreshold != 2048 ||
		cfg.Stream.MaxTempFileSize != 4096 || cfg.Stream.TempFileQuota != 8192 ||
		cfg.Stream.Prefetch != 1 || cfg.Stream.TempDir != "/tmp/staging" {
		t.Fatalf("Stream = %+v", cfg.Stream)
	}

	if cfg.Health.Interval != time.Second || cfg.Health.Failures != 2 {
		t.Fatalf("Health = %+v", cfg.Health)
	}

	if cfg.Reconnect.MaxAttempts != 3 || cfg.Timeout.TaskTimeout != time.Minute {
		t.Fatalf("Reconnect/Timeout = %+v / %+v", cfg.Reconnect, cfg.Timeout)
	}
}

func TestWithExportWatchInterval(t *testing.T) {
	var cfg Config
	WithExportWatchInterval(250 * time.Millisecond)(&cfg)

	if cfg.Stream.ExportWatchInterval != 250*time.Millisecond {
		t.Fatalf("export watch interval = %v, want 250ms", cfg.Stream.ExportWatchInterval)
	}
}

func TestWithConfigPreservesLogger(t *testing.T) {
	log := slog.New(slog.DiscardHandler)

	var cfg Config
	WithLogger(log)(&cfg)
	WithConfig(Config{Mode: ModeRemote})(&cfg)

	if cfg.Mode != ModeRemote {
		t.Fatalf("mode = %d, want remote", cfg.Mode)
	}

	if cfg.logger != log {
		t.Fatal("WithConfig dropped the logger set by WithLogger")
	}
}
