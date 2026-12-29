// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// sceneBasic is the smallest complete flow: path in, path out, one Convert.
func sceneBasic(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	dst := filepath.Join(dir, "basic.pdf")

	res, err := c.Convert(ctx, baseRequest(src, dst))
	if err != nil {
		return fmt.Errorf("convert: %w", err)
	}

	printResult("basic", res)

	_, _ = fmt.Fprintf(os.Stdout, "output: %s\n", dst)
	return nil
}

// sceneStreamIO uses byte-stream input/output. LibreOffice still reads a
// file:// URL: the SDK stages SourceReader into its private temp directory.
func sceneStreamIO(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(src) //nolint:gosec // src is the caller-provided example input.
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	var pdf bytes.Buffer

	res, err := c.Convert(ctx, &loconvert.Request{
		SourceReader:      bytes.NewReader(data),
		DestinationWriter: &pdf,
		OutputFormat:      "pdf",
	})
	if err != nil {
		return fmt.Errorf("stream Convert: %w", err)
	}

	if !bytes.HasPrefix(pdf.Bytes(), []byte("%PDF-")) {
		return errors.New("writer did not receive a PDF signature")
	}

	printResult("stream-io", res)

	_, _ = fmt.Fprintf(os.Stdout, "writer received %d bytes (no destination file written)\n", pdf.Len())
	return nil
}

// sceneFilterData exports a PDF with per-filter options (FR-04 personalized
// parameters). FilterData is a name→value map encoded as a
// sequence<PropertyValue>; the Go value type selects the UNO type (string,
// int32=long, bool=boolean here). The root SDK offers loconvert.PDFExportOptions
// as a typed helper for the common PDF case. Top-level storeToURL
// MediaDescriptor properties (such as FilterOptions or NoThumbnail) go in
// Request.StoreOptions instead.
func sceneFilterData(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	req := baseRequest(src, filepath.Join(dir, "filter-data.pdf"))
	req.FilterData = map[string]any{
		"PageRange":       "1",
		"Quality":         int32(90),
		"ExportBookmarks": true,
	}

	res, err := c.Convert(ctx, req)
	if err != nil {
		return fmt.Errorf("convert with FilterData: %w", err)
	}

	printResult("filter-data", res)

	_, _ = fmt.Fprintf(os.Stdout, "output: %s (PageRange=1 Quality=90 ExportBookmarks=true)\n", req.OutputPath)
	return nil
}

// sceneErrors shows the classified error contract: stable Code/Op plus
// errors.Is matching by public error code. Each case is deterministic and
// needs no special fixture.
func sceneErrors(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	// 1. A missing source is rejected in validate, before any URP call.
	_, missingErr := c.Convert(ctx, baseRequest(filepath.Join(dir, "missing.docx"), filepath.Join(dir, "missing.pdf")))
	showError("missing source", missingErr, loconvert.ErrInvalidConfig)

	if !errors.Is(missingErr, &loconvert.Error{Code: loconvert.ErrInvalidConfig}) {
		return fmt.Errorf("missing source: want INVALID_CONFIG, got %w", missingErr)
	}

	// 2. A format absent from the runtime Filter table (extensionless DST so
	// the explicit format is not rejected by the extension conflict check).
	_, formatErr := c.Convert(ctx, &loconvert.Request{
		InputPath: src, OutputPath: filepath.Join(dir, "unknown"),
		OutputFormat: "does_not_exist",
	})
	showError("unknown format", formatErr, loconvert.ErrUnsupportedFormat)

	if !errors.Is(formatErr, &loconvert.Error{Code: loconvert.ErrUnsupportedFormat}) {
		return fmt.Errorf("unknown format: want UNSUPPORTED_FORMAT, got %w", formatErr)
	}

	// 3. An already-canceled context is reported as CONVERSION_CANCELED.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	_, canceledErr := c.Convert(canceledCtx, baseRequest(src, filepath.Join(dir, "canceled.pdf")))
	showError("canceled context", canceledErr, loconvert.ErrCanceled)

	if !errors.Is(canceledErr, &loconvert.Error{Code: loconvert.ErrCanceled}) {
		return fmt.Errorf("canceled context: want CONVERSION_CANCELED, got %w", canceledErr)
	}

	_, _ = fmt.Fprintln(os.Stdout, "all three failures were classified without panics or hangs")
	return nil
}

func showError(label string, err error, want loconvert.ErrorCode) {
	cerr, ok := errors.AsType[*loconvert.Error](err)
	if !ok {
		_, _ = fmt.Fprintf(os.Stdout, "%s: %v (not a *loconvert.Error)\n", label, err)
		return
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s: code=%s op=%s matches_expected_code=%t cause=%v\n",
		label, cerr.Code, cerr.Op, errors.Is(err, &loconvert.Error{Code: want}), cerr.Cause)
}
