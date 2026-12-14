// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"io"
	"strings"
	"testing"
)

type shortMetricWriter struct{}

func (shortMetricWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestPrometheusMetrics(t *testing.T) {
	client := newFakeEngineConverter(t)

	var metrics strings.Builder
	if err := client.WritePrometheus(&metrics); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"# TYPE loconvert_tasks_started_total counter\n",
		"loconvert_tasks_started_total 0\n",
		"loconvert_task_retries_total 0\n",
		"# TYPE loconvert_temp_bytes gauge\n",
	} {
		if !strings.Contains(metrics.String(), want) {
			t.Errorf("missing metric line %q", want)
		}
	}

	if strings.Contains(metrics.String(), "127.0.0.1") {
		t.Fatal("metrics exposed a worker endpoint")
	}

	if err := client.WritePrometheus(shortMetricWriter{}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("partial metrics write = %v, want ErrShortWrite", err)
	}

	reader, writer := io.Pipe()
	_ = reader.Close()

	if err := client.WritePrometheus(writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write failure = %v, want ErrClosedPipe", err)
	}
}
