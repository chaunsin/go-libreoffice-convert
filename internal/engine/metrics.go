// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import "sync/atomic"

// Metrics is a cumulative counter snapshot for benchmarking and resource
// monitoring (AC-030). Counters are monotonic from Converter start; the
// TempFilesLive/TempBytesLive pair reports the current staging state.
// Reading Metrics does not take a consistent snapshot across fields: each
// field is an independent atomic read.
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

	// TempFilesLive is the number of staging files currently registered.
	TempFilesLive int64
	// TempBytesLive is the byte count currently held under the staging quota.
	TempBytesLive int64
}

// metricsCounters holds the atomic counters embedded in the Converter.
type metricsCounters struct {
	started     atomic.Uint64
	succeeded   atomic.Uint64
	failed      atomic.Uint64
	unknown     atomic.Uint64
	loadsFailed atomic.Uint64

	stagedBytes   atomic.Uint64
	bufferedBytes atomic.Uint64
	spills        atomic.Uint64
}

// taskStart records a task entering the pipeline.
func (m *metricsCounters) taskStart() { m.started.Add(1) }

// taskDone records the outcome of one task. Unknown results increment both
// failed and unknown: TasksFailed keeps counting every failure, with
// TasksUnknown as its uncertain subset.
func (m *metricsCounters) taskDone(res Result) {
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
		LoadsFailed:    m.loadsFailed.Load(),

		StagedBytes:    m.stagedBytes.Load(),
		BufferedBytes:  m.bufferedBytes.Load(),
		Spills:         m.spills.Load(),
		BackpressureNs: uint64(t.waitTotal()),

		TempFilesLive: t.liveFiles(),
		TempBytesLive: t.liveBytes(),
	}
}

// Metrics returns the cumulative counter snapshot (AC-030).
func (c *Converter) Metrics() Metrics {
	return c.m.snapshot(c.temp)
}
