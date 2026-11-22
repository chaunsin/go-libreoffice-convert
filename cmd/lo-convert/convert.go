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
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// convertUsage renders the structured help for the convert subcommand.
func convertUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert convert SRC DST --format F [flags]

Flags:
  -f, --format F             target format (e.g. pdf)
  -n, --filter N             explicit internal filter name
  -r, --read-only            load the source read-only (default true; pass -r=false or --read-only=false to disable)
  -p, --password P           source password (visible in process list; prefer --password-file)
  -P, --password-file F      read password from first line of F ('-' for stdin)
      --filter-data JSON     per-filter export options (e.g. '{"Quality":90}')
      --load-options JSON    MediaDescriptor load properties
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for convert

Notes:
  Flags may appear before or after SRC/DST (e.g. "convert SRC DST --format md"
  and "convert --format md SRC DST" are equivalent). Use "--" to end flag parsing.
  Path arguments (SRC, DST, -P/--password-file) support absolute, relative,
  and home-relative (~/...) paths. Specifying ~<username> is rejected for user security.

  Passwords: -P/--password-file reads the first line of F ('-' for stdin);
  LO_PASSWORD is the environment fallback. Prefer these over -p/--password,
  which is visible in the process list and shell history.

  -r/--read-only defaults to true (the safe load mode). Because it is a boolean flag,
  use -r=false or --read-only=false to load editable.

