// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// healthUsage renders the structured help for the health subcommand.
func healthUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert health

Flags:
  -h, --help                 help for health

Check LibreOffice endpoint health.

Exit Codes: 0 healthy, 4 unhealthy (distinct from 1 usage error).

Notes:
  Global flags such as -e/--endpoint and -t/--timeout must precede the
  subcommand (e.g. 'lo-convert --remote -e 127.0.0.1:2002 health'). By default the CLI
  starts a local LibreOffice; -e/--endpoint only applies with --remote.
`)
}

// cmdHealth implements `health`: probe capabilities and require a non-empty
// filter table (FR-11). Exit 0 healthy, 4 unhealthy (1 remains usage error).
func cmdHealth(parent context.Context, args []string, cfg func() []loconvert.Option) int {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.Usage = healthUsage

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	if len(fs.Args()) > 0 {
		return failUsage("health accepts no arguments, got %q", fs.Args()[0])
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
