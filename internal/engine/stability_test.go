// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// Stability suite (FR-17 / AC-020). The thousand-conversion gate runs a
// single worker through N conversions, proves the SDK side does not fail,
// watches memory and goroutines, and verifies no staging residue. The fault
// scenarios already covered by integration_test.go (corrupt input, encrypted
// documents, unwritable output, idle kill/reconnect) are referenced from the
// stability record instead of being duplicated here.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// TestStabilityConversions is the AC-020 gate: one worker, N conversions,
// zero SDK-side failures, no staging residue, no goroutine growth, and a
// measured memory curve.
func TestStabilityConversions(t *testing.T) {
	var (
		loFailures int
		mu         sync.Mutex
		n          = stabilityN(t)
		c          = newConverterForTest(t)
		outDir     = t.TempDir()
		base       = runtime.NumGoroutine()
		curve      = []memSample{sampleMemory(0)}
		start      = time.Now()
	)

	for i := 1; i <= n; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)

		res, convErr := c.Convert(ctx, Request{
			Source:           "testdata/sample.docx",
			Destination:      filepath.Join(outDir, fmt.Sprintf("out-%04d.pdf", i)),
			Format:           "pdf",
			AutoDetectFilter: true,
			ReadOnly:         true,
		})

		cancel()

		if convErr != nil || res.Err != nil {
			// LO-side failures are classified and counted separately
			// (AC-020); SDK-side failures (panic, protocol, leaks) are
			// hard failures of the gate.
			mu.Lock()
			loFailures++
			mu.Unlock()

			t.Errorf("iteration %d: %v / %v", i, convErr, res.Err)
			continue
		}

		switch {
		case i == 1 || i == n/2 || i == n:
			curve = append(curve, sampleMemory(i))
		case i%50 == 0:
			curve = append(curve, sampleMemory(i))
		}
	}

	elapsed := time.Since(start)
	t.Logf("STABILITY %d conversions in %s (%.1f/s), LO-side failures=%d", n, elapsed, float64(n)/elapsed.Seconds(), loFailures)

	logMemoryCurve(t, curve)

	// No staging residue: every staged/export temp file is cleaned per task.
	residue, err := tempResidue(c)
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}

	if len(residue) != 0 {
		t.Fatalf("staging residue after %d conversions: %v", n, residue)
	}

	// Goroutine baseline: the pool keeps 1 worker + health machinery; a
	// growing count would mean connection or task leakage.
	runtime.GC()

	deadline := time.Now().Add(2 * time.Second)

	var after int
	for {
		after = runtime.NumGoroutine()
		if after <= base+5 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("goroutines grew from %d to %d (leak suspected)", base, after)
		}

		time.Sleep(10 * time.Millisecond)
		runtime.GC()
	}

	t.Logf("STABILITY goroutines base=%d after=%d", base, after)

	m := c.Metrics()
	t.Logf("STABILITY metrics started=%d succeeded=%d failed=%d spills=%d staged=%dKB backpressure=%s live=%d files",
		m.TasksStarted, m.TasksSucceeded, m.TasksFailed, m.Spills, m.StagedBytes/1024, time.Duration(m.BackpressureNs), m.TempFilesLive)

	if m.TasksSucceeded != uint64(n)-uint64(loFailures) {
		t.Fatalf("metrics succeeded=%d, want %d", m.TasksSucceeded, n-loFailures)
	}

	// Same input repeated: FR-17 asks for the repeated-input scenario
	// explicitly; 50 more runs on the identical source close it out.
	for i := range 50 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)

		res, convErr := c.Convert(ctx, Request{
			Source:           "testdata/sample.docx",
			Destination:      filepath.Join(outDir, fmt.Sprintf("repeat-%02d.pdf", i)),
			Format:           "pdf",
			AutoDetectFilter: true,
		})

		cancel()

		if convErr != nil || res.Err != nil {
			t.Fatalf("repeat %d: %v / %v", i, convErr, res.Err)
		}
	}

	residue, err = tempResidue(c)
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}

	if len(residue) != 0 {
		t.Fatalf("staging residue after repeats: %v", residue)
	}
}

