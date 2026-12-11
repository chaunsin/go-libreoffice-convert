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
  -P, --password-file F      read password from first line of F (mode 0600 required; '-' for stdin)
      --filter-data JSON     per-filter export options (e.g. '{"Quality":90}')
      --load-options JSON    MediaDescriptor load properties
      --store-options JSON   MediaDescriptor store properties
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for convert

Notes:
  Flags may appear before or after SRC/DST (e.g. "convert SRC DST --format md"
  and "convert --format md SRC DST" are equivalent). Use "--" to end flag parsing.
  Path arguments (SRC, DST, -P/--password-file, --interaction-log) support absolute,
  relative, and home-relative (~/...) paths. Specifying ~<username> is rejected for user security.

  Passwords: -P/--password-file reads the first line of F ('-' for stdin);
  F must be mode 0600 (group/other bits rejected; '-' is exempt).
  LO_PASSWORD is the environment fallback. Prefer these over -p/--password,
  which is visible in the process list and shell history.

  -r/--read-only defaults to true (the safe load mode). Because it is a boolean flag,
  use -r=false or --read-only=false to load editable.

Exit Codes: 0 success, 1 usage error, 2 conversion failure.
`)
}

type commonConvertFlags struct {
	format            string
	filterName        string
	readOnly          bool
	passwordFile      string
	filterData        string
	loadOptions       string
	storeOptions      string
	interactionPolicy string
	interactionLog    string
}

func (f *commonConvertFlags) register(fs *flag.FlagSet, pwFileUsage, optionSuffix string) {
	fs.StringVar(&f.format, "format", "", "target format (e.g. pdf)")
	fs.StringVar(&f.format, "f", "", "target format (shorthand)")

	fs.StringVar(&f.filterName, "filter", "", "explicit internal Filter name")
	fs.StringVar(&f.filterName, "n", "", "explicit internal Filter name (shorthand)")

	fs.BoolVar(&f.readOnly, "read-only", true, "load the source read-only (default true)")
	fs.BoolVar(&f.readOnly, "r", true, "load the source read-only (shorthand)")

	fs.StringVar(&f.passwordFile, "password-file", "", pwFileUsage)
	fs.StringVar(&f.passwordFile, "P", "", pwFileUsage+" (shorthand)")

	fs.StringVar(&f.filterData, "filter-data", "", "JSON object of per-filter export options"+optionSuffix+" (e.g. '{\"Quality\":90}')")
	fs.StringVar(&f.loadOptions, "load-options", "", "JSON object of MediaDescriptor load properties"+optionSuffix)
	fs.StringVar(&f.storeOptions, "store-options", "", "JSON object of MediaDescriptor store properties"+optionSuffix)

	fs.StringVar(&f.interactionPolicy, "interaction-policy", "password", "interaction policy: observe|abort|password")
	fs.StringVar(&f.interactionLog, "interaction-log", "", "write de-identified interaction events to this file (only with --interaction-policy=observe)")
}

type parsedCommonConvert struct {
	filterData     map[string]any
	loadOptions    map[string]any
	storeOptions   map[string]any
	interactionLog string
}

func (f *commonConvertFlags) validate(cmd string) (parsedCommonConvert, error) {
	if strings.TrimSpace(f.format) == "" && strings.TrimSpace(f.filterName) == "" {
		return parsedCommonConvert{}, fmt.Errorf("%s requires --format or --filter", cmd)
	}

	if strings.ContainsAny(f.format, "/\\") || strings.Contains(f.format, "..") {
		return parsedCommonConvert{}, fmt.Errorf("invalid format %q: format cannot contain path separators", f.format)
	}

	fdata, err := parseOptionMap(f.filterData)
	if err != nil {
		return parsedCommonConvert{}, fmt.Errorf("--filter-data: %w", err)
	}

	lopts, err := parseOptionMap(f.loadOptions)
	if err != nil {
		return parsedCommonConvert{}, fmt.Errorf("--load-options: %w", err)
	}

	sopts, err := parseOptionMap(f.storeOptions)
	if err != nil {
		return parsedCommonConvert{}, fmt.Errorf("--store-options: %w", err)
	}

	if _, err := interactionPolicy(f.interactionPolicy, ""); err != nil {
		return parsedCommonConvert{}, err
	}

	logPath := ""

	if f.interactionLog != "" {
		exp, err := expandPath(f.interactionLog)
		if err != nil {
			return parsedCommonConvert{}, fmt.Errorf("--interaction-log: %w", err)
		}

		logPath = exp
	}

	warnUnusedInteractionLog(logPath, f.interactionPolicy)

	return parsedCommonConvert{
		filterData:     fdata,
		loadOptions:    lopts,
		storeOptions:   sopts,
		interactionLog: logPath,
	}, nil
}

// finishConvertCommand closes the converter, cancels the command context, and
// writes any requested interaction log. Log write failures upgrade exitOK to
// exitFailed so callers never silently lose audit output.
func finishConvertCommand(c cmdConverter, cancel context.CancelFunc, logPath string, observer loconvert.InteractionHandler, code *int) {
	_ = c.Close()

	cancel()

	if observer == nil {
		return
	}

	if logErr := writeInteractionLog(logPath, observer); logErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: interaction log: %v\n", logErr)

		if logPath != "" && *code == exitOK {
			*code = exitFailed
		}
	}
}

type convertFlags struct {
	commonConvertFlags

	password string
}

func newConvertFlagSet(flags *convertFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("convert", flag.ContinueOnError)
	fs.Usage = convertUsage

	flags.register(fs, "read the password from the first line of this file (mode 0600 required; '-' for stdin)", "")

	fs.StringVar(&flags.password, "password", "", "password for an encrypted source (visible in the process list; prefer --password-file or LO_PASSWORD)")
	fs.StringVar(&flags.password, "p", "", "password for an encrypted source (shorthand)")

	return fs
}

// cmdConvert implements `convert SRC DST --format F [--filter N]`.
//
//nolint:nonamedreturns // the deferred log write can upgrade the exit code.
func cmdConvert(ctx context.Context, args []string, cfg func() []loconvert.Option) (code int) {
	var (
		flags convertFlags
		fs    = newConvertFlagSet(&flags)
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

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires exactly 2 arguments: SRC DST (got %d: %q); "+
			"put flags before or after the paths, e.g. lo-convert convert --format md SRC DST", len(rest), rest)
	}

	common, err := flags.validate("convert")
	if err != nil {
		return failUsage("%v", err)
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

	policy, err := interactionPolicy(flags.interactionPolicy, pw)
	if err != nil {
		return failUsage("%v", err)
	}

	cmdCtx, cancel := defaultCtx(ctx)

	c, err := newConverter(cmdCtx, cfg()...)
	if err != nil {
		cancel()
		return failUsage("configuration error: %v", err)
	}

	defer finishConvertCommand(c, cancel, common.interactionLog, policy, &code)

	res, err := c.Convert(cmdCtx, &loconvert.Request{
		InputPath:          src,
		OutputPath:         dst,
		OutputFormat:       flags.format,
		FilterName:         flags.filterName,
		ReadOnly:           &flags.readOnly,
		Password:           pw,
		InteractionHandler: policy,
		FilterData:         common.filterData,
		LoadOptions:        common.loadOptions,
		StoreOptions:       common.storeOptions,
	})
	if err != nil {
		_, _ = fmt.Fprint(os.Stderr, convertFailureLine(src, res, err))

		if errors.Is(err, &loconvert.Error{Code: loconvert.ErrInvalidConfig}) {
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

	src, closeSrc, err := openPasswordSource(filePath)
	if err != nil {
		return "", err
	}
	defer closeSrc()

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
