// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Command lo-convert drives the go-libreoffice-convert SDK from a shell. It
// never starts LibreOffice; an already-running headless instance must listen
// on the URP endpoint (FR-11).
//
// Usage:
//
//	lo-convert [global flags] convert SRC DST --format F [--filter N]
//	lo-convert [global flags] batch --format F [--outdir D] FILE...
//	lo-convert [global flags] filters
//	lo-convert [global flags] health
//	lo-convert [global flags] version
//
// Global flags: --endpoint host:port (default 127.0.0.1:2002, overridden by
// LO_ENDPOINT), --timeout seconds (default 90), --version prints the build
// information and exits. Exit codes: 0 success, 1 argument/configuration
// error, 2 conversion failure, 3 partial batch failure.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// Build identity. These are vars so release builds inject them with
// -ldflags "-X main.version=vX.Y.Z -X main.buildTime=... -X main.commitHash=...".
// Un-injected development builds report "unknown" for time and commit.
var (
	version    = "0.1.0"
	buildTime  = "unknown"
	commitHash = "unknown"
)

// buildInfo renders the three-part build identity shared by --version and the
// version subcommand. The first line keeps the historical output shape.
func buildInfo() string {
	return fmt.Sprintf("lo-convert (go-libreoffice-convert) %s\nbuild_time: %s\ncommit: %s",
		version, buildTime, commitHash)
}

const (
	exitOK       = 0
	exitUsage    = 1
	exitFailed   = 2
	exitPartial  = 3
	exitUnhealth = 1
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("lo-convert", flag.ContinueOnError)
	fs.Usage = func() { usage(fs) }
	endpoint := fs.String("endpoint", defaultEndpoint(), "LibreOffice URP endpoint host:port")
	timeout := fs.Duration("timeout", 90*time.Second, "worker timeout per task")
	showVersion := fs.Bool("version", false, "print build version, build time and commit hash, then exit")

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	// --version must work without a COMMAND or a running LibreOffice.
	if *showVersion {
		_, _ = fmt.Fprintln(os.Stdout, buildInfo())
		return exitOK
	}

	rest := fs.Args()
	if len(rest) == 0 {
		usage(fs)
		return exitUsage
	}

	cfg := func() []engine.Option {
		return []engine.Option{
			engine.WithEndpoint(*endpoint),
			engine.WithWorkerTimeout(*timeout),
		}
	}

	switch rest[0] {
	case "convert":
		return cmdConvert(rest[1:], cfg)
	case "batch":
		return cmdBatch(rest[1:], cfg)
	case "filters", "capabilities":
		return cmdFilters(rest[1:], cfg)
	case "health":
		return cmdHealth(rest[1:], cfg)
	case "version":
		return cmdVersion(rest[1:], *endpoint)
	default:
		fmt.Fprintf(os.Stderr, "lo-convert: unknown command %q\n", rest[0])
		usage(fs)
		return exitUsage
	}
}

func defaultEndpoint() string {
	if env := os.Getenv("LO_ENDPOINT"); env != "" {
		return env
	}
	return "127.0.0.1:2002"
}

func usage(fs *flag.FlagSet) {
	fmt.Fprintln(os.Stderr, `usage: lo-convert [--endpoint host:port] [--timeout d] [--version] COMMAND

commands:
  convert SRC DST --format F [--filter N] [--read-only] [--password P]
          [--filter-data JSON] [--load-options JSON]
  batch --format F [--outdir D] [--filter-data JSON] [--load-options JSON] FILE...
  filters
  health
  version`)
	fs.PrintDefaults()
}

// failUsage prints a formatted configuration/argument error to stderr and
// returns the usage exit code.
func failUsage(format string, args ...any) int {
	_, _ = fmt.Fprintf(os.Stderr, "lo-convert: "+format+"\n", args...)
	return exitUsage
}

// errorCode extracts the stable Code from a converter error.
func errorCode(err error) string {
	if cerr, ok := errors.AsType[*engine.Error](err); ok {
		return string(cerr.Code)
	}
	return string(engine.CodeInternal)
}
