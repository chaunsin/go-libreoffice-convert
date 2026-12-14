// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkConcurrentReaderConversions measures pairs of Reader-to-PDF tasks
// with the SDK defaults for staging. Set LO_TEST_SOFFICE to a local binary.
func BenchmarkConcurrentReaderConversions(b *testing.B) {
	exe := os.Getenv("LO_TEST_SOFFICE")
	if exe == "" {
		b.Skip("set LO_TEST_SOFFICE for the two-worker benchmark")
	}

	doc, err := os.ReadFile(filepath.Join("testdata", "sample.docx"))
	if err != nil {
		b.Fatal(err)
	}

	client, err := NewWithContext(b.Context(), WithConfig(Config{
		Standalone: StandaloneConfig{Executable: exe, WorkerCount: 2, RuntimeDir: b.TempDir()},
	}))
	if err != nil {
		b.Fatal(err)
	}

	b.Cleanup(func() {
		if closeErr := client.Close(); closeErr != nil {
			b.Error(closeErr)
		}
	})

	run := func() error {
		_, convertErr := client.Convert(b.Context(), &Request{SourceReader: bytes.NewReader(doc), DestinationWriter: io.Discard, OutputFormat: "pdf"})
		return convertErr
	}
	// Warm both sessions and the PDF filters outside the timed loop.
	for range 2 {
		if warmErr := run(); warmErr != nil {
			b.Fatal(warmErr)
		}
	}

	before := client.Metrics()
	done := make(chan error, 2)

	b.ReportAllocs()

	for b.Loop() {
		for range 2 {
			go func() { done <- run() }()
		}

		if convertErr := errors.Join(<-done, <-done); convertErr != nil {
			b.Fatal(convertErr)
		}
	}

	after := client.Metrics()
	if after.TempBytesLive != 0 || after.TempFilesLive != 0 || after.TasksSucceeded-before.TasksSucceeded != uint64(b.N)*2 {
		b.Fatalf("unexpected task or staging counters: %+v", after)
	}

	b.ReportMetric(float64(after.BackpressureNs-before.BackpressureNs)/float64(time.Millisecond)/float64(b.N), "ms-wait/pair")
}