// TestStabilityMidFlightDisconnect kills the runtime while conversions are in
// flight (FR-17: "conversion-time TCP disconnect"). The kill happens while a
// group of tasks is running; their exact stage is not fixed, but every task
// must converge on a classified failure or success (no hang/panic), and the
// pool must reconnect once the runtime is back. LO_TEST_ENDPOINT must point
// at a scratch runtime (the test kills it) and LO_TEST_SOFFICE at the binary
// used to respawn.
func TestStabilityMidFlightDisconnect(t *testing.T) {
	endpoint := testEndpoint(t)

	c := newConverterForTest(t,
		WithHealthCheck(200*time.Millisecond, 2*time.Second, 3),
		WithReconnectPolicy(worker.ReconnectPolicy{
			MaxAttempts: 120, InitialInterval: 250 * time.Millisecond,
			BackoffFactor: 1, MaxInterval: time.Second, TotalWindow: 30 * time.Second,
		}),
	)

	const parallel = 4

	type outcome struct {
		idx int
		res Result
	}

	results := make(chan outcome, parallel)
	begin := make(chan struct{})
	outDir := t.TempDir()

	for i := range parallel {
		go func(i int) {
			<-begin

			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()

			res, _ := c.Convert(ctx, Request{
				Source:           "testdata/sample.docx",
				Destination:      filepath.Join(outDir, fmt.Sprintf("mid-%d.pdf", i)),
				Format:           "pdf",
				AutoDetectFilter: true,
				ReadOnly:         true,
			})
			results <- outcome{idx: i, res: res}
		}(i)
	}

	close(begin)
	waitFor(t, 5*time.Second, "at least one task in flight", func() bool {
		return c.p.Stats().Busy > 0
	})

	killLO(t, endpoint)

	// Respawn immediately so waiting tasks can converge through a real
	// reconnection instead of burning their whole deadline (FR-09).
	spawnLO(t, endpoint)

	failures := 0

	for range parallel {
		o := <-results
		if o.res.Err == nil {
			continue
		}

		failures++

		var cerr *Error

		if !errors.As(o.res.Err, &cerr) {
			t.Fatalf("task %d error is %T, want *Error: %v", o.idx, o.res.Err, o.res.Err)
		}

		// FR-09 waiting-task outcomes: a task may observe the dead bridge,
		// hit its deadline, or be told the worker was removed / exhausted.
		switch cerr.Code {
		case CodeConnection, CodeTimeout, CodeProtocol, CodeIO, CodeWorkerUnavailable, CodeClosed:
			t.Logf("STABILITY mid-flight task %d code=%s op=%s", o.idx, cerr.Code, cerr.Op)
		default:
			t.Fatalf("task %d classified %s, want a FR-09 waiting-task outcome", o.idx, cerr.Code)
		}
	}

	if failures == 0 {
		t.Fatal("killing the runtime during conversions must fail at least one task")
	}

	t.Logf("STABILITY mid-flight %d/%d tasks failed after kill", failures, parallel)

	// No staging residue from the failed tasks.
	residue, err := tempResidue(c)
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}

	if len(residue) != 0 {
		t.Fatalf("staging residue after mid-flight failure: %v", residue)
	}

	// Prove the pool reconnects once the respawned runtime is listening
	// (the same strategy as the M3 reconnect lifecycle test).
	waitFor(t, 90*time.Second, "reconnect", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		_, capErr := c.Capabilities(ctx)
		return capErr == nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	out := filepath.Join(t.TempDir(), "after-reconnect.pdf")

	res2, convErr := c.Convert(ctx, Request{
		Source: "testdata/sample.docx", Destination: out, Format: "pdf",
		AutoDetectFilter: true, ReadOnly: true,
	})
	if convErr != nil || res2.Err != nil {
		t.Fatalf("convert after reconnect: %v / %v", convErr, res2.Err)
	}

	assertPDF(t, out)
	t.Log("STABILITY mid-flight disconnect recovered by reconnection")
}

