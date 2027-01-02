// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestOptionsValidation(t *testing.T) {
	t.Run("valid minimal", func(t *testing.T) {
		o := optsFor(1)
		if err := o.validate(1); err != nil {
			t.Fatalf("valid options rejected: %v", err)
		}

		if got := o.maxWorkers(1); got != 1 {
			t.Fatalf("default maxWorkers = %d, want 1", got)
		}
	})

	t.Run("no endpoints", func(t *testing.T) {
		o := optsFor(1)

		o.Endpoints = nil
		if err := o.validate(0); err == nil {
			t.Fatal("empty endpoints accepted")
		}
	})

	t.Run("max workers bounds", func(t *testing.T) {
		o := optsFor(2)

		o.MaxWorkers = 0
		if err := o.validate(2); err != nil {
			t.Fatalf("unset MaxWorkers rejected: %v", err)
		}

		o.MaxWorkers = 3
		if err := o.validate(2); err == nil {
			t.Fatal("MaxWorkers above endpoint count accepted")
		}

		o.MaxWorkers = -1
		if err := o.validate(2); err == nil {
			t.Fatal("negative MaxWorkers accepted")
		}
	})

	t.Run("worker timeout", func(t *testing.T) {
		o := optsFor(1)

		o.WorkerTimeout = 0
		if err := o.validate(1); err == nil {
			t.Fatal("zero worker timeout accepted")
		}
	})

	t.Run("export watch interval", func(t *testing.T) {
		o := optsFor(1)
		if o.ExportWatchInterval != DefaultExportWatchInterval {
			t.Fatalf("default export watch interval = %v, want %v", o.ExportWatchInterval, DefaultExportWatchInterval)
		}

		WithExportWatchInterval(time.Millisecond)(&o)

		if err := o.validate(1); err != nil {
			t.Fatalf("1ms export watch interval rejected: %v", err)
		}

		for _, d := range []time.Duration{0, -time.Second, 999 * time.Microsecond} {
			o = optsFor(1)
			WithExportWatchInterval(d)(&o)

			if err := o.validate(1); err == nil {
				t.Fatalf("export watch interval %v accepted", d)
			}
		}
	})

	t.Run("nil logger", func(t *testing.T) {
		o := optsFor(1)

		o.Logger = nil
		if err := o.validate(1); err == nil {
			t.Fatal("nil logger accepted")
		}
	})

	t.Run("reconnect policy", func(t *testing.T) {
		o := optsFor(1)

		o.ReconnectPolicy = worker.ReconnectPolicy{MaxAttempts: 1, InitialInterval: 0, BackoffFactor: 2, MaxInterval: time.Second, TotalWindow: time.Second}
		if err := o.validate(1); err == nil {
			t.Fatal("invalid reconnect policy accepted")
		}
		// The zero policy falls back to the pool default.
		o.ReconnectPolicy = worker.ReconnectPolicy{}
		if err := o.validate(1); err != nil {
			t.Fatalf("zero reconnect policy rejected: %v", err)
		}
	})

	t.Run("task retry budget", func(t *testing.T) {
		for _, attempts := range []int{-1, 0, 1, MaxTaskRetries, MaxTaskRetries + 1} {
			o := optsFor(1)
			o.Retry.MaxAttempts = attempts

			err := o.validate(1)
			if invalid := attempts < 0 || attempts > MaxTaskRetries; (err != nil) != invalid {
				t.Errorf("validate %d task retries: err=%v, want invalid=%v", attempts, err, invalid)
			}
		}
	})

	t.Run("limits", func(t *testing.T) {
		o := optsFor(1)

		o.Limits = Limits{MaxInputSize: -1}
		if err := o.validate(1); err == nil {
			t.Fatal("negative input limit accepted")
		}

		o = optsFor(1)

		o.Limits = Limits{AllowedDirs: []string{" "}}
		if err := o.validate(1); err == nil {
			t.Fatal("blank allowed dir accepted")
		}
	})

	t.Run("buffer relations", func(t *testing.T) {
		o := optsFor(1)

		o.StreamBufferSize = 0
		if err := o.validate(1); err == nil {
			t.Fatal("zero stream buffer accepted")
		}

		o = optsFor(1)

		o.MaxBufferSize = 1
		if err := o.validate(1); err == nil {
			t.Fatal("max buffer below stream buffer accepted")
		}

		o = optsFor(1)

		o.SpillThreshold = 1
		if err := o.validate(1); err == nil {
			t.Fatal("spill threshold below stream buffer accepted")
		}
	})

	t.Run("temp sizes", func(t *testing.T) {
		o := optsFor(1)

		o.MaxTempFileSize = 0
		if err := o.validate(1); err == nil {
			t.Fatal("zero temp file size accepted")
		}

		o = optsFor(1)

		o.TempFileQuota = -5
		if err := o.validate(1); err == nil {
			t.Fatal("negative quota accepted")
		}
	})

	t.Run("stream prefetch", func(t *testing.T) {
		o := optsFor(1)
		o.MaxWorkers = 1

		// Prefetch is queue depth, not concurrency: it may exceed MaxWorkers.
		o.StreamPrefetch = 8
		if err := o.validate(1); err != nil {
			t.Fatalf("prefetch above MaxWorkers rejected: %v", err)
		}

		for _, prefetch := range []int{-1, math.MaxInt} {
			o.StreamPrefetch = prefetch
			if err := o.validate(1); err == nil {
				t.Fatalf("invalid prefetch %d accepted", prefetch)
			}
		}
	})

	t.Run("health tuning", func(t *testing.T) {
		o := optsFor(1)

		o.HealthCheckInterval = 0
		if err := o.validate(1); err == nil {
			t.Fatal("zero health interval accepted")
		}
	})
}

