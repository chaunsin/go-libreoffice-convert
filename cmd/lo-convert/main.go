// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Command lo-convert drives the go-libreoffice-convert SDK from a shell. By
// default it discovers and manages its own local LibreOffice (standalone mode);
// pass --remote to connect to an already-running headless URP instance instead.
//
// Usage:
//
//	lo-convert [--remote] [-e host:port] [-t d] [-v] [-h] convert SRC DST -f F [-n N]
//	lo-convert [--remote] [-e host:port] [-t d] [-v] [-h] batch -f F [-o D] FILE...
//	lo-convert [--remote] [-e host:port] [-t d] [-h] filters
//	lo-convert [--remote] [-e host:port] [-t d] [-h] health
//	lo-convert [--remote] [-e host:port] [-t d] [-h] serve [--listen IP:port] [--workers N]
//	lo-convert [--remote] [-e host:port] [-t d] [-h] version
//	lo-convert help [command]
//
// Global flags: --remote connects to an already-running LibreOffice instead of
// starting a local one, -e/--endpoint host:port (remote mode only; default
// 127.0.0.1:2002, overridden by LO_ENDPOINT), -t/--timeout duration (default 90s),
// -v/--version prints the build information and exits, -h/--help displays help
// and exits. Exit codes: 0 success
// (or --help), 1 argument/configuration error, 2 conversion failure, 3 partial batch failure, 4 unhealthy.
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

const (
	exitOK       = 0
	exitUsage    = 1
	exitFailed   = 2
	exitPartial  = 3
	exitUnhealth = 4
)

