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

// filtersUsage renders the structured help for the filters subcommand.
func filtersUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert filters

Aliases:
  capabilities

Flags:
  -h, --help                 help for filters

List available import/export filters.

Notes:
  Global flags such as -e/--endpoint and -t/--timeout must precede the
  subcommand (e.g. 'lo-convert --remote -e 127.0.0.1:2002 filters'). By default the CLI
  starts a local LibreOffice; -e/--endpoint only applies with --remote.
`)
}

// cmdFilters implements `filters` (alias `capabilities`): Runtime information
// plus the Filter table (FR-11 / AC-005, AC-011).
func cmdFilters(ctx context.Context, args []string, cfg func() []loconvert.Option) int {
	fs := flag.NewFlagSet("filters", flag.ContinueOnError)
	fs.Usage = filtersUsage

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	if len(fs.Args()) > 0 {
		return failUsage("filters accepts no arguments, got %q", fs.Args()[0])
	}

	c, err := loconvert.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	cmdCtx, cancel := defaultCtx(ctx)
	defer cancel()

	caps, err := c.Capabilities(cmdCtx)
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
	names := make([]string, 0, 3)
	if f.Import {
		names = append(names, "IMPORT")
	}

	if f.Export {
		names = append(names, "EXPORT")
	}

	if f.Default {
		names = append(names, "DEFAULT")
	}
	return strings.Join(names, ",")
}
