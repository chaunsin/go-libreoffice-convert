// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"testing"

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
	if _, ok := <-out; ok {
		t.Fatal("ConvertStream after Close yielded a result, want a closed channel")
	}
}

func TestConvertIterClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	count := 0
	for _, err := range c.ConvertIter(context.Background(), func(yield func(*Request) bool) {}) {
		count++

		if err != nil {
			t.Errorf("ConvertIter after Close yielded error %v", err)
		}
	}

	if count != 0 {
		t.Fatalf("ConvertIter after Close yielded %d results, want 0", count)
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
}