type cmdConverter interface {
	Convert(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error)
	ConvertStream(ctx context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result
	Capabilities(ctx context.Context) (*loconvert.Capabilities, error)
	Runtime(ctx context.Context) (*loconvert.RuntimeInfo, error)
	Close() error
}

var newConverter = func(ctx context.Context, opts ...loconvert.Option) (cmdConverter, error) {
	return loconvert.NewWithContext(ctx, opts...)
}

type globalFlags struct {
	endpoint    string
	timeout     time.Duration
	remote      bool
	showVersion bool
	ssh         transport.SSHConfig
	transfer    bool
}

func newGlobalFlagSet(flags *globalFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("lo-convert", flag.ContinueOnError)
	fs.Usage = usage

	fs.StringVar(&flags.endpoint, "endpoint", defaultEndpoint(), "LibreOffice URP endpoint `host:port`")
	fs.StringVar(&flags.endpoint, "e", defaultEndpoint(), "LibreOffice URP endpoint `host:port` (shorthand)")

	fs.DurationVar(&flags.timeout, "timeout", 90*time.Second, "worker timeout per task")
	fs.DurationVar(&flags.timeout, "t", 90*time.Second, "worker timeout per task (shorthand)")

	fs.BoolVar(&flags.remote, "remote", false, "connect to an already-running LibreOffice endpoint instead of starting a local one")
	fs.StringVar(&flags.ssh.Address, "ssh-address", "", "SSH gateway host:port (remote mode)")
	fs.StringVar(&flags.ssh.User, "ssh-user", "", "SSH user")
	fs.StringVar(&flags.ssh.PrivateKeyPath, "ssh-key", "", "SSH private key file")
	fs.StringVar(&flags.ssh.KnownHostsPath, "ssh-known-hosts", "", "OpenSSH known_hosts file")
	fs.BoolVar(&flags.transfer, "transfer-files", false, "carry local document paths over the SSH-backed UNO session")

	fs.BoolVar(&flags.showVersion, "version", false, "print build version, build time and commit hash, then exit")
	fs.BoolVar(&flags.showVersion, "v", false, "print build version, build time and commit hash, then exit (shorthand)")

	return fs
}

func usage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert [global flags] <command> [command flags]

Global Flags:
      --remote               connect to an already-running LibreOffice instead of starting a local one
      --ssh-address host:port  SSH gateway in remote mode, with --ssh-user, --ssh-key and --ssh-known-hosts
      --transfer-files       carry the document and export over SSH without a shared mount
  -e, --endpoint host:port   LibreOffice URP endpoint (remote mode only; default "127.0.0.1:2002", env LO_ENDPOINT)
  -t, --timeout  duration    worker timeout per task (default 1m30s)
  -v, --version              print build version, build time and commit hash, then exit
  -h, --help                 help for lo-convert

Commands:
  convert  SRC DST --format F [flags]   convert a single document
  batch    --format F [flags] FILE...   batch convert multiple documents
  filters                               list available import/export filters
  health                                check LibreOffice endpoint health
  serve    [--listen IP:port]           serve conversion, health and metrics over HTTP
           [--workers N]                local LibreOffice processes (standalone only, default 1)
  preview  SOURCE PREVIEW.pdf           export the first page as PDF
  extract  SOURCE                      extract document sections as JSON
  version                               print version and runtime info
  help     [command]                    display help for a command

Convert Flags:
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

Batch Flags:
  -f, --format F             target format (e.g. pdf)
  -n, --filter N             explicit internal filter name
  -o, --outdir D             output directory (default: each file's own directory)
  -r, --read-only            load sources read-only (default true; pass -r=false or --read-only=false to disable)
      --passwords P          comma-separated passwords, one per FILE
  -P, --password-file F      file with one password per line, in FILE order (mode 0600 required; '-' for stdin)
      --filter-data JSON     per-filter export options applied to every FILE
      --load-options JSON    MediaDescriptor load properties applied to every FILE
      --store-options JSON   MediaDescriptor store properties applied to every FILE
      --interaction-policy P interaction policy: observe|abort|password (default password)
      --interaction-log F    write de-identified interaction events to F (only with --interaction-policy=observe)
  -h, --help                 help for batch

Notes:
  By default the CLI discovers and starts a local LibreOffice (standalone mode).
  Pass --remote to connect to an already-running instance: -e/--endpoint (or
  LO_ENDPOINT) then selects its URP address; those settings are ignored otherwise.

  Passwords: for convert, -P/--password-file reads the first line of F ('-' for stdin)
  with LO_PASSWORD as the environment fallback; prefer these over -p/--password, which
  is visible in the process list and shell history. For batch, -P/--password-file reads
  one password per line in FILE order, or use --passwords. F must be mode 0600
  (group/other bits rejected; '-' is exempt).

  -r/--read-only defaults to true (the safe load mode, matching the SDK default).
  Because it is a boolean flag, use -r=false or --read-only=false to load editable.

Exit Codes: 0 success, 1 usage error, 2 conversion failure, 3 partial batch failure, 4 unhealthy (health only).
  All conversion failures exit 2; stderr shows the public code for scripting:
  WRONG_PASSWORD (rejected password) vs DOCUMENT_LOAD_FAILED (encrypted/corrupt/unreadable).
`)
}

// cliConfig builds the CLI's SDK config. By default the CLI discovers and
// manages its own local LibreOffice (standalone mode); --remote switches to a
// separately deployed instance on the configured endpoint. Remote mode requires
// an explicit transport; TCPTransport is the operator's explicit trust decision
// for that endpoint (loopback by default), never a silent plaintext fallback.
func cliConfig(endpoint string, timeout time.Duration, remote bool) loconvert.Config {
	cfg := loconvert.Config{
		Mode:    loconvert.ModeStandalone,
		Timeout: loconvert.TimeoutConfig{TaskTimeout: timeout},
	}
	if remote {
		cfg.Mode = loconvert.ModeRemote
		cfg.Remote = loconvert.RemoteConfig{
			Endpoints: []loconvert.Endpoint{{ID: "cli", Address: endpoint}},
			Transport: transport.NewTCP(),
		}
	}
	return cfg
}

func defaultEndpoint() string {
	if env := os.Getenv("LO_ENDPOINT"); env != "" {
		return env
	}
	return "127.0.0.1:2002"
}

// defaultCtx bounds the CLI process with a generous cancelable context so a
// stuck task cannot hang the shell forever; the per-task timeouts still apply.
// ctx carries SIGINT/SIGTERM cancellation. Callers must defer cancel.
func defaultCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Hour)
}

// failUsage prints a formatted configuration/argument error to stderr and
// returns the usage exit code.
func failUsage(format string, args ...any) int {
	_, _ = fmt.Fprintf(os.Stderr, "lo-convert: "+format+"\n", args...)
	return exitUsage
}

// errorCode extracts the stable public SDK code from a conversion error. The
// CLI reports the public SDK ErrorCode vocabulary, never internal engine codes.
func errorCode(err error) string {
	if cerr, ok := errors.AsType[*loconvert.Error](err); ok {
		return string(cerr.Code)
	}
	return string(loconvert.ErrInternal)
}

// parseNoArgCommand parses flags for a subcommand that accepts no positional
// arguments, returning the exit code and whether execution should proceed.
func parseNoArgCommand(name string, args []string, usageFn func()) (int, bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = usageFn

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK, false
		}
		return exitUsage, false
	}

	if len(fs.Args()) > 0 {
		return failUsage("%s accepts no arguments, got %q", name, fs.Args()[0]), false
	}
	return exitOK, true
}

// helpUsage renders the structured help for the help subcommand.
func helpUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert help [command]

Flags:
  -h, --help                 help for help

Display help for a command.
`)
}

