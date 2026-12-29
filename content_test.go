// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

func TestPreviewValidationAndRequestIsolation(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	_, err := c.Preview(context.Background(), nil)
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrInvalidConfig || e.Op != "preview" {
		t.Fatalf("Preview(nil) = %v, want INVALID_CONFIG with op preview", err)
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

	// Preview forces OutputFormat="pdf", so a non-.pdf destination extension
	// fails format/extension consistency before touching LibreOffice.
	nonPDF := &Request{InputPath: req.InputPath, OutputPath: filepath.Join(t.TempDir(), "preview.jpg")}
	if _, err := c.Preview(context.Background(), nonPDF); !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("Preview with .jpg OutputPath err = %v, want INVALID_CONFIG", err)
	}
}

func TestPreviewClosed(t *testing.T) {
	closed := &Converter{}
	closed.closed.Store(true)

	for name, req := range map[string]*Request{
		"nil request":     nil,
		"non-nil request": {InputPath: filepath.Join("testdata", "sample.docx")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := closed.Preview(context.Background(), req)
			if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrClosed || e.Op != "preview" {
				t.Fatalf("Preview on closed converter = %v, want SDK_CLOSED with op preview", err)
			}
		})
	}
}

func TestExtractTextValidationAndClosed(t *testing.T) {
	closed := &Converter{}
	closed.closed.Store(true)

	for name, req := range map[string]*Request{
		"nil request":     nil,
		"non-nil request": {InputPath: filepath.Join("testdata", "sample.docx")},
	} {
		t.Run("closed/"+name, func(t *testing.T) {
			_, err := closed.ExtractText(context.Background(), req)
			if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrClosed || e.Op != "extract" {
				t.Fatalf("ExtractText on closed converter = %v, want SDK_CLOSED with op extract", err)
			}
		})
	}

	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	_, err := c.ExtractText(context.Background(), nil)
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrInvalidConfig || e.Op != "extract" {
		t.Fatalf("ExtractText(nil) = %v, want INVALID_CONFIG with op extract", err)
	}

	if _, err := c.ExtractText(context.Background(), &Request{}); !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("ExtractText(empty) = %v, want INVALID_CONFIG", err)
	}

	if _, err := c.ExtractText(context.Background(), &Request{InputPath: filepath.Join("testdata", "sample.docx")}); err == nil {
		t.Fatal("ExtractText with a non-UNO session succeeded")
	}
}

func TestIntegrationTextContent(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")
	}

	cfg := Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: endpoint, Metadata: RuntimeMetadata{BuildID: "tested-build", Platform: "tested-platform"}}},
		Transport: transport.NewTCP(),
	}}

	client, err := NewWithContext(t.Context(), WithConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	info, err := client.Runtime(t.Context())
	if err != nil || info.BuildID != "tested-build" || info.Platform != "tested-platform" {
		t.Fatalf("runtime metadata: %+v, %v", info, err)
	}

	for _, ext := range []string{"docx", "xlsx", "pptx"} {
		t.Run(ext, func(t *testing.T) {
			req := &Request{InputPath: filepath.Join("testdata", "sample."+ext)}

			sections, extractErr := client.ExtractText(t.Context(), req)
			if extractErr != nil || len(sections) == 0 || strings.TrimSpace(sections[0].Text) == "" {
				t.Fatalf("text extraction result: %+v, %v", sections, extractErr)
			}

			req.OutputPath = filepath.Join(t.TempDir(), "preview.pdf")

			res, previewErr := client.Preview(t.Context(), req)
			if previewErr != nil || !res.OutputValidated {
				t.Fatalf("preview result: %+v, %v", res, previewErr)
			}
		})
	}
}

func TestIntegrationPreviewOnePage(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")
	}

	client, err := NewWithContext(t.Context(), WithConfig(Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: endpoint}}, Transport: transport.NewTCP(),
	}}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	page := regexp.MustCompile(`/Type\s*/Page\b`)

	for file, property := range map[string]string{
		"preview.fods": "SinglePageSheets",
		"sample.pptx":  "ExportNotesPages",
	} {
		t.Run(file, func(t *testing.T) {
			var pdf bytes.Buffer

			opts := map[string]any{property: true, "PageRange": "1"}

			req := &Request{
				InputPath: filepath.Join("testdata", file), DestinationWriter: &pdf, OutputFormat: "pdf", FilterData: opts,
			}
			if _, err := client.Convert(t.Context(), req); err != nil {
				t.Fatal(err)
			}

			if pages := len(page.FindAll(pdf.Bytes(), -1)); pages != 2 {
				t.Fatalf("ordinary PDF export has %d pages, want 2", pages)
			}

			pdf.Reset()

			if _, err := client.Preview(t.Context(), req); err != nil {
				t.Fatal(err)
			}

			if pages := len(page.FindAll(pdf.Bytes(), -1)); pages != 1 {
				t.Fatalf("preview PDF has %d pages, want 1", pages)
			}

			if opts[property] != true {
				t.Fatalf("preview mutated %s in the original request", property)
			}
		})
	}
}