func TestEndpointOptionMutualExclusion(t *testing.T) {
	o := defaultOptions()
	WithEndpoint("127.0.0.1:2002")(&o)
	WithEndpoints([]string{"127.0.0.1:2002"})(&o)

	if err := o.validate(1); err == nil {
		t.Fatal("combined endpoint options accepted")
	}

	o = defaultOptions()
	WithEndpoint("127.0.0.1:2002")(&o)

	if err := o.validate(1); err != nil {
		t.Fatalf("single WithEndpoint rejected: %v", err)
	}
}

func TestSetupTempDir(t *testing.T) {
	t.Run("default is owned and 0700", func(t *testing.T) {
		dir, owned, err := setupTempDir("")
		if err != nil {
			t.Fatalf("default temp dir: %v", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()

		if !owned {
			t.Fatal("default dir must be owned")
		}

		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("perm = %v, want 0700", info.Mode().Perm())
		}
	})

	t.Run("missing dir rejected", func(t *testing.T) {
		if _, _, err := setupTempDir(filepath.Join(t.TempDir(), "nope")); err == nil {
			t.Fatal("missing temp dir accepted")
		}
	})

	t.Run("wrong permissions rejected", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // 0755 is intentionally lax: the test exercises the rejection path.
			t.Fatalf("chmod: %v", err)
		}

		if _, _, err := setupTempDir(dir); err == nil {
			t.Fatal("0755 temp dir accepted")
		}

		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // restores the required 0700 mode for the acceptance path.
			t.Fatalf("chmod: %v", err)
		}

		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}

		if path, owned, err := setupTempDir(dir); err != nil || owned || path != want {
			t.Fatalf("setupTempDir = %q, %v, %v, want %q, false, nil", path, owned, err, want)
		}
	})

	t.Run("file rejected", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		if _, _, err := setupTempDir(file); err == nil {
			t.Fatal("file accepted as temp dir")
		}
	})
}

func TestDefaultOptionsAreDocumentedValues(t *testing.T) {
	o := defaultOptions()
	if o.WorkerTimeout != 90*time.Second {
		t.Errorf("worker timeout = %s", o.WorkerTimeout)
	}

	if o.ExportWatchInterval != DefaultExportWatchInterval || DefaultExportWatchInterval != 100*time.Millisecond {
		t.Errorf("default export watch interval = %s", o.ExportWatchInterval)
	}

	if o.StreamBufferSize != 64<<10 {
		t.Errorf("stream buffer = %d", o.StreamBufferSize)
	}

	if o.MaxBufferSize != 8<<20 {
		t.Errorf("max buffer = %d", o.MaxBufferSize)
	}

	if o.SpillThreshold != 8<<20 {
		t.Errorf("spill threshold = %d", o.SpillThreshold)
	}

	if o.MaxTempFileSize != 256<<20 {
		t.Errorf("max temp file size = %d", o.MaxTempFileSize)
	}

	if o.TempFileQuota != 1<<30 {
		t.Errorf("temp quota = %d", o.TempFileQuota)
	}

	if o.Limits.MaxOutputSize != DefaultMaxOutputSize {
		t.Errorf("default max output size = %d, want %d", o.Limits.MaxOutputSize, DefaultMaxOutputSize)
	}

	if o.Logger != slog.Default() {
		t.Error("default logger must be slog.Default()")
	}
}

