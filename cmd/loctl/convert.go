// Copyright (c) 2026-2027 chaunsin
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

const convertFlagsHelp = `  -f, --format F             target format (e.g. pdf); optional when DST has a file extension
  -n, --filter N             explicit internal filter name
  -r, --read-only            load the source read-only (default true; pass -r=false or --read-only=false to disable)
  -p, --password P           source password (visible in process list; prefer --password-file)
  -P, --password-file F      read password from first line of F (mode 0600 required; '-' for stdin)
      --filter-data JSON     UNO FilterData for PDF and graphic exports (e.g. '{"Quality":90}')
      --load-options JSON    MediaDescriptor load properties
      --store-options JSON   top-level store properties, incl. FilterOptions for CSV/TXT
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for convert
`

// convertUsage renders the structured help for the convert subcommand.
func convertUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  loctl convert SRC DST [--format F] [flags]

Flags:
`+convertFlagsHelp+`
Notes:
  Flags may appear before or after SRC/DST (e.g. "convert SRC DST --format md"
  and "convert --format md SRC DST" are equivalent). Use "--" to end flag parsing.

  Export options come from two different UNO properties in LibreOffice:
    --filter-data    sets FilterData (PDF, PNG/JPG/SVG/WebP)
    --store-options  sets top-level store properties, including the older
                     FilterOptions string used by CSV and Text (encoded)
  That split is LibreOffice's own history; unknown keys are usually ignored
  silently. Official parameter lists:
    PDF   https://help.libreoffice.org/latest/en-US/text/shared/guide/pdf_params.html
    CSV   https://help.libreoffice.org/latest/en-US/text/shared/guide/csv_params.html
    Image https://help.libreoffice.org/latest/en-US/text/shared/guide/graphic_export_params.html

  Target format priority: --filter > --format > DST file extension (e.g. out.docx
  implies docx). Without --filter, --format and a DST extension must match when
  both are set; a DST without a file extension requires --format or --filter.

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

	fs.StringVar(&f.filterData, "filter-data", "", "JSON object of UNO FilterData for PDF and graphic exports"+optionSuffix+" (e.g. '{\"Quality\":90}')")
	fs.StringVar(&f.loadOptions, "load-options", "", "JSON object of MediaDescriptor load properties"+optionSuffix)
	fs.StringVar(&f.storeOptions, "store-options", "", "JSON object of top-level store properties, incl. FilterOptions for CSV/TXT"+optionSuffix)

	fs.StringVar(&f.interactionPolicy, "interaction-policy", "password", "interaction policy: observe|abort|password")
	fs.StringVar(&f.interactionLog, "interaction-log", "", "write de-identified interaction events to this file (only with --interaction-policy=observe)")
}

type parsedCommonConvert struct {
	filterData     map[string]any
	loadOptions    map[string]any
	storeOptions   map[string]any
	interactionLog string
}

func (f *commonConvertFlags) validate() (parsedCommonConvert, error) {
	f.format = strings.TrimSpace(f.format)

	if strings.ContainsAny(f.format, "/\\") || strings.Contains(f.format, "..") {
		return parsedCommonConvert{}, fmt.Errorf("invalid format %q: format cannot contain path separators or \"..\"", f.format)
	}

	if f.format != "" && strings.TrimLeft(f.format, ".") == "" {
		return parsedCommonConvert{}, fmt.Errorf("invalid format %q: format must contain a name", f.format)
	}

	if f.filterName != "" && strings.TrimSpace(f.filterName) != f.filterName {
		return parsedCommonConvert{}, fmt.Errorf("invalid --filter %q: filter name cannot have leading or trailing whitespace", f.filterName)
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

	if _, err := parseInteractionPolicy(f.interactionPolicy); err != nil {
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
	closeConverter(c)

	cancel()

	if observer == nil {
		return
	}

	if logErr := writeInteractionLog(logPath, observer); logErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: interaction log: %v\n", logErr)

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

// cmdConvert implements `convert SRC DST [--format F] [--filter N]`.
//
//nolint:nonamedreturns // the deferred log write can upgrade the exit code.
func cmdConvert(ctx context.Context, args []string, cfg func() []loconvert.Option) (code int) {
	var (
		flags convertFlags
		fs    = newConvertFlagSet(&flags)
	)

	if status, ok := parseFileArgs(fs, args); !ok {
		return status
	}

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires exactly 2 arguments: SRC DST (got %d: %q); "+
			"put flags before or after the paths, e.g. loctl convert --format md SRC DST", len(rest), rest)
	}

	common, err := flags.validate()
	if err != nil {
		return failUsage("%v", err)
	}

	src, dst, err := conversionPaths(rest[0], rest[1])
	if err != nil {
		return failUsage("%v", err)
	}

	if err = validateTargetFormat("convert", flags.format, flags.filterName, dst); err != nil {
		return failUsage("%v", err)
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

// validateTargetFormat enforces the target format contract before starting
// LibreOffice. With no --filter, --format or a usable DST extension must be
// present, and when both are given their normalized forms must agree. preview
// calls it with command="preview" and format="pdf" to reject non-.pdf
// destination extensions with preview-specific guidance.
func validateTargetFormat(command, format, filterName, dst string) error {
	if filterName != "" {
		return nil
	}

	norm := func(s string) string {
		return strings.ToLower(strings.TrimLeft(strings.TrimSpace(s), "."))
	}

	format = norm(format)

	ext := ""

	if dst != "" && !strings.HasSuffix(dst, "/") && !strings.HasSuffix(dst, "\\") {
		base := filepath.Base(dst)
		if raw := filepath.Ext(base); raw != "" && raw != base {
			ext = norm(raw)
		}
	}

	if format == "" {
		if ext == "" {
			return fmt.Errorf("%s requires --format or --filter when DST has no file extension", command)
		}
		return nil
	}

	if ext != "" && ext != format {
		if command == "preview" {
			return fmt.Errorf("preview destination must have a .pdf or no file extension (got extension %q)", ext)
		}
		return fmt.Errorf("--format %q conflicts with DST extension %q (omit --format to infer from DST)", format, ext)
	}
	return nil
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
	return fmt.Sprintf("loctl: convert %s: %s: %v%s\n", src, errorCode(err), err, statusSuffix)
}
