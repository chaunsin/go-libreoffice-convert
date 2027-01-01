// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"sync/atomic"
	"time"
)

// Metrics is a cumulative counter snapshot for benchmarking and resource
// monitoring (AC-030). Counters are monotonic from Converter start; the
// TempFilesLive/TempBytesLive pair reports the current staging state.
// Reading Metrics does not take a consistent snapshot across fields: counters
// use atomic reads, TempFilesLive/TempBytesLive are read under the staging lock,
// pool worker counts are read under the pool lock, and QueueDepth is the current
// channel length.
type Metrics struct {
	// TasksStarted counts every task that entered the run pipeline.
	TasksStarted uint64
	// TasksSucceeded counts tasks that returned a Result with Err == nil.
	TasksSucceeded uint64
	// TasksFailed counts tasks that returned a classified failure. It includes
	// the TasksUnknown subset: an uncertain outcome is still a failure.
	TasksFailed uint64
	// TasksUnknown counts tasks whose result is uncertain (StatusUnknown):
	// the storeToURL dispatch point was reached but the effect cannot be confirmed.
	// Always a subset of TasksFailed.
	TasksUnknown uint64
	// TaskRetries counts additional attempts, and TasksRetried counts tasks
	// with at least one additional attempt.
	TaskRetries  uint64
	TasksRetried uint64
	// LoadsFailed counts failures in the OpLoad stage (AC-020 asks LO-side
	// failures to be classified separately from SDK failures).
	LoadsFailed uint64

	// StagedBytes is the cumulative byte count of byte-stream inputs copied
	// through the staging directory (L1 stream and L2/L3 buffer/spill alike).
	StagedBytes uint64
	// BufferedBytes is the staged portion below SpillThreshold (L2 accounting).
	BufferedBytes uint64
	// Spills counts staged inputs whose total reached SpillThreshold (L3).
	Spills uint64
	// BackpressureNs is the cumulative time tasks spent blocked in the
	// staging quota wait (tempSpace.reserve), including over-quota waits.
	BackpressureNs uint64
	// IOLeaks counts IO callbacks that were still running after their task
	// deadline (runIO). Go cannot cancel an in-flight Read/Write; the count
	// makes such non-cooperative Reader/Writer contract violations observable.
	IOLeaks uint64

	// TempFilesLive is the number of staging files currently registered.
	TempFilesLive int64
	// TempBytesLive is the byte count currently held under the staging quota.
	TempBytesLive int64

	// QueueDepth is the number of single-Convert tasks waiting in the bounded
	// admission queue at snapshot time; batch/stream use executor pools and do
	// not touch that queue. ActiveTasks counts in-flight tasks across every
	// entry point. Both are point-in-time readouts, not cumulative counters.
	QueueDepth  int
	ActiveTasks int

	// The worker dimensions below are point-in-time snapshots from the pool.
	WorkersIdle         int
	WorkersBusy         int
	WorkersUnhealthy    int
	WorkersReconnecting int
	WorkersRemoved      int
	// Reconnects counts successful worker reconnections since start.
	Reconnects uint64
	// Workers carries per-worker detail (endpoint, state, served tasks,
	// connection time). It is nil when no pool is attached (unit tests).
	Workers []WorkerMetric

	// ExportCount counts export stages whose duration was recorded (successful
	// or not). ExportTotalNs and ExportMaxNs summarize that duration, giving a
	// lightweight distribution without a histogram allocation per task.
	ExportCount   uint64
	ExportTotalNs uint64
	ExportMaxNs   uint64
}

// WorkerMetric is the per-worker portion of Metrics. State is the worker's
// String() form, so callers need not import the internal worker package.
type WorkerMetric struct {
	Endpoint    string
	State       string
	Tasks       int64
	ConnectedAt time.Time
}