func TestOptionSetters(t *testing.T) {
	var o Options
	WithEndpoint("127.0.0.1:2002")(&o)

	if len(o.Endpoints) != 1 || o.Endpoints[0] != "127.0.0.1:2002" || !o.endpointSet {
		t.Errorf("WithEndpoint failed: %#v", o)
	}

	WithEndpoints([]string{"127.0.0.1:2002", "127.0.0.1:2003"})(&o)

	if len(o.Endpoints) != 2 || !o.endpointsSet {
		t.Errorf("WithEndpoints failed: %#v", o)
	}

	WithMaxWorkers(4)(&o)

	if o.MaxWorkers != 4 {
		t.Errorf("WithMaxWorkers failed: %d", o.MaxWorkers)
	}

	WithQueueSize(256)(&o)

	if o.QueueSize != 256 {
		t.Errorf("WithQueueSize failed: %d", o.QueueSize)
	}

	WithRecycling(100, 10*time.Minute)(&o)

	if o.MaxTasksPerWorker != 100 || o.MaxWorkerLifetime != 10*time.Minute {
		t.Errorf("WithRecycling failed: %d, %v", o.MaxTasksPerWorker, o.MaxWorkerLifetime)
	}

	WithWorkerTimeout(30 * time.Second)(&o)

	if o.WorkerTimeout != 30*time.Second {
		t.Errorf("WithWorkerTimeout failed: %v", o.WorkerTimeout)
	}

	rp := worker.ReconnectPolicy{MaxAttempts: 3}
	WithReconnectPolicy(rp)(&o)

	if o.ReconnectPolicy.MaxAttempts != 3 {
		t.Errorf("WithReconnectPolicy failed: %#v", o.ReconnectPolicy)
	}

	ret := RetryPolicy{}
	WithRetryPolicy(ret)(&o)

	if o.Retry.MaxAttempts != 0 {
		t.Errorf("WithRetryPolicy failed: %#v", o.Retry)
	}

	logger := slog.New(slog.DiscardHandler)
	WithLogger(logger)(&o)

	if o.Logger != logger {
		t.Errorf("WithLogger failed")
	}

	WithLimits(100, 200, "/tmp/allowed")(&o)

	if o.Limits.MaxInputSize != 100 || o.Limits.MaxOutputSize != 200 || len(o.Limits.AllowedDirs) != 1 {
		t.Errorf("WithLimits failed: %#v", o.Limits)
	}

	WithStreamBufferSize(8192)(&o)

	if o.StreamBufferSize != 8192 {
		t.Errorf("WithStreamBufferSize failed: %d", o.StreamBufferSize)
	}

	WithMaxBufferSize(65536)(&o)

	if o.MaxBufferSize != 65536 {
		t.Errorf("WithMaxBufferSize failed: %d", o.MaxBufferSize)
	}

	WithSpillThreshold(1024)(&o)

	if o.SpillThreshold != 1024 {
		t.Errorf("WithSpillThreshold failed: %d", o.SpillThreshold)
	}

	WithMaxTempFileSize(2048)(&o)

	if o.MaxTempFileSize != 2048 {
		t.Errorf("WithMaxTempFileSize failed: %d", o.MaxTempFileSize)
	}

	WithTempFileQuota(4096)(&o)

	if o.TempFileQuota != 4096 {
		t.Errorf("WithTempFileQuota failed: %d", o.TempFileQuota)
	}

	WithTempDir("/custom/temp")(&o)

	if o.TempDir != "/custom/temp" {
		t.Errorf("WithTempDir failed: %s", o.TempDir)
	}

	WithStreamPrefetch(8)(&o)

	if o.StreamPrefetch != 8 {
		t.Errorf("WithStreamPrefetch failed: %d", o.StreamPrefetch)
	}

	WithHealthCheck(5*time.Second, 2*time.Second, 3)(&o)

	if o.HealthCheckInterval != 5*time.Second || o.HealthCheckTimeout != 2*time.Second || o.HealthCheckFailures != 3 {
		t.Errorf("WithHealthCheck failed: %#v", o)
	}

	dialCalled := false
	dialFn := func(ctx context.Context, endpoint string, log *slog.Logger) (worker.Session, error) {
		dialCalled = true
		return nil, errors.New("test dial error")
	}
	WithPoolDial(dialFn)(&o)

	if o.PoolDial == nil {
		t.Fatalf("WithPoolDial failed")
	}

	_, _ = o.PoolDial(context.Background(), "addr", nil)

	if !dialCalled {
		t.Errorf("WithPoolDial injected function not invoked")
	}
}

