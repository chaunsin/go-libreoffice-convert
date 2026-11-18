// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

func TestConvertBatchClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	if _, err := c.ConvertBatch(context.Background(), nil); !isCode(err, ErrClosed) {
		t.Fatalf("ConvertBatch after Close = %v, want SDK_CLOSED", err)
	}
}

func TestConvertStreamClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	out := c.ConvertStream(context.Background(), make(chan *Request))

	res, ok := <-out
	if !ok {
		t.Fatal("ConvertStream after Close yielded no result, want one SDK_CLOSED result")
	}

	if !isCode(res.Err, ErrClosed) {
		t.Fatalf("ConvertStream after Close Err = %v, want SDK_CLOSED", res.Err)
	}

	if res.Status != TaskFailed {
		t.Fatalf("ConvertStream after Close Status = %s, want failed", res.Status)
	}

	if _, ok := <-out; ok {
		t.Fatal("ConvertStream after Close yielded a second result, want a closed channel")
	}
}

func TestConvertIterClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	count := 0
	for _, err := range c.ConvertIter(context.Background(), func(yield func(*Request) bool) {}) {
		count++

		if !isCode(err, ErrClosed) {
			t.Errorf("ConvertIter after Close yielded %v, want SDK_CLOSED", err)
		}
	}

	if count != 1 {
		t.Fatalf("ConvertIter after Close yielded %d results, want 1", count)
	}
}

// TestConvertBatchInvalidItems exercises the per-item error path without
// LibreOffice: every request fails root validation, so the batch short-circuits
// before touching the engine and each Result carries INVALID_CONFIG in order.
func TestConvertBatchInvalidItems(t *testing.T) {
	c := &Converter{}

	results, err := c.ConvertBatch(context.Background(), []*Request{
		{InputPath: "", OutputPath: "x.pdf", OutputFormat: "pdf"},
		nil,
	})
	if err != nil {
		t.Fatalf("ConvertBatch aggregate err = %v, want nil", err)
	}

	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}

	for i, res := range results {
		if !isCode(res.Err, ErrInvalidConfig) {
			t.Errorf("result %d Err = %v, want INVALID_CONFIG", i, res.Err)
		}

		if res.Status != TaskFailed {
			t.Errorf("result %d Status = %s, want failed (never dispatched)", i, res.Status)
		}
	}
}

func TestPDFExportOptionsFilterData(t *testing.T) {
	if m := (PDFExportOptions{}).FilterData(); len(m) != 0 {
		t.Fatalf("zero PDFExportOptions = %v, want empty", m)
	}

	m := PDFExportOptions{
		PageRange:       Ptr("1-3"),
		Quality:         Ptr(int32(90)),
		ExportBookmarks: Ptr(true),
	}.FilterData()

	if m["PageRange"] != "1-3" || m["Quality"] != int32(90) || m["ExportBookmarks"] != true {
		t.Fatalf("FilterData = %v", m)
	}

	if len(m) != 3 {
		t.Fatalf("FilterData has %d keys, want 3", len(m))
	}
}

func TestToConverterRequestCarriesOptions(t *testing.T) {
	req := &Request{
		InputPath: "in.docx", OutputPath: "out.pdf", OutputFormat: "pdf",
		FilterData:  map[string]any{"PageRange": "1"},
		LoadOptions: map[string]any{"Zoom": int16(100)},
		Options:     map[string]any{"password": "secret"},
	}

	creq, err := toConverterRequest(req)
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Password != "secret" || creq.FilterData["PageRange"] != "1" || creq.LoadOptions["Zoom"] != int16(100) {
		t.Fatalf("mapped request = %+v", creq)
	}
}

func TestMapResultClassifiesErr(t *testing.T) {
	c := &Converter{}

	res := c.mapResult(nil, engine.Result{
		Source: "in",
		Err:    &engine.Error{Op: "convert", Code: engine.CodeClosed, Err: engine.ErrClosed},
	})
	if res.InputPath != "in" || !isCode(res.Err, ErrClosed) {
		t.Fatalf("mapResult = %+v", res)
	}

	if res.Status != TaskUnknown {
		t.Fatalf("mapResult Status = %s, want unknown (unclassified engine status)", res.Status)
	}
}

// TestMapResultProjection checks the full engine→public Result projection,
// including the A10 OutputValidated degradation flag and the FR-06 stage
// durations.
func TestMapResultProjection(t *testing.T) {
	c := &Converter{version: VersionInfo{Major: 26, Minor: 2, Patch: 1}}

	res := c.mapResult(&Request{InputFormat: "docx"}, engine.Result{
		Source:          "in.docx",
		Destination:     "out.pdf",
		Format:          "pdf",
		FilterName:      "writer_pdf_Export",
		Status:          engine.StatusSucceeded,
		Size:            42,
		Duration:        3 * time.Second,
		LoadDuration:    time.Second,
		ExportDuration:  2 * time.Second,
		OutputValidated: true,
		Worker:          "127.0.0.1:2002",
	})

	if res.FilterName != "writer_pdf_Export" || !res.OutputValidated {
		t.Fatalf("filter/validated = %q/%t", res.FilterName, res.OutputValidated)
	}

	if res.LoadDuration != time.Second || res.ExportDuration != 2*time.Second || res.Duration != 3*time.Second {
		t.Fatalf("durations = %s/%s/%s", res.LoadDuration, res.ExportDuration, res.Duration)
	}

	if res.InputFormat != "docx" || res.WorkerID != "127.0.0.1:2002" || res.LibreOfficeVersion.Major != 26 {
		t.Fatalf("projection = %+v", res)
	}

	if res.Status != TaskSucceeded {
		t.Fatalf("Status = %s, want succeeded (projected from engine status)", res.Status)
	}
}
