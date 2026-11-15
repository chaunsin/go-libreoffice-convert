// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// cmdConvert implements `convert SRC DST --format F [--filter N]`.
func cmdConvert(args []string, cfg func() []engine.Option) int {
	fs := flag.NewFlagSet("convert", flag.ContinueOnError)
	fs.Usage = func() {}
	format := fs.String("format", "", "target format (e.g. pdf)")
	filterName := fs.String("filter", "", "explicit internal Filter name")
	readOnly := fs.Bool("read-only", true, "load the source read-only")
	password := fs.String("password", "", "password for an encrypted source document")
	filterData := fs.String("filter-data", "", "JSON object of per-filter export options (e.g. '{\"Quality\":90}')")
	loadOptions := fs.String("load-options", "", "JSON object of MediaDescriptor load properties")

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires SRC DST")
	}

	if strings.TrimSpace(*format) == "" && strings.TrimSpace(*filterName) == "" {
		return failUsage("convert requires --format or --filter")
	}

	fdata, err := parseOptionMap(*filterData)
	if err != nil {
		return failUsage("--filter-data: %v", err)
	}

	lopts, err := parseOptionMap(*loadOptions)
	if err != nil {
		return failUsage("--load-options: %v", err)
	}

	c, err := engine.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx()
	defer cancel()

	res, err := c.Convert(ctx, engine.Request{
		Source:           rest[0],
		Destination:      rest[1],
		Format:           *format,
		FilterName:       *filterName,
		ReadOnly:         *readOnly,
		Password:         *password,
		AutoDetectFilter: true,
		FilterData:       fdata,
		LoadOptions:      lopts,
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: convert %s: %s: %v\n", res.Source, errorCode(err), err)

		if isRequestError(err) {
			return exitUsage
		}
		return exitFailed
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s -> %s (%s, %d bytes)\n", res.Source, res.Destination, res.FilterName, res.Size)
	return exitOK
}

// isRequestError reports whether the exit code should be the argument/config
// code (1) instead of the conversion-failure code (2).
func isRequestError(err error) bool {
	var cerr *engine.Error
	return errors.As(err, &cerr) && cerr.Code == engine.CodeInvalidRequest
}
