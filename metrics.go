// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// Metrics is the cumulative counter snapshot (AC-030): task counts, staging
// accounting and live temp-file state. Pure values, no UNO types.
type Metrics = engine.Metrics

// WorkerMetric is the per-worker snapshot in Metrics.Workers.
type WorkerMetric = engine.WorkerMetric

// Metrics returns the cumulative counter snapshot (AC-030). It remains
// readable after Close so callers can report final resource usage.
func (c *Converter) Metrics() Metrics {
	if c == nil || c.engine == nil {
		return Metrics{}
	}
	return c.engine.Metrics()
}

// WritePrometheus writes one metrics snapshot in Prometheus text format. It
// exposes aggregate counters and gauges without endpoint or document labels.
func (c *Converter) WritePrometheus(w io.Writer) error {
	m := c.Metrics()

	type sample struct {
		name  string
		value any
	}

	counters := []sample{
		{"tasks_started_total", m.TasksStarted},
		{"tasks_succeeded_total", m.TasksSucceeded},
		{"tasks_failed_total", m.TasksFailed},
		{"tasks_unknown_total", m.TasksUnknown},
		{"task_retries_total", m.TaskRetries},
		{"tasks_retried_total", m.TasksRetried},
		{"loads_failed_total", m.LoadsFailed},
		{"staged_bytes_total", m.StagedBytes},
		{"buffered_bytes_total", m.BufferedBytes},
		{"spills_total", m.Spills},
		{"backpressure_seconds_total", float64(m.BackpressureNs) / float64(time.Second)},
		{"io_leaks_total", m.IOLeaks},
		{"worker_reconnects_total", m.Reconnects},
		{"exports_total", m.ExportCount},
		{"export_seconds_total", float64(m.ExportTotalNs) / float64(time.Second)},
	}
	gauges := []sample{
		{"temp_files", m.TempFilesLive},
		{"temp_bytes", m.TempBytesLive},
		{"queue_depth", m.QueueDepth},
		{"active_tasks", m.ActiveTasks},
		{"workers_idle", m.WorkersIdle},
		{"workers_busy", m.WorkersBusy},
		{"workers_unhealthy", m.WorkersUnhealthy},
		{"workers_reconnecting", m.WorkersReconnecting},
		{"workers_removed", m.WorkersRemoved},
		{"export_max_seconds", float64(m.ExportMaxNs) / float64(time.Second)},
	}

	var output strings.Builder
	for _, s := range counters {
		fmt.Fprintf(&output, "# TYPE loconvert_%s counter\nloconvert_%s %v\n", s.name, s.name, s.value)
	}

	for _, s := range gauges {
		fmt.Fprintf(&output, "# TYPE loconvert_%s gauge\nloconvert_%s %v\n", s.name, s.name, s.value)
	}

	n, err := io.WriteString(w, output.String())
	if err == nil && n != output.Len() {
		return io.ErrShortWrite
	}
	return err
}
