// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// AC-030 resource-bound benchmark. TestBenchChannels compares three caller
// data shapes (disk source, in-memory bytes, chunked stream) plus a quota
// pressure case, collecting peak heap, live staging files/bytes, spill count,
// buffered/staged bytes, backpressure wait and per-task duration. The printed
// BENCH lines are copied verbatim into docs/reports/m4-bench-report.md.
// LO side always reads file:// URLs (D3); this benchmark measures the SDK's
// staging behavior, not LibreOffice-internal memory.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

// benchRow is one row of the AC-030 comparison table.
type benchRow struct {
	name         string
	tasks        int
	peakHeapKB   uint64
	peakFiles    int64
	spills       uint64
	stagedKB     uint64
	bufferedKB   uint64
	backpressure time.Duration
	liveFiles    int64
	liveBytes    int64
	elapsed      time.Duration
}

// TestBenchChannels runs the three data-shape paths and the quota-pressure
// case against a real runtime and prints the comparison table.
func TestBenchChannels(t *testing.T) {
	n := benchN(t)

	data, err := os.ReadFile("testdata/sample.docx")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}

	c := newConverterForTest(t,
		WithStreamBufferSize(1024),
		WithSpillThreshold(1024), // sample.docx is 5KB: every staged input is an L3 spill
		WithMaxTempFileSize(1<<20),
		// Both converters in this test stay alive; a long health-check
		// interval keeps their component probes from seeing each other's
		// in-flight documents.
		WithHealthCheck(30*time.Second, 2*time.Second, 3),
	)

	outDir := t.TempDir()

	// D: quota pressure forces staging tasks into the cancelable backpressure
	// wait, so backpressure duration is measured rather than assumed zero.
	pressure := benchQuotaPressure(t, n)

	rows := []benchRow{
		benchChannel(t, c, "A_disk_source", "disk", n, channelDir(t, outDir, "A_disk_source"), data),
		benchChannel(t, c, "B_full_memory", "memory", n, channelDir(t, outDir, "B_full_memory"), data),
		benchChannel(t, c, "C_stream_pipe", "stream", n, channelDir(t, outDir, "C_stream_pipe"), data),
		pressure,
	}

	for _, r := range rows {
		t.Logf("BENCH name=%s tasks=%d peakHeap=%dKB peakFiles=%d spills=%d staged=%dKB buffered=%dKB backpressure=%s liveFiles=%d liveBytes=%d elapsed=%s perTask=%s",
			r.name, r.tasks, r.peakHeapKB, r.peakFiles, r.spills, r.stagedKB, r.bufferedKB,
			r.backpressure, r.liveFiles, r.liveBytes, r.elapsed, r.elapsed/time.Duration(r.tasks))
	}

	t.Log("BENCH conclusion: staged paths keep an observable upper bound on live temp files and bytes; see docs/reports/m4-bench-report.md")
}

// channelDir creates a per-channel output directory. The three data-shape
// channels must not share destination names: an existing destination is
// refused unless Overwrite is set (refuseExistingDest), so a shared directory
// would fail the second channel on its first task.
func channelDir(t *testing.T, outDir, name string) string {
	t.Helper()

	dir := filepath.Join(outDir, name)

	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create channel dir %q: %v", dir, err)
	}

	return dir
}

// benchChannel runs n conversions of one input shape ("disk", "memory" or
// "stream") and returns the row.
func benchChannel(t *testing.T, c *Converter, name, mode string, n int, outDir string, data []byte) benchRow {
	t.Helper()

	before := c.Metrics()
	sampler := startPeakSampler(c)
	start := time.Now()

	for i := range n {
		request := diskRequest(outDir, i)

		switch mode {
		case "disk":
		case "memory":
			request.Source = ""
			request.SourceReader = bytes.NewReader(data)
		case "stream":
			request = streamRequest(t, request, data)
		default:
			t.Fatalf("unknown bench mode %q", mode)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)

		res, convErr := c.Convert(ctx, request)

		cancel()

		if convErr != nil || res.Err != nil {
			t.Fatalf("%s task %d: %v / %v", name, i, convErr, res.Err)
		}
	}

	elapsed := time.Since(start)
	peakHeap, peakFiles := sampler.stopAndRead()
	after := c.Metrics()

	row := benchRow{
		name:         name,
		tasks:        n,
		peakHeapKB:   peakHeap / 1024,
		peakFiles:    peakFiles,
		spills:       after.Spills - before.Spills,
		stagedKB:     (after.StagedBytes - before.StagedBytes) / 1024,
		bufferedKB:   (after.BufferedBytes - before.BufferedBytes) / 1024,
		backpressure: time.Duration(after.BackpressureNs - before.BackpressureNs),
		liveFiles:    after.TempFilesLive,
		liveBytes:    after.TempBytesLive,
		elapsed:      elapsed,
	}

	if row.liveFiles != 0 || row.liveBytes != 0 {
		t.Fatalf("%s left live staging files=%d bytes=%d", name, row.liveFiles, row.liveBytes)
	}
	return row
}

