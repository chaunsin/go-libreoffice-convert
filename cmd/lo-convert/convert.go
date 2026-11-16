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

// cmdConvert implements `convert SRC DST --format F [--filter N]`.
func cmdConvert(args []string, cfg func() []loconvert.Option, parent context.Context) int {
	fs := flag.NewFlagSet("convert", flag.ContinueOnError)
	fs.Usage = func() { fs.PrintDefaults() }
	format := fs.String("format", "", "target format (e.g. pdf)")
	filterName := fs.String("filter", "", "explicit internal Filter name")
	readOnly := fs.Bool("read-only", true, "load the source read-only (CLI default true; the SDK Request zero value is false)")
	password := fs.String("password", "", "password for an encrypted source (visible in the process list; prefer --password-file or LO_PASSWORD)")
	passwordFile := fs.String("password-file", "", "read the password from the first line of this file ('-' for stdin)")
	filterData := fs.String("filter-data", "", "JSON object of per-filter export options (e.g. '{\"Quality\":90}')")
	loadOptions := fs.String("load-options", "", "JSON object of MediaDescriptor load properties")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires SRC DST")
	}

	if strings.TrimSpace(*format) == "" && strings.TrimSpace(*filterName) == "" {
		return failUsage("convert requires --format or --filter")
	}

	pw, err := resolveConvertPassword(*password, *passwordFile)
	if err != nil {
		return failUsage("%v", err)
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

	res, err := c.Convert(ctx, &loconvert.Request{
		InputPath:    rest[0],
		OutputPath:   rest[1],
		OutputFormat: *format,
		Options: map[string]any{
			"filter":   *filterName,
			"readOnly": *readOnly,
			"password": pw,
		},
		FilterData:  fdata,
		LoadOptions: lopts,
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: convert %s: %s: %v\n", rest[0], errorCode(err), err)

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
		f, err := os.Open(filePath) //nolint:gosec // path is the operator-provided password file.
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

// isRequestError reports whether the exit code should be the argument/config
// code (1) instead of the conversion-failure code (2).
func isRequestError(err error) bool {
	cerr, ok := errors.AsType[*loconvert.Error](err)
	return ok && cerr.Code == loconvert.ErrInvalidConfig
}
