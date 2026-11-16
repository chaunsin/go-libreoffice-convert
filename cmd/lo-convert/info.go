// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// cmdFilters implements `filters` (alias `capabilities`): Runtime information
// plus the Filter table (FR-11 / AC-005, AC-011).
func cmdFilters(args []string, cfg func() []loconvert.Option, parent context.Context) int {
	fs := flag.NewFlagSet("filters", flag.ContinueOnError)
	fs.Usage = func() { fs.PrintDefaults() }

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	c, err := loconvert.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	caps, err := c.Capabilities(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: filters: %v\n", err)
		return exitFailed
	}

	_, _ = fmt.Fprintf(os.Stdout, "runtime: %s %s (endpoint %s, connected %s)\n",
		caps.ProductName, caps.Version, caps.Endpoint, caps.ConnectedAt.Format("2006-01-02 15:04:05"))
	_, _ = fmt.Fprintf(os.Stdout, "filters: %d\n\n", len(caps.Filters))
	_, _ = fmt.Fprintln(os.Stdout, "Name\tUIName\tService\tType\tFlags\tExtensions")

	for _, f := range caps.Filters {
		_, _ = fmt.Fprintf(os.Stdout, "%s\t%s\t%s\t%s\t%s\t%s\n",
			f.Name, f.UIName, f.DocumentService, f.Type, filterFlags(f), strings.Join(f.Extensions, ","))
	}
	return exitOK
}

// filterFlags renders the capability bits as their official names.
func filterFlags(f loconvert.FilterView) string {
	flags := ""
	if f.Import {
		flags += "IMPORT,"
	}

	if f.Export {
		flags += "EXPORT,"
	}

	if f.Default {
		flags += "DEFAULT,"
	}
	return strings.TrimSuffix(flags, ",")
}

// cmdHealth implements `health`: probe the Runtime and require a non-empty
// capability table (FR-11). Exit 0 healthy, 1 not.
func cmdHealth(args []string, cfg func() []loconvert.Option, parent context.Context) int {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.Usage = func() { fs.PrintDefaults() }

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	c, err := loconvert.New(cfg()...)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: health: %v\n", err)
		return exitUnhealth
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	caps, err := c.Capabilities(ctx)
	if err != nil || len(caps.Filters) == 0 {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: health: unhealthy\n")
		return exitUnhealth
	}

	_, _ = fmt.Fprintf(os.Stdout, "healthy: %s %s, %d filters, endpoint %s\n",
		caps.ProductName, caps.Version, len(caps.Filters), caps.Endpoint)
	return exitOK
}

// cmdVersion implements `version`: build identity (version / build time /
// commit hash) plus the connected Runtime version when an endpoint is
// available (FR-11).
func cmdVersion(args []string, endpoint string, parent context.Context) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.Usage = func() { fs.PrintDefaults() }

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	_, _ = fmt.Fprintln(os.Stdout, buildInfo())

	c, err := loconvert.New(loconvert.WithConfig(cliConfig(endpoint, 0)))
	if err != nil {
		return exitOK // Runtime probe is optional here
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := defaultCtx(parent)
	defer cancel()

	rt, err := c.Runtime(ctx)
	if err != nil {
		return exitOK
	}

	_, _ = fmt.Fprintf(os.Stdout, "runtime: %s %s\n", rt.ProductName, rt.Version)
	return exitOK
}
