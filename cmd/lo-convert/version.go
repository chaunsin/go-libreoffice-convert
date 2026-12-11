// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// Build identity. These are vars so release builds inject them with
// -ldflags "-X main.version=vX.Y.Z -X main.buildTime=... -X main.commitHash=...".
// Un-injected development builds report "unknown" for time and commit.
// The default carries the semantic version without the "v" prefix; every
// injected value equals the git tag (with "v"), so `lo-convert --version`
// prints "1.0.0" un-injected and "v1.0.0" in release builds (docs/release.md §1).
var (
	version    = "1.0.0"
	buildTime  = "unknown"
	commitHash = "unknown"
)

// buildInfo renders the three-part build identity shared by --version and the
// version subcommand. The first line keeps the historical output shape.
func buildInfo() string {
	return fmt.Sprintf("lo-convert (go-libreoffice-convert) %s\nbuild_time: %s\ncommit: %s",
		version, buildTime, commitHash)
}

// versionUsage renders the structured help for the version subcommand.
func versionUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert version

Flags:
  -h, --help                 help for version

Print version and runtime info.

Notes:
  Global flags such as -e/--endpoint must precede the subcommand
  (e.g. 'lo-convert --remote -e 127.0.0.1:2002 version'). By default the CLI probes a local
  LibreOffice; -e/--endpoint only applies together with --remote.
  -t/--timeout also bounds the optional runtime probe (capped at 3s).
`)
}

// cmdVersion implements `version`: build identity (version / build time /
// commit hash) plus the connected Runtime version when a local or --remote
// Runtime is available (FR-11). The probe is optional; failures are not fatal.
func cmdVersion(ctx context.Context, args []string, cfg func() []loconvert.Option, timeout time.Duration) int {
	if code, ok := parseNoArgCommand("version", args, versionUsage); !ok {
		return code
	}

	_, _ = fmt.Fprintln(os.Stdout, buildInfo())

	// Bound the runtime probe with a short timeout (max 3s or user-specified)
	// so a slow or unreachable endpoint never hangs `lo-convert version`.
	probeTimeout := 3 * time.Second
	if timeout > 0 && timeout < probeTimeout {
		probeTimeout = timeout
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	c, err := newConverter(probeCtx, cfg()...)
	if err != nil {
		return exitOK // Runtime probe is optional here
	}
	defer func() { _ = c.Close() }()

	rt, err := c.Runtime(probeCtx)
	if err != nil {
		return exitOK
	}

	_, _ = fmt.Fprintf(os.Stdout, "runtime: %s %s\n", rt.ProductName, rt.Version)
	return exitOK
}
