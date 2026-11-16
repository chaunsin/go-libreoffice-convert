// Copyright (c) 2026 chaunsin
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
// information and exits. Exit codes: 0 success (or --help), 1 argument/
// configuration error, 2 conversion failure, 3 partial batch failure.
// SIGINT/SIGTERM cancel the run so staging files and remote documents are
// cleaned up before exit.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
	"github.com/chaunsin/go-libreoffice-convert/transport"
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
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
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

	// SIGINT/SIGTERM cancel the root context: in-flight conversions stop and
	// the deferred Converter.Close cleans up staging files and remote
	// documents instead of leaving them behind on a hard exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := func() []loconvert.Option {
		return []loconvert.Option{loconvert.WithConfig(cliConfig(*endpoint, *timeout))}
	}

	switch rest[0] {
	case "convert":
		return cmdConvert(rest[1:], cfg, ctx)
	case "batch":
		return cmdBatch(rest[1:], cfg, ctx)
	case "filters", "capabilities":
		return cmdFilters(rest[1:], cfg, ctx)
	case "health":
		return cmdHealth(rest[1:], cfg, ctx)
	case "version":
		return cmdVersion(rest[1:], *endpoint, ctx)
	default:
		fmt.Fprintf(os.Stderr, "lo-convert: unknown command %q\n", rest[0])
		usage(fs)
		return exitUsage
	}
}

// cliConfig targets an already-running LibreOffice through the public SDK
// (FR-11: the CLI never starts one). Remote mode requires an explicit
// transport; TCPTransport is the operator's explicit trust decision for the
// configured endpoint (loopback by default), never a silent plaintext
// fallback.
func cliConfig(endpoint string, timeout time.Duration) loconvert.Config {
	return loconvert.Config{
		Mode: loconvert.ModeRemote,
		Remote: loconvert.RemoteConfig{
			Endpoints: []loconvert.Endpoint{{ID: "cli", Address: endpoint}},
			Transport: transport.NewTCP(),
		},
		Timeout: loconvert.TimeoutConfig{TaskTimeout: timeout},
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
  convert SRC DST --format F [--filter N] [--read-only] [--password P | --password-file F]
          [--filter-data JSON] [--load-options JSON]
  batch --format F [--outdir D] [--filter-data JSON] [--load-options JSON] FILE...
  filters
  health
  version

convert passwords: --password-file F reads the first line of F ('-' for
stdin); LO_PASSWORD is the environment fallback. Prefer these over --password,
which is visible in the process list and shell history.

--read-only defaults to true (the safe load mode); the SDK Request zero value
is false. Pass --read-only=false to load editable.`)
	fs.PrintDefaults()
}

// failUsage prints a formatted configuration/argument error to stderr and
// returns the usage exit code.
func failUsage(format string, args ...any) int {
	_, _ = fmt.Fprintf(os.Stderr, "lo-convert: "+format+"\n", args...)
	return exitUsage
}

// errorCode extracts the stable public SDK code from a conversion error. The
// CLI reports the same 20-code vocabulary the SDK documents, never internal
// engine codes.
func errorCode(err error) string {
	if cerr, ok := errors.AsType[*loconvert.Error](err); ok {
		return string(cerr.Code)
	}
	return string(loconvert.ErrExecutionUnknown)
}
