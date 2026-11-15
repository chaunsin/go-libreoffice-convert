package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/converter"
)

// defaultCtx bounds the CLI process with a generous cancelable context so a
// stuck task cannot hang the shell forever; the per-task timeouts still
// apply.
func defaultCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(time.Hour)
		cancel()
	}()
	return ctx
}

// cmdBatch implements `batch --format F [--outdir D] [--passwords ... | --password-file F] FILE...`
// on the same streaming pipeline the SDK exposes (FR-19: the CLI must not
// re-implement a batch path). Each request carries its own password, so a
// batch of differently encrypted documents works in one invocation. Output is
// one line per file; exit 0 when all succeeded, 3 on any failure, 2 when the
// whole pipeline is unavailable.
func cmdBatch(args []string, cfg func() []converter.Option) int {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	fs.Usage = func() {}
	format := fs.String("format", "", "target format (e.g. pdf)")
	filterName := fs.String("filter", "", "explicit internal Filter name")
	outdir := fs.String("outdir", "", "output directory (default: each file's own directory)")
	readOnly := fs.Bool("read-only", true, "load the source read-only")
	passwords := fs.String("passwords", "", "comma-separated passwords, one per FILE (empty entry = no password)")
	passwordFile := fs.String("password-file", "", "file with one password per line, in FILE order (empty line = no password)")

	if err := fs.Parse(args); err != nil {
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

	c, err := converter.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	requests := make(chan converter.Request)
	go func() {
		defer close(requests)

		for i, file := range files {
			requests <- converter.Request{
				Source:           file,
				Destination:      batchDestination(file, *outdir, *format),
				Format:           *format,
				FilterName:       *filterName,
				ReadOnly:         *readOnly,
				Password:         resolved[i],
				AutoDetectFilter: true,
			}
		}
	}()

	failed := 0

	for res := range c.ConvertStream(defaultCtx(), requests) {
		if res.Err != nil {
			failed++

			_, _ = fmt.Fprintf(os.Stdout, "FAIL %s -> %s (%s: %v)\n", res.Source, res.Destination, errorCode(res.Err), res.Err)
			continue
		}

		_, _ = fmt.Fprintf(os.Stdout, "OK %s -> %s (%s, %d bytes)\n", res.Source, res.Destination, res.FilterName, res.Size)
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
// source's own directory, with the normalized format as the extension.
func batchDestination(source, outdir, format string) string {
	ext := "." + strings.TrimLeft(strings.TrimSpace(format), ".")

	dir := filepath.Dir(source)
	if outdir != "" {
		dir = outdir
	}
	return filepath.Join(dir, strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))+ext)
}
