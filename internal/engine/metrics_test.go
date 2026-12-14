// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMetricsStagedClassification(t *testing.T) {
	m := metricsCounters{}

	m.staged(100, 1<<20)
	m.staged(2<<20, 1<<20)
	m.staged(1<<20, 1<<20)

	snap := m.snapshot(newTempSpace(t.TempDir(), 1<<20))

	if snap.Spills != 2 || snap.BufferedBytes != 100 || snap.StagedBytes != 100+2<<20+1<<20 {
		t.Fatalf("staged classification: spills=%d buffered=%d staged=%d", snap.Spills, snap.BufferedBytes, snap.StagedBytes)
	}
}

func TestMetricsTaskOutcome(t *testing.T) {
	m := metricsCounters{}

	m.taskStart()
	m.taskDone(&Result{})
	m.taskStart()
	m.taskDone(&Result{Err: ErrIO})

	snap := m.snapshot(newTempSpace(t.TempDir(), 1<<20))

	if snap.TasksStarted != 2 || snap.TasksSucceeded != 1 || snap.TasksFailed != 1 {
		t.Fatalf("task outcome counters: %+v", snap)
	}

	m.loadFailed()

	if snap := m.snapshot(newTempSpace(t.TempDir(), 1<<20)); snap.LoadsFailed != 1 {
		t.Fatalf("LoadsFailed = %d", snap.LoadsFailed)
	}
}

func TestMetricsTasksUnknownSubsetOfFailed(t *testing.T) {
	m := metricsCounters{}

	m.taskDone(&Result{})
	m.taskDone(&Result{Err: ErrIO, Status: StatusFailed})
	m.taskDone(&Result{Err: ErrTimeout, Status: StatusUnknown})
	m.taskDone(&Result{Err: ErrConnection, Status: StatusUnknown})

	snap := m.snapshot(newTempSpace(t.TempDir(), 1<<20))

	if snap.TasksSucceeded != 1 || snap.TasksFailed != 3 || snap.TasksUnknown != 2 {
		t.Fatalf("unknown subset counters: %+v", snap)
	}

	if snap.TasksUnknown > snap.TasksFailed {
		t.Fatalf("TasksUnknown (%d) must stay a subset of TasksFailed (%d)", snap.TasksUnknown, snap.TasksFailed)
	}
}

func TestMetricsTempSpaceLive(t *testing.T) {
	ts := newTempSpace(t.TempDir(), 1000)

	ctx := context.Background()

	if err := ts.reserve(ctx, 400); err != nil {
		t.Fatalf("reserve: %v", err)
	}

	ts.register()
	ts.register()

	if live := ts.liveFiles(); live != 2 {
		t.Fatalf("liveFiles = %d, want 2", live)
	}

	if live := ts.liveBytes(); live != 400 {
		t.Fatalf("liveBytes = %d, want 400", live)
	}

	ts.release(400)
	ts.deregister()

	if live := ts.liveBytes(); live != 0 {
		t.Fatalf("liveBytes after release = %d", live)
	}

	if live := ts.liveFiles(); live != 1 {
		t.Fatalf("liveFiles after deregister = %d", live)
	}
}

func TestMetricsBackpressureWaitAccumulates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ts := newTempSpace(t.TempDir(), 100)

		if err := ts.reserve(context.Background(), 100); err != nil {
			t.Fatalf("reserve: %v", err)
		}

		done := make(chan struct{})

		go func() {
			defer close(done)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			if err := ts.reserve(ctx, 50); err != nil {
				t.Errorf("blocked reserve: %v", err)
			}
		}()

		synctest.Wait()                   // the blocked reserve is now waiting on the quota
		time.Sleep(50 * time.Millisecond) // advance the fake clock while it waits
		ts.release(100)
		<-done

		if wait := ts.waitTotal(); wait < 40*time.Millisecond.Nanoseconds() {
			t.Fatalf("waitTotal = %d, want >= 40ms", wait)
		}
	})
}

func TestMetricsQuotaExceededFailsFast(t *testing.T) {
	ts := newTempSpace(t.TempDir(), 100)

	err := ts.reserve(context.Background(), 101)

	if err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("reserve over quota = %v", err)
	}
}

func TestConverterMetricsSnapshot(t *testing.T) {
	c := &Converter{temp: newTempSpace(t.TempDir(), 1<<20)}

	c.m.taskStart()
	c.m.taskDone(&Result{})
	c.m.staged(64, 32)

	snap := c.Metrics()

	if snap.TasksStarted != 1 || snap.TasksSucceeded != 1 || snap.Spills != 1 {
		t.Fatalf("Metrics() = %+v", snap)
	}
}

func TestReportIOLeakCountedInMetrics(t *testing.T) {
	c := &Converter{log: testLogger(), temp: newTempSpace(t.TempDir(), 1<<20)}
	c.reportIOLeak()

	if got := c.Metrics().IOLeaks; got != 1 {
		t.Fatalf("Metrics.IOLeaks = %d, want 1", got)
	}
}

func TestMetricsExportDuration(t *testing.T) {
	m := metricsCounters{}

	m.exported(100 * time.Millisecond)
	m.exported(300 * time.Millisecond)
	m.exported(200 * time.Millisecond)

	snap := m.snapshot(newTempSpace(t.TempDir(), 1<<20))

	if snap.ExportCount != 3 {
		t.Fatalf("ExportCount = %d, want 3", snap.ExportCount)
	}

	if snap.ExportTotalNs != uint64(600*time.Millisecond) {
		t.Fatalf("ExportTotalNs = %d, want %d", snap.ExportTotalNs, uint64(600*time.Millisecond))
	}

	if snap.ExportMaxNs != uint64(300*time.Millisecond) {
		t.Fatalf("ExportMaxNs = %d, want %d", snap.ExportMaxNs, uint64(300*time.Millisecond))
	}
}

func TestConverterMetricsWorkerDimensions(t *testing.T) {
	c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps()})
	c.temp = newTempSpace(t.TempDir(), 1<<20)

	c.queue = make(chan struct{}, 4)
	c.queue <- struct{}{}

	c.m.taskStart()
	c.m.taskStart()

	m := c.Metrics()

	if m.QueueDepth != 1 || m.ActiveTasks != 2 {
		t.Fatalf("admission = (%d, %d), want (1, 2)", m.QueueDepth, m.ActiveTasks)
	}

	c.m.taskDone(&Result{})
	c.m.taskDone(&Result{})

	if got := c.Metrics().ActiveTasks; got != 0 {
		t.Fatalf("ActiveTasks = %d after completion, want 0", got)
	}

	if m.WorkersIdle != 1 {
		t.Fatalf("WorkersIdle = %d, want 1", m.WorkersIdle)
	}

	if len(m.Workers) != 1 {
		t.Fatalf("Workers len = %d, want 1", len(m.Workers))
	}

	w := m.Workers[0]
	if w.Endpoint != "127.0.0.1:2002" || w.State != "idle" || w.ConnectedAt.IsZero() {
		t.Fatalf("worker = %+v, want the scripted idle endpoint", w)
	}
}
