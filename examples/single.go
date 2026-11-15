package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chaunsin/go-libreoffice-convert/converter"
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

	res, err := c.Convert(ctx, converter.Request{
		SourceReader:      bytes.NewReader(data),
		DestinationWriter: &pdf,
		Format:            "pdf",
		AutoDetectFilter:  true,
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

// sceneErrors shows the classified error contract: stable Code/Op plus the
// errors.Is sentinels. Each case is deterministic and needs no special fixture.
func sceneErrors(ctx context.Context, args []string) error {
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

	// 1. A missing source is rejected in validate, before any URP call.
	_, missingErr := c.Convert(ctx, baseRequest(filepath.Join(dir, "missing.docx"), filepath.Join(dir, "missing.pdf")))
	showError("missing source", missingErr, converter.ErrInvalidRequest)

	if !errors.Is(missingErr, converter.ErrInvalidRequest) {
		return fmt.Errorf("missing source: want ErrInvalidRequest, got %w", missingErr)
	}

	// 2. A format absent from the runtime Filter table.
	_, formatErr := c.Convert(ctx, converter.Request{
		Source: src, Destination: filepath.Join(dir, "unknown.pdf"),
		Format: "does_not_exist", AutoDetectFilter: true,
	})
	showError("unknown format", formatErr, converter.ErrUnsupportedFormat)

	if !errors.Is(formatErr, converter.ErrUnsupportedFormat) {
		return fmt.Errorf("unknown format: want ErrUnsupportedFormat, got %w", formatErr)
	}

	// 3. An already-canceled context is reported as TIMEOUT, not INTERNAL.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	_, canceledErr := c.Convert(canceledCtx, baseRequest(src, filepath.Join(dir, "canceled.pdf")))
	showError("canceled context", canceledErr, converter.ErrTimeout)

	if !errors.Is(canceledErr, converter.ErrTimeout) {
		return fmt.Errorf("canceled context: want ErrTimeout, got %w", canceledErr)
	}

	_, _ = fmt.Fprintln(os.Stdout, "all three failures were classified without panics or hangs")
	return nil
}

func showError(label string, err, want error) {
	var cerr *converter.Error

	if !errors.As(err, &cerr) {
		_, _ = fmt.Fprintf(os.Stdout, "%s: %v (not a *converter.Error)\n", label, err)
		return
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s: code=%s op=%s matches_expected_sentinel=%t cause=%v\n",
		label, cerr.Code, cerr.Op, errors.Is(err, want), cerr.Err)
}