Exit Codes: 0 success, 1 usage error, 2 conversion failure.
`)
}

type convertFlags struct {
	format            string
	filterName        string
	readOnly          bool
	password          string
	passwordFile      string
	filterData        string
	loadOptions       string
	interactionPolicy string
	interactionLog    string
}

func newConvertFlagSet(flags *convertFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("convert", flag.ContinueOnError)
	fs.Usage = convertUsage

	fs.StringVar(&flags.format, "format", "", "target format (e.g. pdf)")
	fs.StringVar(&flags.format, "f", "", "target format (shorthand)")

	fs.StringVar(&flags.filterName, "filter", "", "explicit internal Filter name")
	fs.StringVar(&flags.filterName, "n", "", "explicit internal Filter name (shorthand)")

	fs.BoolVar(&flags.readOnly, "read-only", true, "load the source read-only (CLI default true; the SDK Request zero value is false)")
	fs.BoolVar(&flags.readOnly, "r", true, "load the source read-only (shorthand)")

	fs.StringVar(&flags.password, "password", "", "password for an encrypted source (visible in the process list; prefer --password-file or LO_PASSWORD)")
	fs.StringVar(&flags.password, "p", "", "password for an encrypted source (shorthand)")

	fs.StringVar(&flags.passwordFile, "password-file", "", "read the password from the first line of this file ('-' for stdin)")
	fs.StringVar(&flags.passwordFile, "P", "", "read the password from the first line of this file (shorthand)")

	fs.StringVar(&flags.filterData, "filter-data", "", "JSON object of per-filter export options (e.g. '{\"Quality\":90}')")

	fs.StringVar(&flags.loadOptions, "load-options", "", "JSON object of MediaDescriptor load properties")

	fs.StringVar(&flags.interactionPolicy, "interaction-policy", "password", "interaction policy: observe|abort|password")
	fs.StringVar(&flags.interactionLog, "interaction-log", "", "write de-identified interaction events to this file (only with --interaction-policy=observe)")

	return fs
}

// cmdConvert implements `convert SRC DST --format F [--filter N]`.
//
//nolint:nonamedreturns // the deferred log write can upgrade the exit code.
func cmdConvert(args []string, cfg func() []loconvert.Option, parent context.Context) (code int) {
	var flags convertFlags

	fs := newConvertFlagSet(&flags)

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

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires exactly 2 arguments: SRC DST (got %d: %q); "+
			"put flags before or after the paths, e.g. lo-convert convert --format md SRC DST", len(rest), rest)
	}

	if strings.TrimSpace(flags.format) == "" && strings.TrimSpace(flags.filterName) == "" {
		return failUsage("convert requires --format or --filter")
	}

	if strings.ContainsAny(flags.format, "/\\") || strings.Contains(flags.format, "..") {
		return failUsage("invalid format %q: format cannot contain path separators", flags.format)
	}

	src, err := expandPath(rest[0])
	if err != nil {
		return failUsage("input path: %v", err)
	}

	dst, err := expandPath(rest[1])
	if err != nil {
		return failUsage("output path: %v", err)
	}

	if sameFile(src, dst) {
		return failUsage("output path would overwrite source file %q; choose a different destination", src)
	}

	pw, err := resolveConvertPassword(flags.password, flags.passwordFile)
	if err != nil {
		return failUsage("%v", err)
	}

	fdata, err := parseOptionMap(flags.filterData)
	if err != nil {
		return failUsage("--filter-data: %v", err)
	}

	lopts, err := parseOptionMap(flags.loadOptions)
	if err != nil {
		return failUsage("--load-options: %v", err)
	}

	policy, err := interactionPolicy(flags.interactionPolicy, pw)
	if err != nil {
		return failUsage("%v", err)
	}

	warnUnusedInteractionLog(flags.interactionLog, flags.interactionPolicy)

	c, err := loconvert.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	defer func() {
		if logErr := writeInteractionLog(flags.interactionLog, policy); logErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "lo-convert: interaction log: %v\n", logErr)

			if flags.interactionLog != "" && code == exitOK {
				code = exitFailed
			}
		}
	}()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	res, err := c.Convert(ctx, &loconvert.Request{
		InputPath:    src,
		OutputPath:   dst,
		OutputFormat: flags.format,
		Options: map[string]any{
			"filter":             flags.filterName,
			"readOnly":           flags.readOnly,
			"password":           pw,
			"interactionHandler": policy,
		},
		FilterData:  fdata,
		LoadOptions: lopts,
	})
	if err != nil {
		_, _ = fmt.Fprint(os.Stderr, convertFailureLine(src, res, err))

		if isRequestError(err) {
			return exitUsage
		}
		return exitFailed
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s -> %s (%s, %d bytes)\n", res.InputPath, res.OutputPath, res.FilterName, res.Size)
	return exitOK
}

// resolveConvertPassword picks the password source in order: --password,
// --password-file (first line; "-" reads stdin), then LO_PASSWORD. The value
// is never echoed in error messages or logs.
func resolveConvertPassword(flagValue, filePath string) (string, error) {
	if flagValue != "" && filePath != "" {
		return "", errors.New("--password and --password-file are mutually exclusive")
	}

	if flagValue != "" {
		return flagValue, nil
	}

	if filePath == "" {
		return os.Getenv("LO_PASSWORD"), nil
	}

	var src io.Reader
	if filePath == "-" {
		src = os.Stdin
	} else {
		expanded, err := expandPath(filePath)
		if err != nil {
			return "", fmt.Errorf("password file: %w", err)
		}

		f, err := os.Open(expanded) //nolint:gosec // path is the operator-provided password file.
		if err != nil {
			return "", fmt.Errorf("open password file: %w", err)
		}

		defer func() { _ = f.Close() }()

		src = f
	}

	line, err := bufio.NewReader(src).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}

	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

// convertFailureLine renders the stderr line for a failed convert task. An
// unknown terminal status is marked so callers do not blindly retry a task
// whose remote effect cannot be confirmed.
func convertFailureLine(src string, res *loconvert.Result, err error) string {
	statusSuffix := ""
	if res != nil && res.Status == loconvert.TaskUnknown {
		statusSuffix = " (status=unknown)"
	}
	return fmt.Sprintf("lo-convert: convert %s: %s: %v%s\n", src, errorCode(err), err, statusSuffix)
}

// isRequestError reports whether the exit code should be the argument/config
// code (1) instead of the conversion-failure code (2).
func isRequestError(err error) bool {
	cerr, ok := errors.AsType[*loconvert.Error](err)
	return ok && cerr.Code == loconvert.ErrInvalidConfig
}