// TestStabilityTimeoutResidue verifies the timeout path leaves no staging
// residue and the worker comes back (FR-17: "residual tasks after timeout").
func TestStabilityTimeoutResidue(t *testing.T) {
	// An endless reader plus a tiny staging quota makes the task block in
	// reserve() — the ctx-cancelable backpressure wait (AC-029) — until the
	// deadline fires. A blocked io.Pipe Read would NOT be cancelable.
	c := newConverterForTest(t,
		WithTempFileQuota(64<<10),
		WithStreamBufferSize(4<<10),
		WithSpillThreshold(1<<20),
	)

	res, err := c.Convert(context.Background(), Request{
		SourceReader:      endlessReader{},
		DestinationWriter: &bytes.Buffer{},
		Format:            "pdf",
		AutoDetectFilter:  true,
		Timeout:           300 * time.Millisecond,
	})

	if err == nil && res.Err == nil {
		t.Fatal("timeout must fail the task")
	}

	var cerr *Error

	if !errors.As(res.Err, &cerr) || cerr.Code != CodeTimeout {
		t.Fatalf("timeout classified %v, want TIMEOUT", res.Err)
	}

	// Give the cleanup defer a moment, then require an empty staging dir.
	waitFor(t, 5*time.Second, "staging cleanup", func() bool {
		names, listErr := tempResidue(c)
		return listErr == nil && len(names) == 0
	})

	// The pool must still serve work afterwards.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	out := filepath.Join(t.TempDir(), "after-timeout.pdf")

	res2, err := c.Convert(ctx, Request{
		Source: "testdata/sample.docx", Destination: out, Format: "pdf",
		AutoDetectFilter: true, ReadOnly: true,
	})
	if err != nil || res2.Err != nil {
		t.Fatalf("convert after timeout: %v / %v", err, res2.Err)
	}

	t.Log("STABILITY timeout residue clean, worker still usable")
}

// TestStabilityConcurrentMultiWorker runs 100 tasks against two endpoints
// (A2: one worker per endpoint). Skipped unless LO_TEST_ENDPOINTS lists the
// comma-separated endpoints of scratch runtimes.
func TestStabilityConcurrentMultiWorker(t *testing.T) {
	raw := os.Getenv("LO_TEST_ENDPOINTS")
	if raw == "" {
		t.Skip("LO_TEST_ENDPOINTS not set; multi-worker concurrency needs two scratch runtimes")
	}

	endpoints := strings.Split(raw, ",")
	if len(endpoints) < 2 {
		t.Fatalf("LO_TEST_ENDPOINTS=%q lists %d endpoints, want >= 2", raw, len(endpoints))
	}

	opts := make([]Option, 0, len(endpoints)+1)
	opts = append(opts, WithLogger(testLogger()))

	for _, ep := range endpoints {
		opts = append(opts, WithEndpoint(strings.TrimSpace(ep)))
	}

	c, err := New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	const total = 100

	requests := make([]Request, total)

	outDir := t.TempDir()

	for i := range requests {
		requests[i] = Request{
			Source:           "testdata/sample.docx",
			Destination:      filepath.Join(outDir, fmt.Sprintf("mw-%03d.pdf", i)),
			Format:           "pdf",
			AutoDetectFilter: true,
			ReadOnly:         true,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("batch: %v", err)
	}

	for i, res := range results {
		if res.Err != nil {
			t.Fatalf("task %d failed: %v", i, res.Err)
		}
	}

	m := c.Metrics()

	if m.TasksSucceeded != total {
		t.Fatalf("metrics succeeded=%d, want %d", m.TasksSucceeded, total)
	}

	if m.TempFilesLive != 0 {
		t.Fatalf("live staging files = %d, want 0", m.TempFilesLive)
	}

	t.Logf("STABILITY multi-worker %d tasks over %d endpoints ok", total, len(endpoints))
}

// TestStabilityOversizedInput covers FR-17's "oversized file" case: both the
// path-mode MaxInputSize cap (rejected in validate, before any URP call) and
// the stream-mode MaxTempFileSize cap (rejected during staging).
func TestStabilityOversizedInput(t *testing.T) {
	c := newConverterForTest(t, WithLimits(1024, 0))

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		Source:           "testdata/sample.docx",
		Destination:      filepath.Join(t.TempDir(), "oversize.pdf"),
		Format:           "pdf",
		AutoDetectFilter: true,
	})
	if err == nil || !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("path oversize = %v / %v, want ErrInvalidRequest", err, res.Err)
	}

	c2 := newConverterForTest(t, WithMaxTempFileSize(1024))

	var sink bytes.Buffer

	res2, err2 := c2.Convert(ctx, Request{
		SourceReader:      bytes.NewReader(bytes.Repeat([]byte{'x'}, 2048)),
		DestinationWriter: &sink,
		Format:            "pdf",
		AutoDetectFilter:  true,
	})
	if err2 == nil || !errors.Is(err2, ErrIO) {
		t.Fatalf("stream oversize = %v / %v, want ErrIO", err2, res2.Err)
	}

	residue, listErr := tempResidue(c2)
	if listErr != nil {
		t.Fatalf("read staging dir: %v", listErr)
	}

	if len(residue) != 0 {
		t.Fatalf("staging residue after oversize rejections: %v", residue)
	}

	res3, err3 := c2.Convert(ctx, Request{
		Source:           "testdata/sample.docx",
		Destination:      filepath.Join(t.TempDir(), "after-oversize.pdf"),
		Format:           "pdf",
		AutoDetectFilter: true,
	})
	if err3 != nil || res3.Err != nil {
		t.Fatalf("convert after oversize rejection: %v / %v", err3, res3.Err)
	}

	t.Log("STABILITY oversized inputs rejected before URP, no residue, worker reusable")
}

