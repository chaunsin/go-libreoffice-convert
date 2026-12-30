// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// batchUsage renders the structured help for the batch subcommand.
func batchUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  loctl batch --format F [flags] FILE...

Flags:
  -f, --format F             target format (e.g. pdf)
  -n, --filter N             explicit internal filter name
  -o, --outdir D             output directory (default: each file's own directory)
  -r, --read-only            load sources read-only (default true; pass -r=false or --read-only=false to disable)
      --passwords P          comma-separated passwords, one per FILE
  -P, --password-file F      file with one password per line, in FILE order (mode 0600 required; '-' for stdin)
      --filter-data JSON     UNO FilterData for PDF and graphic exports, applied to every FILE
      --load-options JSON    MediaDescriptor load properties applied to every FILE
      --store-options JSON   top-level store properties, incl. FilterOptions for CSV/TXT, applied to every FILE
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for batch

Notes:
  --filter-data and --store-options follow the same UNO split as convert; run
  "loctl help convert" for the explanation and official parameter links.

  Flags may appear before or after FILE... (e.g. "batch FILE... --format md"
  and "batch --format md FILE..." are equivalent). Use "--" to end flag parsing.
  Path arguments (FILE..., -o/--outdir, -P/--password-file, --interaction-log) support absolute,
  relative, and home-relative (~/...) paths. Specifying ~<username> is rejected for user security.

  Passwords: -P/--password-file reads one password per line from F ('-' for stdin);
  F must be mode 0600 (group/other bits rejected; '-' is exempt).
  Passwords may also be passed via --passwords as a comma-separated list.

  -r/--read-only defaults to true (the safe load mode). Because it is a boolean flag,
  use -r=false or --read-only=false to load editable.

Exit Codes: 0 success, 1 usage error, 2 conversion failure, 3 partial batch failure.
`)
}

type batchFlags struct {
	commonConvertFlags

	outdir    string
	passwords string
}

func newBatchFlagSet(flags *batchFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("batch", flag.ContinueOnError)
	fs.Usage = batchUsage

	flags.register(fs, "file with one password per line, in FILE order (mode 0600 required; '-' for stdin)", " applied to every FILE")

	fs.StringVar(&flags.outdir, "outdir", "", "output directory (default: each file's own directory)")
	fs.StringVar(&flags.outdir, "o", "", "output directory (shorthand)")

	fs.StringVar(&flags.passwords, "passwords", "", "comma-separated passwords, one per FILE (empty entry = no password)")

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
func cmdBatch(ctx context.Context, args []string, cfg func() []loconvert.Option) (code int) {
	var (
		flags batchFlags
		fs    = newBatchFlagSet(&flags)
	)

	if status, ok := parseFileArgs(fs, args); !ok {
		return status
	}

	files := fs.Args()
	if len(files) == 0 {
		return failUsage("batch requires at least one FILE; put flags before or after the paths, " +
			"e.g. loctl batch --format pdf FILE...")
	}

	common, err := flags.validate()
	if err != nil {
		return failUsage("%v", err)
	}

	// Batch synthesizes destination names from --format, so there is no
	// per-file destination extension to infer from (FilterName-only stays valid).
	if flags.format == "" && flags.filterName == "" {
		return failUsage("batch requires --format or --filter")
	}

	expandedFiles := make([]string, len(files))
	for i, file := range files {
		exp, expErr := expandPath(file)
		if expErr != nil {
			return failUsage("input file: %v", expErr)
		}

		expandedFiles[i] = exp
	}

	outdir := flags.outdir
	if outdir != "" {
		exp, expErr := expandPath(outdir)
		if expErr != nil {
			return failUsage("--outdir: %v", expErr)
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

	destinations := make([]string, len(expandedFiles))
	seenDest := make(map[string]string, len(expandedFiles))

	for i, file := range expandedFiles {
		dest := batchDestination(file, outdir, flags.format)
		if sameFile(file, dest) {
			return failUsage("output path would overwrite source file %q; specify --outdir or --format", file)
		}

		loc := resolveLocation(dest)
		if prev, dup := seenDest[loc]; dup {
			return failUsage("multiple inputs (%q and %q) map to the same output path %q", prev, file, dest)
		}

		seenDest[loc] = file
		destinations[i] = dest
	}

	if outdir != "" {
		if info, statErr := os.Stat(outdir); statErr != nil || !info.IsDir() {
			return failUsage("--outdir %q is not a directory", outdir)
		}
	}

	cmdCtx, cancel := defaultCtx(ctx)

	c, err := newConverter(cmdCtx, cfg()...)
	if err != nil {
		cancel()
		return failUsage("configuration error: %v", err)
	}

	// A single observer accumulates events across files for --interaction-log;
	// other policies are built per file so each gets its own password.
	var sharedObserver *loconvert.ObserveInteractionHandler
	if flags.interactionPolicy == "observe" {
		sharedObserver = loconvert.NewObserveInteractionHandler()
	}

	var observer loconvert.InteractionHandler
	if sharedObserver != nil {
		observer = sharedObserver
	}

	defer finishConvertCommand(c, cancel, common.interactionLog, observer, &code)

	policies := make([]loconvert.InteractionHandler, len(expandedFiles))
	for i := range expandedFiles {
		if sharedObserver != nil {
			policies[i] = sharedObserver
			continue
		}

		policy, perr := interactionPolicy(flags.interactionPolicy, resolved[i])
		if perr != nil {
			return failUsage("%v", perr)
		}

		policies[i] = policy
	}

	requests := make(chan *loconvert.Request)
	go func() {
		defer close(requests)

		for i, file := range expandedFiles {
			req := &loconvert.Request{
				InputPath:          file,
				OutputPath:         destinations[i],
				OutputFormat:       flags.format,
				FilterName:         flags.filterName,
				ReadOnly:           &flags.readOnly,
				Password:           resolved[i],
				InteractionHandler: policies[i],
				FilterData:         common.filterData,
				LoadOptions:        common.loadOptions,
				StoreOptions:       common.storeOptions,
			}

			select {
			case requests <- req:
			case <-cmdCtx.Done():
				return
			}
		}
	}()

	seen := 0
	failed := 0

	for res := range c.ConvertStream(cmdCtx, requests) {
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

	src, closeSrc, err := openPasswordSource(path)
	if err != nil {
		return nil, err
	}
	defer closeSrc()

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
