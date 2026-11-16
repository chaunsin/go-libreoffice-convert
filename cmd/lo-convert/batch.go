// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// defaultCtx bounds the CLI process with a generous cancelable context so a
// stuck task cannot hang the shell forever; the per-task timeouts still apply.
// The parent carries SIGINT/SIGTERM cancellation. Callers must defer cancel.
func defaultCtx(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, time.Hour)
}

// cmdBatch implements `batch --format F [--outdir D] [--passwords ... | --password-file F] FILE...`
// on the same streaming pipeline the SDK exposes (FR-19: the CLI must not
// re-implement a batch path). Each request carries its own password, so a
// batch of differently encrypted documents works in one invocation. Output is
// one line per file; exit 0 when all succeeded, 3 on any failure, 2 when the
// whole pipeline is unavailable.
func cmdBatch(args []string, cfg func() []loconvert.Option, parent context.Context) int {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	fs.Usage = func() { fs.PrintDefaults() }
	format := fs.String("format", "", "target format (e.g. pdf)")
	filterName := fs.String("filter", "", "explicit internal Filter name")
	outdir := fs.String("outdir", "", "output directory (default: each file's own directory)")
	readOnly := fs.Bool("read-only", true, "load the source read-only (CLI default true; the SDK Request zero value is false)")
	passwords := fs.String("passwords", "", "comma-separated passwords, one per FILE (empty entry = no password)")
	passwordFile := fs.String("password-file", "", "file with one password per line, in FILE order (empty line = no password)")
	filterData := fs.String("filter-data", "", "JSON object of per-filter export options applied to every FILE")
	loadOptions := fs.String("load-options", "", "JSON object of MediaDescriptor load properties applied to every FILE")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	files := fs.Args()
	if len(files) == 0 {
		return failUsage("batch requires at least one FILE")
	}

	if *passwords != "" && *passwordFile != "" {
		return failUsage("--passwords and --password-file are mutually exclusive")
	}

	resolved, err := resolvePasswords(*passwords, *passwordFile, len(files))
	if err != nil {
		return failUsage("%v", err)
	}

	if strings.TrimSpace(*format) == "" && strings.TrimSpace(*filterName) == "" {
		return failUsage("batch requires --format or --filter")
	}

	if *outdir != "" {
		if info, statErr := os.Stat(*outdir); statErr != nil || !info.IsDir() {
			return failUsage("--outdir %q is not a directory", *outdir)
		}
	}

	fdata, err := parseOptionMap(*filterData)
	if err != nil {
		return failUsage("--filter-data: %v", err)
	}

	lopts, err := parseOptionMap(*loadOptions)
	if err != nil {
		return failUsage("--load-options: %v", err)
	}

	c, err := loconvert.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	requests := make(chan *loconvert.Request)
	go func() {
		defer close(requests)

		for i, file := range files {
			req := &loconvert.Request{
				InputPath:    file,
				OutputPath:   batchDestination(file, *outdir, *format),
				OutputFormat: *format,
				Options: map[string]any{
					"filter":   *filterName,
					"readOnly": *readOnly,
					"password": resolved[i],
				},
				FilterData:  fdata,
				LoadOptions: lopts,
			}

			select {
			case requests <- req:
			case <-ctx.Done():
				return
			}
		}
	}()

	failed := 0

	for res := range c.ConvertStream(ctx, requests) {
		if res.Err != nil {
			failed++

			_, _ = fmt.Fprintf(os.Stdout, "FAIL %s -> %s (%s: %v)\n", res.InputPath, res.OutputPath, errorCode(res.Err), res.Err)
			continue
		}

		_, _ = fmt.Fprintf(os.Stdout, "OK %s -> %s (%s, %d bytes)\n", res.InputPath, res.OutputPath, res.FilterName, res.Size)
	}

	switch {
	case failed == 0:
		return exitOK
	case failed == len(files):
		return exitFailed
	default:
		return exitPartial
	}
}

// resolvePasswords maps one password per FILE position. An empty entry (or an
// empty line) means that file is not encrypted. The file form is preferred for
// passwords containing commas and for keeping secrets out of shell history.
func resolvePasswords(spec, path string, count int) ([]string, error) {
	if path == "" {
		out := make([]string, count)
		if spec == "" {
			return out, nil
		}

		parts := strings.Split(spec, ",")
		if len(parts) != count {
			return nil, fmt.Errorf("--passwords has %d entries, want %d (one per FILE)", len(parts), count)
		}

		copy(out, parts)
		return out, nil
	}

	f, err := os.Open(path) //nolint:gosec // path is the operator-provided password file.
	if err != nil {
		return nil, fmt.Errorf("open password file: %w", err)
	}

	defer func() { _ = f.Close() }()

	out := make([]string, 0, count)

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		out = append(out, strings.TrimSuffix(scanner.Text(), "\r"))
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read password file: %w", err)
	}

	if len(out) != count {
		return nil, fmt.Errorf("--password-file has %d lines, want %d (one per FILE)", len(out), count)
	}
	return out, nil
}

// batchDestination derives the target path: outdir when given, otherwise the
// source's own directory. The normalized format becomes the extension; when no
// format is given (filter-only mode) the source extension is simply stripped.
func batchDestination(source, outdir, format string) string {
	base := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	if ext := strings.TrimLeft(strings.TrimSpace(format), "."); ext != "" {
		base += "." + ext
	}

	dir := filepath.Dir(source)
	if outdir != "" {
		dir = outdir
	}
	return filepath.Join(dir, base)
}
