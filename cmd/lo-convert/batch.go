// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// batchUsage renders the structured help for the batch subcommand.
func batchUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert batch --format F [flags] FILE...

Flags:
  -f, --format F             target format (e.g. pdf)
  -n, --filter N             explicit internal filter name
  -o, --outdir D             output directory (default: each file's own directory)
  -r, --read-only            load sources read-only (default true; pass -r=false or --read-only=false to disable)
      --passwords P          comma-separated passwords, one per FILE
  -P, --password-file F      file with one password per line, in FILE order ('-' for stdin)
      --filter-data JSON     per-filter export options applied to every FILE
      --load-options JSON    MediaDescriptor load properties applied to every FILE
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for batch

Notes:
  Flags may appear before or after FILE... (e.g. "batch FILE... --format md"
  and "batch --format md FILE..." are equivalent). Use "--" to end flag parsing.
  Path arguments (FILE..., -o/--outdir, -P/--password-file) support absolute,
  relative, and home-relative (~/...) paths. Specifying ~<username> is rejected for user security.

  Passwords: -P/--password-file reads one password per line from F ('-' for stdin);
  passwords may also be passed via --passwords as a comma-separated list.

  -r/--read-only defaults to true (the safe load mode). Because it is a boolean flag,
  use -r=false or --read-only=false to load editable.

Exit Codes: 0 success, 1 usage error, 2 conversion failure, 3 partial batch failure.
`)
}

type batchFlags struct {
	format            string
	filterName        string
	outdir            string
	readOnly          bool
	passwords         string
	passwordFile      string
	filterData        string
	loadOptions       string
	interactionPolicy string
	interactionLog    string
}

func newBatchFlagSet(flags *batchFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	fs.Usage = batchUsage

	fs.StringVar(&flags.format, "format", "", "target format (e.g. pdf)")
	fs.StringVar(&flags.format, "f", "", "target format (shorthand)")

	fs.StringVar(&flags.filterName, "filter", "", "explicit internal Filter name")
	fs.StringVar(&flags.filterName, "n", "", "explicit internal Filter name (shorthand)")

	fs.StringVar(&flags.outdir, "outdir", "", "output directory (default: each file's own directory)")
	fs.StringVar(&flags.outdir, "o", "", "output directory (shorthand)")

	fs.BoolVar(&flags.readOnly, "read-only", true, "load the source read-only (CLI default true; the SDK Request zero value is false)")
	fs.BoolVar(&flags.readOnly, "r", true, "load the source read-only (shorthand)")

	fs.StringVar(&flags.passwords, "passwords", "", "comma-separated passwords, one per FILE (empty entry = no password)")

	fs.StringVar(&flags.passwordFile, "password-file", "", "file with one password per line, in FILE order ('-' for stdin)")
	fs.StringVar(&flags.passwordFile, "P", "", "file with one password per line (shorthand)")

	fs.StringVar(&flags.filterData, "filter-data", "", "JSON object of per-filter export options applied to every FILE")

	fs.StringVar(&flags.loadOptions, "load-options", "", "JSON object of MediaDescriptor load properties applied to every FILE")

	fs.StringVar(&flags.interactionPolicy, "interaction-policy", "password", "interaction policy: observe|abort|password")
	fs.StringVar(&flags.interactionLog, "interaction-log", "", "write de-identified interaction events to this file (only with --interaction-policy=observe)")

	return fs
}

// cmdBatch implements `batch --format F [--outdir D] [--passwords ... | --password-file F] FILE...`
// on the same streaming pipeline the SDK exposes (FR-19: the CLI must not
// re-implement a batch path). Each request carries its own password, so a
// batch of differently encrypted documents works in one invocation. Output is
// one line per file; exit 0 when all succeeded, 3 on any failure, 2 when the
// whole pipeline is unavailable.
//
//nolint:nonamedreturns // the deferred log write can upgrade the exit code.
func cmdBatch(parent context.Context, args []string, cfg func() []loconvert.Option) (code int) {
	var (
		flags batchFlags
		fs    = newBatchFlagSet(&flags)
	)

	reordered, argErr := reorderArgs(fs, args)
	if argErr != nil {
		return failUsage("%v", argErr)
	}

	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	files := fs.Args()
	if len(files) == 0 {
		return failUsage("batch requires at least one FILE; put flags before or after the paths, " +
			"e.g. lo-convert batch --format pdf FILE...")
	}

	expandedFiles := make([]string, len(files))
	for i, file := range files {
		exp, err := expandPath(file)
		if err != nil {
			return failUsage("input file: %v", err)
		}

		expandedFiles[i] = exp
	}

	outdir := flags.outdir
	if outdir != "" {
		exp, err := expandPath(outdir)
		if err != nil {
			return failUsage("--outdir: %v", err)
		}

		outdir = exp
	}

	if flags.passwords != "" && flags.passwordFile != "" {
		return failUsage("--passwords and --password-file are mutually exclusive")
	}

	resolved, err := resolvePasswords(flags.passwords, flags.passwordFile, len(expandedFiles))
	if err != nil {
		return failUsage("%v", err)
	}

	if strings.TrimSpace(flags.format) == "" && strings.TrimSpace(flags.filterName) == "" {
		return failUsage("batch requires --format or --filter")
	}

	if strings.ContainsAny(flags.format, "/\\") || strings.Contains(flags.format, "..") {
		return failUsage("invalid format %q: format cannot contain path separators", flags.format)
	}

	for _, file := range expandedFiles {
		dest := batchDestination(file, outdir, flags.format)
		if sameFile(file, dest) {
			return failUsage("output path would overwrite source file %q; specify --outdir or --format", file)
		}
	}

	if outdir != "" {
		if info, statErr := os.Stat(outdir); statErr != nil || !info.IsDir() {
			return failUsage("--outdir %q is not a directory", outdir)
		}
	}

	fdata, err := parseOptionMap(flags.filterData)
	if err != nil {
		return failUsage("--filter-data: %v", err)
	}

	lopts, err := parseOptionMap(flags.loadOptions)
	if err != nil {
		return failUsage("--load-options: %v", err)
	}

	if _, perr := interactionPolicy(flags.interactionPolicy, ""); perr != nil {
		return failUsage("%v", perr)
	}

	warnUnusedInteractionLog(flags.interactionLog, flags.interactionPolicy)

	c, err := loconvert.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	// A single observer accumulates events across files for --interaction-log;
	// other policies are built per file so each gets its own password.
	var sharedObserver *loconvert.ObserveInteractionHandler
	if flags.interactionPolicy == "observe" {
		sharedObserver = &loconvert.ObserveInteractionHandler{}
	}
	defer func() {
		if sharedObserver == nil {
			return
		}

		if logErr := writeInteractionLog(flags.interactionLog, sharedObserver); logErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "lo-convert: interaction log: %v\n", logErr)

			if flags.interactionLog != "" && code == exitOK {
				code = exitFailed
			}
		}
	}()

	requests := make(chan *loconvert.Request)
	go func() {
		defer close(requests)

		for i, file := range expandedFiles {
			var (
				policy loconvert.InteractionHandler
				perr   error
			)

			if sharedObserver != nil {
				policy = sharedObserver
			} else {
				policy, perr = interactionPolicy(flags.interactionPolicy, resolved[i])
				if perr != nil {
					return // already validated before the loop
				}
			}

			req := &loconvert.Request{
				InputPath:    file,
				OutputPath:   batchDestination(file, outdir, flags.format),
				OutputFormat: flags.format,
				Options: map[string]any{
					"filter":             flags.filterName,
					"readOnly":           flags.readOnly,
					"password":           resolved[i],
					"interactionHandler": policy,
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

	seen := 0
	failed := 0

	for res := range c.ConvertStream(ctx, requests) {
		seen++

		if res.Err != nil {
			failed++

			_, _ = fmt.Fprint(os.Stdout, batchFailureLine(res))
			continue
		}

		_, _ = fmt.Fprintf(os.Stdout, "OK %s -> %s (%s, %d bytes)\n", res.InputPath, res.OutputPath, res.FilterName, res.Size)
	}

	return batchExitCode(seen, failed, len(files))
}

// batchFailureLine renders the stdout FAIL line for one failed batch task.
// The FAIL prefix and counting stay unchanged; an unknown terminal status is
// marked inside the parentheses so callers do not blindly retry it.
func batchFailureLine(res *loconvert.Result) string {
	statusSuffix := ""
	if res.Status == loconvert.TaskUnknown {
		statusSuffix = ", status=unknown"
	}
	return fmt.Sprintf("FAIL %s -> %s (%s: %v%s)\n", res.InputPath, res.OutputPath, errorCode(res.Err), res.Err, statusSuffix)
}

// batchExitCode maps stream completion counts to the CLI exit code.
// Exit 0 requires all files processed without errors (seen == total && failed == 0).
// Exit 2 on pipeline interruption (seen < total) or total failure (failed == total).
// Exit 3 on partial batch failure.
func batchExitCode(seen, failed, total int) int {
	switch {
	case seen == total && failed == 0:
		return exitOK
	case seen < total || failed == total:
		return exitFailed
	default:
		return exitPartial
	}
}

// resolvePasswords maps one password per FILE position. An empty entry (or an
// empty line) means that file is not encrypted. The file form ('-' for stdin)
// is preferred for passwords containing commas and for keeping secrets out of
// shell history.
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

	var src io.Reader
	if path == "-" {
		src = os.Stdin
	} else {
		exp, err := expandPath(path)
		if err != nil {
			return nil, fmt.Errorf("password file: %w", err)
		}

		f, err := os.Open(exp) //nolint:gosec // path is the operator-provided password file.
		if err != nil {
			return nil, fmt.Errorf("open password file: %w", err)
		}

		defer func() { _ = f.Close() }()

		src = f
	}

	out := make([]string, 0, count)

	scanner := bufio.NewScanner(src)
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
		base += "." + filepath.Base(ext)
	}

	dir := filepath.Dir(source)
	if outdir != "" {
		dir = outdir
	}
	return filepath.Join(dir, base)
}
