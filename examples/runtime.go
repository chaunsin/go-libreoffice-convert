// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// sceneCapabilities reads the immutable runtime snapshot: product/version,
// the measured Filter table and an explicit refresh (FR-14).
func sceneCapabilities(ctx context.Context, args []string) error {
	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	rt, err := c.Runtime(ctx)
	if err != nil {
		return fmt.Errorf("runtime: %w", err)
	}

	_, _ = fmt.Fprintf(os.Stdout, "runtime: %s %s (BuildID=%q Platform=%q; empty means no stable remote UNO source)\n",
		rt.ProductName, rt.Version, rt.BuildID, rt.Platform)

	caps, err := c.Capabilities(ctx)
	if err != nil {
		return fmt.Errorf("capabilities: %w", err)
	}

	_, _ = fmt.Fprintf(os.Stdout, "capabilities: %d filters from %s (snapshot taken %s)\n",
		len(caps.Filters), caps.Endpoint, caps.ConnectedAt.Format(time.RFC3339))

	shown := 0

	for _, f := range caps.Filters {
		if !f.Export || !strings.Contains(strings.ToLower(f.Type), "pdf") {
			continue
		}

		_, _ = fmt.Fprintf(os.Stdout, "  pdf filter: %s service=%s extensions=%v default=%t\n",
			f.Name, f.DocumentService, f.Extensions, f.Default)

		shown++
		if shown == 3 {
			break
		}
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		return fmt.Errorf("refreshCapabilities: %w", err)
	}

	_, _ = fmt.Fprintln(os.Stdout, "capabilities refreshed (reconnect also refreshes automatically)")
	return nil
}