// Metrics returns the cumulative counter snapshot (AC-030) enriched with
// point-in-time admission, worker and export-duration dimensions. Reading it
// does not take one consistent snapshot across fields: counters are atomic
// reads and the worker slice is copied under the pool lock.
func (c *Converter) Metrics() Metrics {
	m := c.m.snapshot(c.temp)
	m.QueueDepth = len(c.queue)
	m.ActiveTasks = int(c.m.inFlight.Load())

	if c.p == nil {
		return m
	}

	ps := c.p.Stats()
	m.WorkersIdle = ps.Idle
	m.WorkersBusy = ps.Busy
	m.WorkersUnhealthy = ps.Unhealthy
	m.WorkersReconnecting = ps.Reconnecting
	m.WorkersRemoved = ps.Removed
	m.Reconnects = uint64(ps.Reconnects)

	workers := c.p.WorkerStats()

	m.Workers = make([]WorkerMetric, 0, len(workers))
	for _, ws := range workers {
		m.Workers = append(m.Workers, WorkerMetric{
			Endpoint:    ws.Endpoint,
			State:       ws.State.String(),
			Tasks:       ws.Tasks,
			ConnectedAt: ws.ConnectedAt,
		})
	}
	return m
}

// metricsCounters holds the atomic counters embedded in the Converter.
type metricsCounters struct {
	started      atomic.Uint64
	inFlight     atomic.Int64
	succeeded    atomic.Uint64
	failed       atomic.Uint64
	unknown      atomic.Uint64
	loadsFailed  atomic.Uint64
	taskRetries  atomic.Uint64
	tasksRetried atomic.Uint64

	stagedBytes   atomic.Uint64
	bufferedBytes atomic.Uint64
	spills        atomic.Uint64
	ioLeaks       atomic.Uint64

	exportCount   atomic.Uint64
	exportTotalNs atomic.Uint64
	exportMaxNs   atomic.Uint64
}

// taskStart records a task entering the pipeline. Both runTask (single
// Convert) and runAdmitted (batch/stream) call it, so inFlight covers every
// entry point (PH3 fix).
func (m *metricsCounters) taskStart() {
	m.started.Add(1)
	m.inFlight.Add(1)
}

// taskDone records the outcome of one task. Unknown results increment both
// failed and unknown: TasksFailed keeps counting every failure, with
// TasksUnknown as its uncertain subset.
func (m *metricsCounters) taskDone(res *Result) {
	defer m.inFlight.Add(-1)

	if res.Err == nil {
		m.succeeded.Add(1)
		return
	}

	m.failed.Add(1)

	if res.Status == StatusUnknown {
		m.unknown.Add(1)
	}
}

// loadFailed records an OpLoad stage failure.
func (m *metricsCounters) loadFailed() { m.loadsFailed.Add(1) }

// ioLeak records an IO callback that outlived its task deadline.
func (m *metricsCounters) ioLeak() { m.ioLeaks.Add(1) }

// exported records one export-stage duration. Every attempt counts, including
// failures, so a slow or repeatedly canceled export remains visible.
func (m *metricsCounters) exported(d time.Duration) {
	ns := uint64(d)

	m.exportCount.Add(1)
	m.exportTotalNs.Add(ns)

	for {
		cur := m.exportMaxNs.Load()
		if ns <= cur || m.exportMaxNs.CompareAndSwap(cur, ns) {
			return
		}
	}
}

// staged records one completed staging pass and classifies it against the
// spill threshold (spec-002 §7: the L2/L3 distinction changes the accounting,
// not the on-disk outcome).
func (m *metricsCounters) staged(total, threshold int64) {
	m.stagedBytes.Add(uint64(total))

	if total >= threshold {
		m.spills.Add(1)
		return
	}

	m.bufferedBytes.Add(uint64(total))
}

// snapshot reads all counters for Metrics().
func (m *metricsCounters) snapshot(t *tempSpace) Metrics {
	return Metrics{
		TasksStarted:   m.started.Load(),
		TasksSucceeded: m.succeeded.Load(),
		TasksFailed:    m.failed.Load(),
		TasksUnknown:   m.unknown.Load(),
		TaskRetries:    m.taskRetries.Load(),
		TasksRetried:   m.tasksRetried.Load(),
		LoadsFailed:    m.loadsFailed.Load(),

		StagedBytes:    m.stagedBytes.Load(),
		BufferedBytes:  m.bufferedBytes.Load(),
		Spills:         m.spills.Load(),
		BackpressureNs: uint64(t.waitTotal()),
		IOLeaks:        m.ioLeaks.Load(),

		TempFilesLive: t.liveFiles(),
		TempBytesLive: t.liveBytes(),

		ExportCount:   m.exportCount.Load(),
		ExportTotalNs: m.exportTotalNs.Load(),
		ExportMaxNs:   m.exportMaxNs.Load(),
	}
}