// endlessReader produces bytes until the task hits its staging quota and
// blocks in the cancelable backpressure wait.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// stabilityN is the conversion count for the 1000-cycle gate
// (LO_TEST_STABILITY_N, default 1000).
func stabilityN(t *testing.T) int {
	t.Helper()

	raw := os.Getenv("LO_TEST_STABILITY_N")
	if raw == "" {
		return 1000
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		t.Fatalf("LO_TEST_STABILITY_N=%q is not a positive integer", raw)
	}
	return n
}

// tempResidue lists surviving files in the converter's private staging
// directory; an empty listing is the no-residue condition of AC-020.
func tempResidue(c *Converter) ([]string, error) {
	entries, err := os.ReadDir(c.temp.dir)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// memSample is one point of the stability memory curve.
type memSample struct {
	at        int
	heapAlloc uint64
	numGC     uint32
}

// sampleMemory reads MemStats for the curve (A17: measured, not assumed).
func sampleMemory(at int) memSample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return memSample{at: at, heapAlloc: ms.HeapAlloc, numGC: ms.NumGC}
}

// logMemoryCurve prints the sampled curve and reports the trend.
func logMemoryCurve(t *testing.T, samples []memSample) {
	t.Helper()

	for _, s := range samples {
		t.Logf("STABILITY mem at=%d heap=%dKB gc=%d", s.at, s.heapAlloc/1024, s.numGC)
	}

	if len(samples) < 3 {
		return
	}

	// Compare the mean of the first third against the last third: the
	// verdict goes into the stability record; a monotonic rise would mean
	// a leak (documented per A17 after this measurement).
	third := len(samples) / 3

	var head, tail uint64

	for _, s := range samples[:third] {
		head += s.heapAlloc
	}

	for _, s := range samples[len(samples)-third:] {
		tail += s.heapAlloc
	}

	head /= uint64(third)
	tail /= uint64(third)
	t.Logf("STABILITY mem headAvg=%dKB tailAvg=%dKB delta=%dKB", head/1024, tail/1024, int64(tail)/1024-int64(head)/1024)
}