// benchQuotaPressure measures backpressure without a hold-and-wait deadlock:
// a holder occupies most of the staging quota and releases it 20ms later, so
// each stream conversion blocks in reserve() for a bounded, measurable time.
// (A quota smaller than the whole concurrent working set makes two tasks
// stall each other until their ctx deadlines; see docs/compatibility.md.)
func benchQuotaPressure(t *testing.T, n int) benchRow {
	t.Helper()

	c := newConverterForTest(t,
		WithStreamBufferSize(1024),
		WithSpillThreshold(1024),
		WithTempFileQuota(8<<10),
		WithHealthCheck(30*time.Second, 2*time.Second, 3),
	)

	data, err := os.ReadFile("testdata/sample.docx")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}

	before := c.Metrics()
	sampler := startPeakSampler(c)
	start := time.Now()
	outDir := t.TempDir()

	for i := range n {
		holdCtx, holdCancel := context.WithTimeout(context.Background(), 5*time.Second)

		if holdErr := c.temp.reserve(holdCtx, 6<<10); holdErr != nil {
			holdCancel()
			t.Fatalf("hold quota: %v", holdErr)
		}

		holdCancel()

		released := make(chan struct{})

		go func() {
			// time.Sleep is intentional: this benchmark exercises the real
			// backpressure path with a live conversion pipeline, not a fake
			// clock. testing/synctest cannot be used outside a synctest bubble.
			time.Sleep(20 * time.Millisecond)
			c.temp.release(6 << 10)
			close(released)
		}()

		request := streamRequest(t, diskRequest(outDir, i), data)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)

		res, convErr := c.Convert(ctx, request)

		cancel()
		<-released

		if convErr != nil || res.Err != nil {
			t.Fatalf("pressure task %d: %v / %v", i, convErr, res.Err)
		}
	}

	elapsed := time.Since(start)
	peakHeap, peakFiles := sampler.stopAndRead()
	after := c.Metrics()

	return benchRow{
		name:         "D_quota_pressure",
		tasks:        n,
		peakHeapKB:   peakHeap / 1024,
		peakFiles:    peakFiles,
		spills:       after.Spills - before.Spills,
		stagedKB:     (after.StagedBytes - before.StagedBytes) / 1024,
		bufferedKB:   (after.BufferedBytes - before.BufferedBytes) / 1024,
		backpressure: time.Duration(after.BackpressureNs - before.BackpressureNs),
		liveFiles:    after.TempFilesLive,
		liveBytes:    after.TempBytesLive,
		elapsed:      elapsed,
	}
}

// benchN reads LO_TEST_BENCH_N (default 50).
func benchN(t *testing.T) int {
	t.Helper()

	raw := os.Getenv("LO_TEST_BENCH_N")
	if raw == "" {
		return 50
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		t.Fatalf("LO_TEST_BENCH_N=%q is not a positive integer", raw)
	}
	return n
}

// diskRequest builds a path-to-path request for the benchmark.
func diskRequest(outDir string, i int) Request {
	return Request{
		Source:           "testdata/sample.docx",
		Destination:      filepath.Join(outDir, fmt.Sprintf("bench-%04d.pdf", i)),
		Format:           "pdf",
		AutoDetectFilter: true,
		ReadOnly:         true,
	}
}

// streamRequest replaces the input with a chunked io.Pipe stream.
func streamRequest(t *testing.T, base Request, data []byte) Request {
	t.Helper()

	pr, pw := io.Pipe()
	base.Source = ""
	base.SourceReader = pr

	go func() {
		for off := 0; off < len(data); off += 512 {
			end := min(off+512, len(data))

			if _, writeErr := pw.Write(data[off:end]); writeErr != nil {
				_ = pw.CloseWithError(writeErr)
				return
			}
		}

		_ = pw.Close()
	}()
	return base
}

// peakSampler continuously samples heap allocation and live staging files.
type peakSampler struct {
	c         *Converter
	stop      chan struct{}
	done      chan struct{}
	mu        sync.Mutex
	peakHeap  uint64
	peakFiles int64
}

func startPeakSampler(c *Converter) *peakSampler {
	p := &peakSampler{c: c, stop: make(chan struct{}), done: make(chan struct{})}

	go func() {
		defer close(p.done)

		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)

				live := c.Metrics().TempFilesLive

				p.mu.Lock()
				if ms.HeapAlloc > p.peakHeap {
					p.peakHeap = ms.HeapAlloc
				}

				if live > p.peakFiles {
					p.peakFiles = live
				}

				p.mu.Unlock()
			}
		}
	}()
	return p
}

func (p *peakSampler) stopAndRead() (uint64, int64) {
	close(p.stop)
	<-p.done

	p.mu.Lock()

	defer p.mu.Unlock()

	return p.peakHeap, p.peakFiles
}