// cmdHelp implements `help [command]`.
func cmdHelp(args []string) int {
	if len(args) == 0 {
		usage()
		return exitOK
	}

	switch args[0] {
	case "convert":
		convertUsage()
		return exitOK
	case "batch":
		batchUsage()
		return exitOK
	case "filters", "capabilities":
		filtersUsage()
		return exitOK
	case "health":
		healthUsage()
		return exitOK
	case "serve":
		serveUsage()
		return exitOK
	case "preview", "extract":
		contentUsage(args[0])
		return exitOK
	case "version":
		versionUsage()
		return exitOK
	case "help", "-h", "--help":
		helpUsage()
		return exitOK
	default:
		fmt.Fprintf(os.Stderr, "lo-convert: unknown command %q\n", args[0])
		usage()
		return exitUsage
	}
}

func run(args []string) int {
	var (
		flags globalFlags
		fs    = newGlobalFlagSet(&flags)
	)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	// --version / -v must work without a COMMAND or a running LibreOffice.
	if flags.showVersion {
		_, _ = fmt.Fprintln(os.Stdout, buildInfo())
		return exitOK
	}

	rest := fs.Args()
	if len(rest) == 0 {
		usage()
		return exitUsage
	}

	// SIGINT/SIGTERM cancel the root context: in-flight conversions stop and
	// the deferred Converter.Close cleans up staging files and remote
	// documents instead of leaving them behind on a hard exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	settings := cliConfig(flags.endpoint, flags.timeout, flags.remote)
	if flags.ssh.Address != "" {
		if !flags.remote {
			fmt.Fprintln(os.Stderr, "lo-convert: --ssh-address requires --remote")
			return exitUsage
		}

		settings.Remote.SSH = flags.ssh
		settings.Remote.Transport = nil
	} else if flags.transfer || flags.ssh.User != "" || flags.ssh.PrivateKeyPath != "" || flags.ssh.KnownHostsPath != "" {
		fmt.Fprintln(os.Stderr, "lo-convert: SSH options and file transfer require --ssh-address")
		return exitUsage
	}

	settings.Remote.TransferFiles = flags.transfer
	cfg := func() []loconvert.Option {
		return []loconvert.Option{loconvert.WithConfig(settings)}
	}

	switch rest[0] {
	case "convert":
		return cmdConvert(ctx, rest[1:], cfg)
	case "batch":
		return cmdBatch(ctx, rest[1:], cfg)
	case "filters", "capabilities":
		return cmdFilters(ctx, rest[1:], cfg)
	case "health":
		return cmdHealth(ctx, rest[1:], cfg)
	case "serve":
		return cmdServe(ctx, rest[1:], &settings)
	case "preview", "extract":
		return cmdContent(ctx, rest[0], rest[1:], cfg)
	case "version":
		return cmdVersion(ctx, rest[1:], cfg, flags.timeout)
	case "help":
		return cmdHelp(rest[1:])
	default:
		fmt.Fprintf(os.Stderr, "lo-convert: unknown command %q\n", rest[0])
		usage()
		return exitUsage
	}
}

func main() {
	os.Exit(run(os.Args[1:]))
}