// sceneOptions assembles a production-style configuration: structured logger,
// deadlines, health checks, reconnect policy, security limits and streaming
// quotas. Every illegal value would be rejected by New() (AC-013).
func sceneOptions(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	tempDir, err := os.MkdirTemp("", "lo-example-temp-")
	if err != nil {
		return fmt.Errorf("create private temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	allowedSrc, err := filepath.Abs(filepath.Dir(src))
	if err != nil {
		return err
	}

	allowedDst, err := filepath.Abs(dir)
	if err != nil {
		return err
	}

	opts := []loconvert.Option{
		loconvert.WithLogger(slog.Default()),
		loconvert.WithTaskTimeout(60 * time.Second),
		loconvert.WithHealthCheck(5*time.Second, 2*time.Second, 3),
		loconvert.WithReconnectPolicy(loconvert.ReconnectPolicy{
			MaxAttempts: 5, InitialInterval: 200 * time.Millisecond,
			BackoffFactor: 2, MaxInterval: 5 * time.Second, TotalWindow: 30 * time.Second,
		}),
		loconvert.WithLimits(32<<20, 32<<20, allowedSrc, allowedDst),
		loconvert.WithStreamBufferSize(64 << 10),
		loconvert.WithSpillThreshold(1 << 20),
		loconvert.WithMaxTempFileSize(16 << 20),
		loconvert.WithTempFileQuota(64 << 20),
		loconvert.WithTempDir(tempDir),
		// StreamPrefetch sets the stream result buffering depth (independent of
		// MaxWorkers; zero uses the engine default of 2).
		loconvert.WithStreamPrefetch(1),
	}

	c, err := newConverter(opts...)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	res, err := c.Convert(ctx, baseRequest(src, filepath.Join(dir, "options.pdf")))
	if err != nil {
		return fmt.Errorf("configured Convert: %w", err)
	}

	printResult("options", res)

	_, _ = fmt.Fprintf(os.Stdout, "limits: 32MiB in/out, whitelist=[%s %s], temp quota=64MiB\n", allowedSrc, allowedDst)
	return nil
}

// sceneMetrics reads the cumulative resource counters after a short burst.
// Path inputs produce no staging; byte-stream inputs do, so the example mixes
// both to make Spills / StagedBytes observable.
func sceneMetrics(ctx context.Context, args []string) error {
	srcs, err := sources(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	data, err := os.ReadFile(srcs[0]) //nolint:gosec // src comes from the caller or the checked-in fixture.
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}

	c, err := newConverter(
		loconvert.WithStreamBufferSize(1<<10),
		loconvert.WithSpillThreshold(1<<10),
	)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	for i := range 5 {
		req := baseRequest(srcs[i%len(srcs)], filepath.Join(dir, fmt.Sprintf("metrics-%d.pdf", i)))

		var sink bytes.Buffer

		if i%2 == 1 {
			req = &loconvert.Request{
				SourceReader:      bytes.NewReader(data),
				DestinationWriter: &sink,
				OutputFormat:      "pdf",
			}
		}

		res, convErr := c.Convert(ctx, req)
		if convErr != nil {
			return fmt.Errorf("convert %d: %w", i, convErr)
		}

		printResult(fmt.Sprintf("metrics[%d]", i), res)
	}

	m := c.Metrics()
	_, _ = fmt.Fprintf(os.Stdout, "metrics: started=%d succeeded=%d failed=%d spills=%d staged=%dB buffered=%dB backpressure=%s liveFiles=%d\n",
		m.TasksStarted, m.TasksSucceeded, m.TasksFailed, m.Spills,
		m.StagedBytes, m.BufferedBytes, time.Duration(m.BackpressureNs), m.TempFilesLive)
	return nil
}

// sceneMultiWorker binds one Worker per endpoint (A2). Set
// EXAMPLE_ENDPOINTS=host1:port1,host2:port2 to exercise real concurrency;
// without it the example degrades to one endpoint and says so explicitly.
func sceneMultiWorker(ctx context.Context, args []string) error {
	raw := os.Getenv("EXAMPLE_ENDPOINTS")
	endpoints := []string{endpoint()}

	if raw != "" {
		endpoints = make([]string, 0, strings.Count(raw, ",")+1)

		for ep := range strings.SplitSeq(raw, ",") {
			if trimmed := strings.TrimSpace(ep); trimmed != "" {
				endpoints = append(endpoints, trimmed)
			}
		}

		if len(endpoints) == 0 {
			return errors.New("EXAMPLE_ENDPOINTS must contain at least one non-empty endpoint")
		}
	} else {
		_, _ = fmt.Fprintln(os.Stdout, "EXAMPLE_ENDPOINTS not set: using a single endpoint (start two runtimes for real concurrency)")
	}

	srcs, err := sources(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	cfg := loconvert.Config{
		Mode: loconvert.ModeRemote,
		Remote: loconvert.RemoteConfig{
			Endpoints: make([]loconvert.Endpoint, 0, len(endpoints)),
			// The example operator points EXAMPLE_ENDPOINTS at trusted
			// runtimes, so plaintext TCP is an explicit trust decision.
			Transport: transport.NewTCP(),
		},
		Pool: loconvert.PoolConfig{MaxWorkers: len(endpoints)},
	}

	for i, ep := range endpoints {
		cfg.Remote.Endpoints = append(cfg.Remote.Endpoints, loconvert.Endpoint{
			ID: fmt.Sprintf("example-%d", i), Address: ep,
		})
	}

	c, err := loconvert.New(loconvert.WithConfig(cfg))
	if err != nil {
		return fmt.Errorf("loconvert.New (multi-worker): %w", err)
	}
	defer func() { _ = c.Close() }()

	requests := make([]*loconvert.Request, 0, 12)
	for i := range 12 {
		requests = append(requests, baseRequest(srcs[i%len(srcs)], filepath.Join(dir, fmt.Sprintf("multi-%02d.pdf", i))))
	}

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		return fmt.Errorf("convertBatch: %w", err)
	}

	for i, res := range results {
		if res.Err != nil {
			return fmt.Errorf("task %d: %w", i, res.Err)
		}
	}

	_, _ = fmt.Fprintf(os.Stdout, "multiworker: %d tasks over %d endpoints, metrics.succeeded=%d\n",
		len(results), len(endpoints), c.Metrics().TasksSucceeded)
	return nil
}
