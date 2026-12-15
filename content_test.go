// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestPreviewValidationAndRequestIsolation(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	if _, err := c.Preview(context.Background(), nil); !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("Preview(nil) = %v, want INVALID_CONFIG", err)
	}

	opts := map[string]any{"Quality": int32(90), "PageRange": "2"}
	req := &Request{
		InputPath:    filepath.Join("testdata", "sample.docx"),
		OutputPath:   filepath.Join(t.TempDir(), "preview.pdf"),
		OutputFormat: "png",
		FilterName:   "writer_png_Export",
		FilterData:   opts,
	}

	if _, err := c.Preview(context.Background(), req); err == nil {
		t.Fatal("Preview with a non-UNO session succeeded")
	}

	if req.OutputFormat != "png" || req.FilterName != "writer_png_Export" {
		t.Fatalf("Preview mutated request format/filter: %+v", req)
	}

	if len(opts) != 2 || opts["Quality"] != int32(90) || opts["PageRange"] != "2" {
		t.Fatalf("Preview mutated FilterData: %v", opts)
	}
}

func TestExtractTextValidationAndClosed(t *testing.T) {
	closed := &Converter{}
	closed.closed.Store(true)

	if _, err := closed.ExtractText(context.Background(), &Request{InputPath: filepath.Join("testdata", "sample.docx")}); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("ExtractText on closed converter = %v, want SDK_CLOSED", err)
	}

	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	if _, err := c.ExtractText(context.Background(), nil); !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("ExtractText(nil) = %v, want INVALID_CONFIG", err)
	}

	if _, err := c.ExtractText(context.Background(), &Request{}); !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("ExtractText(empty) = %v, want INVALID_CONFIG", err)
	}

	if _, err := c.ExtractText(context.Background(), &Request{InputPath: filepath.Join("testdata", "sample.docx")}); err == nil {
		t.Fatal("ExtractText with a non-UNO session succeeded")
	}
}
