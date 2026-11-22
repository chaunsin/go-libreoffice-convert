// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestRunIOReportsLeakedCallback(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	var leaks atomic.Int64

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		_, err := runIO(ctx, func() (int, error) {
			close(started)
			<-release // deliberately ignores ctx: a hung Read/Write stand-in.
			return 1, nil
		}, func() { leaks.Add(1) })
		done <- err
	}()

	<-started
	cancel()

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("runIO error = %v, want context.Canceled", err)
	}

	if got := leaks.Load(); got != 1 {
		t.Fatalf("leak reports = %d, want 1", got)
	}

	close(release)
}

func TestRunIODoesNotReportCompletedCallback(t *testing.T) {
	var leaks atomic.Int64

	got, err := runIO(context.Background(), func() (int, error) { return 42, nil }, func() { leaks.Add(1) })
	if err != nil || got != 42 {
		t.Fatalf("runIO = %d, %v", got, err)
	}

	if got := leaks.Load(); got != 0 {
		t.Fatalf("leak reports = %d, want 0", got)
	}
}

func TestReportIOLeakCountedInMetrics(t *testing.T) {
	c := &Converter{log: testLogger(), temp: newTempSpace(t.TempDir(), 1<<20)}
	c.reportIOLeak()

	if got := c.Metrics().IOLeaks; got != 1 {
		t.Fatalf("Metrics.IOLeaks = %d, want 1", got)
	}
}