type failingTransport struct{ err error }

func (f failingTransport) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, f.err
}

func TestWithTransportDialWiresFailure(t *testing.T) {
	want := errors.New("dial failed")
	o := defaultOptions()
	WithTransportDial(failingTransport{err: want})(&o)

	if o.PoolDial == nil {
		t.Fatal("WithTransportDial did not install a pool dial")
	}

	_, err := o.PoolDial(context.Background(), "127.0.0.1:2002", slog.Default())
	if !errors.Is(err, want) {
		t.Fatalf("PoolDial error = %v, want %v", err, want)
	}
}

func TestOptionsValidateReconnectPolicyDefaultsAndMaxAttempts(t *testing.T) {
	o := optsFor(1)
	o.ReconnectPolicy = worker.ReconnectPolicy{}

	if err := o.validate(1); err != nil {
		t.Fatalf("zero reconnect policy rejected: %v", err)
	}

	if o.ReconnectPolicy != worker.DefaultReconnectPolicy {
		t.Fatalf("ReconnectPolicy = %+v, want %+v", o.ReconnectPolicy, worker.DefaultReconnectPolicy)
	}

	o = optsFor(1)
	o.ReconnectPolicy = worker.ReconnectPolicy{
		MaxAttempts:     0,
		InitialInterval: time.Millisecond,
		BackoffFactor:   1,
		MaxInterval:     time.Millisecond,
		TotalWindow:     time.Second,
	}

	if err := o.validate(1); err == nil {
		t.Fatal("non-zero ReconnectPolicy with MaxAttempts=0 accepted")
	}
}

func TestOptionSlicesCloned(t *testing.T) {
	eps := []string{"127.0.0.1:2002"}
	dirs := []string{"/tmp/a"}

	var o Options
	WithEndpoints(eps)(&o)
	WithLimits(0, 0, dirs...)(&o)

	eps[0] = "127.0.0.1:9999"
	dirs[0] = "/tmp/mutated"

	if o.Endpoints[0] != "127.0.0.1:2002" {
		t.Fatalf("WithEndpoints aliased caller slice: %v", o.Endpoints)
	}

	if o.Limits.AllowedDirs[0] != "/tmp/a" {
		t.Fatalf("WithLimits aliased caller slice: %v", o.Limits.AllowedDirs)
	}
}

func TestWithProcessReady(t *testing.T) {
	o := optsFor(1)
	if o.ProcessReady != nil {
		t.Fatal("ProcessReady is non-nil by default, want nil")
	}

	ready := func(context.Context, string) error { return nil }
	WithProcessReady(ready)(&o)

	if o.ProcessReady == nil {
		t.Fatal("WithProcessReady did not set Options.ProcessReady")
	}

	var called bool

	WithProcessReady(func(context.Context, string) error {
		called = true
		return nil
	})(&o)

	if err := o.ProcessReady(context.Background(), "127.0.0.1:2002"); err != nil || !called {
		t.Fatalf("ProcessReady hook = err %v, called %v; want nil, true", err, called)
	}

	WithProcessReady(nil)(&o)

	if o.ProcessReady != nil {
		t.Fatal("WithProcessReady(nil) did not clear Options.ProcessReady")
	}
}

// optsFor builds a minimally valid Options for mutation in validation tests.
func optsFor(endpoints int) Options {
	o := defaultOptions()

	o.Endpoints = make([]string, endpoints)
	for i := range o.Endpoints {
		o.Endpoints[i] = "127.0.0.1:200" + string(rune('0'+i))
	}
	return o
}
