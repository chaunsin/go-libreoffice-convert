// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"log/slog"
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	valid := []Config{
		{Mode: ModeStandalone},
		{Mode: ModeRemote},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkers: 2, QueueSize: 8, MaxTasksPerWorker: 10, MaxWorkerLifetime: time.Minute}},
	}
	for i, cfg := range valid {
		if err := cfg.validate(); err != nil {
			t.Errorf("valid case %d rejected: %v", i, err)
		}
	}

	invalid := []Config{
		{Mode: Mode(99)},
		{Mode: ModeStandalone, Standalone: StandaloneConfig{WorkerCount: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkers: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{QueueSize: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxTasksPerWorker: -1}},
		{Mode: ModeStandalone, Pool: PoolConfig{MaxWorkerLifetime: -time.Second}},
		{Mode: ModeStandalone, Timeout: TimeoutConfig{TaskTimeout: -time.Second}},
	}
	for i, cfg := range invalid {
		if err := cfg.validate(); err == nil {
			t.Errorf("invalid case %d accepted", i)
		}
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
