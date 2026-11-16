// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestToConverterRequest(t *testing.T) {
	req := &Request{
		InputPath:    "in.docx",
		OutputPath:   "out.pdf",
		InputFormat:  "docx",
		OutputFormat: "pdf",
		Options: map[string]any{
			"password":  "secret",
			"filter":    "writer_pdf_Export",
			"readOnly":  true,
			"overwrite": true,
			"timeout":   5 * time.Second,
		},
	}

	creq, err := toConverterRequest(req)
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Source != "in.docx" || creq.Destination != "out.pdf" || creq.Format != "pdf" {
		t.Fatalf("paths/format = %+v", creq)
	}

	if creq.Password != "secret" || creq.FilterName != "writer_pdf_Export" {
		t.Fatalf("password/filter = %+v", creq)
	}

	if !creq.ReadOnly || !creq.Overwrite || !creq.AutoDetectFilter {
		t.Fatalf("flags = %+v", creq)
	}

	if creq.Timeout != 5*time.Second {
		t.Fatalf("timeout = %v", creq.Timeout)
	}
}

func TestToConverterRequestFilterOnly(t *testing.T) {
	req := &Request{InputPath: "in", OutputPath: "out", Options: map[string]any{"filter": "writer_pdf_Export"}}
	if _, err := toConverterRequest(req); err != nil {
		t.Fatalf("filter-only request rejected: %v", err)
	}
}

func TestToConverterRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		req  *Request
	}{
		{"nil", nil},
		{"no input", &Request{OutputPath: "out", OutputFormat: "pdf"}},
		{"no output", &Request{InputPath: "in", OutputFormat: "pdf"}},
		{"no format or filter", &Request{InputPath: "in", OutputPath: "out"}},
		{"unknown option", &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", Options: map[string]any{"bogus": 1}}},
		{"wrong type", &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", Options: map[string]any{"password": 42}}},
		{"path and reader", &Request{InputPath: "in", SourceReader: strings.NewReader("x"), OutputPath: "out", OutputFormat: "pdf"}},
		{"path and writer", &Request{InputPath: "in", OutputPath: "out", DestinationWriter: io.Discard, OutputFormat: "pdf"}},
		{"reader without output", &Request{SourceReader: strings.NewReader("x"), OutputFormat: "pdf"}},
		{"writer without input", &Request{DestinationWriter: io.Discard, OutputFormat: "pdf"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := toConverterRequest(tc.req)

			var e *Error
			if !errors.As(err, &e) || e.Code != ErrInvalidConfig {
				t.Fatalf("err = %v, want INVALID_CONFIG", err)
			}
		})
	}
}

// TestToConverterRequestStream checks the FR-20 byte-stream mapping: readers
// and writers pass through untouched and replace the path fields.
func TestToConverterRequestStream(t *testing.T) {
	reader := strings.NewReader("docx bytes")
	writer := &bytes.Buffer{}

	req := &Request{
		SourceReader:      reader,
		DestinationWriter: writer,
		OutputFormat:      "pdf",
		Options:           map[string]any{"readOnly": true},
	}

	creq, err := toConverterRequest(req)
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.SourceReader != reader || creq.DestinationWriter != writer {
		t.Fatalf("stream fields not mapped: %+v", creq)
	}

	if creq.Source != "" || creq.Destination != "" || !creq.AutoDetectFilter || !creq.ReadOnly {
		t.Fatalf("stream request = %+v", creq)
	}
}

// TestToConverterRequestMixed checks one path end plus one stream end.
func TestToConverterRequestMixed(t *testing.T) {
	req := &Request{InputPath: "in.docx", DestinationWriter: io.Discard, OutputFormat: "pdf"}

	creq, err := toConverterRequest(req)
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Source != "in.docx" || creq.DestinationWriter != io.Discard || creq.Destination != "" {
		t.Fatalf("mixed request = %+v", creq)
	}
}
