# go-libreoffice-convert

**English** | [简体中文](README.zh-CN.md)

[![GoDoc](https://godoc.org/github.com/chaunsin/go-libreoffice-convert?status.svg)](https://godoc.org/github.com/chaunsin/go-libreoffice-convert) [![Release](https://img.shields.io/github/v/release/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/releases) [![ci](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml/badge.svg)](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml) [![coverage](https://codecov.io/gh/chaunsin/go-libreoffice-convert/branch/master/graph/badge.svg)](https://codecov.io/gh/chaunsin/go-libreoffice-convert) [![Go Version](https://img.shields.io/github/go-mod/go-version/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/go.mod) [![License](https://img.shields.io/github/license/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/LICENSE)

A pure-Go SDK and CLI for converting documents with LibreOffice. It talks directly to a running LibreOffice instance over its native **UNO/URP** binary protocol, instead of launching a fresh `soffice --convert-to` process for every file. There's no per-conversion startup overhead, and you don't need CGO, a Python-UNO bridge, or Java.

Turning Word, Excel, and PowerPoint files into PDF is the most common job, but it's far from the only one. Older `.doc` files, OpenDocument (`.odt`), RTF, and web pages load too. PDF isn't the only output either: you can convert between Office formats (like turning `.doc` into `.docx`), or export to HTML, EPUB e-books, plain text, or images. There's no hardcoded list of supported formats here. On connect, the SDK asks LibreOffice which Filters it has (typically 250+ per instance) and matches them at runtime. Set `OutputFormat` to a file extension, or pass `FilterName` when you need a specific filter.

## Features

- **Two ways to run**
  - **Standalone (default)**: The SDK finds LibreOffice on your machine, starts a headless instance with its own profile directory and loopback port, and shuts it down when you call `Close`.
  - **Remote**: Connect to a LibreOffice instance you're already running, over TCP, a local `pipe://` named pipe, or an SSH tunnel. On cross-host setups without shared folders, files can travel through the tunnel too.
- **Pure Go, zero CGO**: Compiles with `CGO_ENABLED=0` on Linux, macOS, and Windows (amd64 and arm64). The only direct dependency is `golang.org/x/crypto`, used for SSH tunnels.
- **Runtime capability detection**: Asks LibreOffice which Filters and document types it supports at connect time, instead of guessing from version numbers.
- **Built to stay running**: Worker connection pool, health checks, automatic reconnects, layered timeouts, output validation, and stream backpressure.
- **Fits how you write code**: Convert single files, run batches in parallel, or stream bytes with `io.Reader`/`io.Writer`, Go channels, or iterators. Handles document passwords and PDF export options like page ranges and image quality.

## Requirements

| Item | Requirement |
| --- | --- |
| Go | 1.26 or later |
| LibreOffice | Tested in regression suites on 26.8.x and 26.2.x; see [Compatibility](docs/compatibility.md) for measured numbers |
| Platforms | Linux, macOS, Windows (amd64 / arm64) |
| External dependencies | Pure Go (`CGO_ENABLED=0`); no runtime C library or external interpreter needed |
| License | Apache-2.0 |

## Installation

### As a Go library

```sh
go get github.com/chaunsin/go-libreoffice-convert
```

### Install the CLI

```sh
go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest
```

You can also build or install from source. These commands print the version, branch, commit, and build time first:

```sh
make build-cli   # builds dist/bin/loctl
make install     # installs into GOBIN or GOPATH/bin
make buildinfo   # prints only the build info that would be injected
```

`make build-cli` and `make install` embed the version, commit and build time shown before compilation. Run `loctl -v`, `loctl --version` or `loctl version` to see those values along with the Go version and target OS/architecture. All three work without starting or connecting to LibreOffice. Scripts can read the version from the `version` field below the title.

- **Version**: an exact git tag on HEAD if there is one, otherwise the current branch name, otherwise `dev`. Pass `BUILD_VERSION=vX.Y.Z` (as an env var or Make argument) to set it yourself.
- **Commit**: the 7-character short hash, with `-dirty` appended if the working tree has uncommitted changes or untracked files (`unknown` outside a git repo).
- **Build time**: when the build ran, in local time.

If you skip the Makefile and run `go build` or `go install ...@version` directly without ldflags, the binary reads module or VCS version and commit info from Go's build info instead (falling back to `dev` / `unknown` when that's missing).

## Quick Start

Standalone is the default, so you don't have to start LibreOffice yourself. As long as LibreOffice is installed on the machine, the SDK starts a headless instance for you and cleans it up when you close the client. If it's installed somewhere non-standard, point `LO_EXECUTABLE` to the `soffice` executable path. When `StandaloneConfig.Executable` is empty, discovery tries in order: `LO_EXECUTABLE` → `SOFFICE` (fallback environment variable, used if unset or not pointing to a runnable `soffice` in `LO_EXECUTABLE`) → `soffice` on `PATH` → OS default install directories. Both environment variables apply to Standalone mode only; an explicit `StandaloneConfig.Executable` takes precedence over them and fails immediately if invalid.

```go
package main

import (
	"context"
	"log"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func main() {
	// Standalone is the default mode
	client, err := loconvert.New()
	if err != nil {
		log.Fatalf("failed to initialize client: %v", err)
	}
	defer func() { _ = client.Close() }()

	res, err := client.Convert(context.Background(), &loconvert.Request{
		InputPath:  "input.docx",
		OutputPath: "output.pdf", // OutputFormat inferred from the .pdf extension when omitted
	})
	if err != nil {
		log.Fatalf("conversion failed: %v", err)
	}

	log.Printf("converted: %s (%d bytes)", res.OutputPath, res.Size)
}
```

Put an `input.docx` in the current directory before running it, or change the path to a file of your own.

The target format is chosen in the order `FilterName` > `OutputFormat` > `OutputPath` file extension: when `OutputPath` has an extension (such as `.pdf`, `.docx`, or `.xlsx`), `OutputFormat` can be omitted. If both are given they must agree after normalization (otherwise conversion fails with `ErrInvalidConfig`). When `OutputPath` has no file extension, or with `DestinationWriter` stream output, provide at least one of `OutputFormat` or `FilterName`.

Already have a LibreOffice instance running and want to connect to it instead of letting the SDK manage a process? Use **Remote** mode and start a headless instance like this:

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/loctl-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

For port security, dedicated user profiles, and production setup conventions, see the [Deployment Contract](docs/deployment.md).

## Command-line tool: loctl

`loctl` ships from the same repo as the SDK and defaults to Standalone mode too. Add `--remote --endpoint host:port` to connect to an existing instance.

```sh
# Convert a single file (--format optional when DST has a file extension)
loctl convert input.docx output.pdf

# Convert using an existing instance
loctl --remote --endpoint 127.0.0.1:2002 --timeout 90s convert --format pdf input.docx output.pdf

# Batch conversion
loctl batch --format pdf --outdir ./out a.docx b.xlsx c.pptx

# Convert an encrypted document
loctl convert --format pdf --password 'secret' encrypted.docx out.pdf

# Batch conversion with a per-file password (an empty entry means no password)
loctl batch --format pdf --passwords 'pass1,,pass3' a.odt plain.docx b.docx

# List formats and Filters supported by the instance (default aligned table; summary goes to stderr)
loctl filters
# Filter Writer export filters (or use long flags --service writer --export)
loctl filters -s writer -E
# Save pure JSON or CSV to a file (format is chosen by -o, not the filename)
loctl filters -o json > filter.json
loctl filters -o csv > filters.csv

# Check instance connectivity and health
loctl --remote --endpoint 127.0.0.1:2002 health

# Export first-page PDF, extract text, start a local HTTP conversion server
loctl preview input.docx preview.pdf
loctl extract input.xlsx
loctl serve --listen 127.0.0.1:8080 --workers 2

# Show the CLI build information
loctl -v
```

A few things worth knowing:

- Global flags (`--remote`, `--endpoint`, `--timeout`, SSH flags, etc.) go **before** the subcommand. Run `loctl help <command>` to see all flags for a subcommand.
- `--endpoint` takes `host:port` or `pipe://NAME`. It only applies with `--remote` (ignored in standalone mode), defaults to `127.0.0.1:2002` and can be overridden with `LO_ENDPOINT`. `--timeout` defaults to `90s`.
- For SSH, pass these together: `--remote --ssh-address HOST:22 --ssh-user USER --ssh-key FILE --ssh-known-hosts FILE`. Add `--transfer-files` when the two hosts don't share a filesystem.
- Try not to put passwords directly on the command line, where they end up in shell history and process lists. Use `-P`/`--password-file` (the file must be `0600`): `convert` reads its first line (falling back to `LO_PASSWORD` if you pass no password flag or file), `batch` reads one password per line in file order, and `-` reads from stdin. Passwords go only to the LibreOffice process that decrypts the file (local, or remote over `--remote`/SSH) — never to disk or logs.
- `serve` listens on loopback only and caps each request's input and output at 64 MiB each. `--workers` sets the number of local LibreOffice processes in standalone mode (default 1); passing it explicitly with `--remote` fails with exit code 1.

Exit codes:

| Exit code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Bad flags or configuration |
| 2 | Conversion or output failed (for `batch`: all files failed or stream interrupted) |
| 3 | Only some files in a `batch` failed (partial failure) |
| 4 | Health check unhealthy (`health` subcommand only) |

## Advanced Usage

- **Encrypted documents**: Put the password in `Request.Password`. Decryption happens inside LibreOffice; nothing is written to disk, and passwords never show up in logs or error messages.
- **Export options**: Pass filter-level settings (like PDF page ranges or image compression quality) through `Request.FilterData`. There's a typed `PDFExportOptions` helper to build them:

  ```go
  filterData := loconvert.PDFExportOptions{
      Quality: loconvert.Ptr(int32(90)),
  }.FilterData()
  ```

  For lower-level control, `Request.LoadOptions` and `Request.StoreOptions` pass load and save properties directly.
- **Errors**: All errors are wrapped as `*loconvert.Error` with the full cause chain intact, so you can match on error codes with `errors.Is`:

  ```go
  if errors.Is(err, &loconvert.Error{Code: loconvert.ErrDocumentLoad}) { ... }
  ```
- **Batch and streaming**: `ConvertBatch` runs a batch of requests in parallel. `ConvertStream` takes a `<-chan *Request` and gives back a `<-chan *Result` in submission order (buffering at most `MaxWorkers + Prefetch` items at a time). `ConvertIter` gives you an `iter.Seq2` you can use in a `for ... range` loop. For byte streams, use `Request.SourceReader` and `Request.DestinationWriter`.

You'll find more runnable examples in [examples/](examples/README.md) — 15 scenarios covering streaming pipelines, per-file passwords in batches, interaction handlers, capability discovery, metrics, and Worker tuning. (Every scenario except `standalone` expects a headless instance already running, started as shown above.)

```sh
go run ./examples scenes    # list all scenarios
go run ./examples basic     # run a basic conversion
```

## Things to Know

- **File visibility**: When converting by file path, the LibreOffice process itself needs access to the source file, the staging directory, and the output directory. For cross-host Remote setups, either map shared folders with `Remote.SharedPaths` or turn on `Remote.TransferFiles` to send files over the SSH tunnel.
- **Encrypted or broken files**: A wrong password or corrupted file returns a load error right away — no pop-up dialog hanging the process. If you want to handle prompts in code (like supplying a password from a callback), set an `InteractionHandler`. Without one, default headless behavior applies.
- **Retries**: `Config.Retry.MaxAttempts` is `0` by default (no retries). If you enable it, a task is retried on an idle Worker only when a path-based task hits a confirmed connection drop before its first dispatch, and all attempts share the same deadline. When you get `TaskUnknown`, check the target file's state before retrying.
- **Windows**: Standalone child processes run inside a Job Object. On close, the SDK asks LibreOffice to shut down over UNO first and reclaims its own process tree if that times out. After flushing exported data to disk, the target file is replaced on the same volume.
- **Remote over SSH**: Connecting through an SSH tunnel is tested in CI against a real `sshd` and LibreOffice (normal conversions, host key mismatches, auth failures, and refused forwarding). See [Compatibility](docs/compatibility.md) for details.

## Documentation

| If you want to… | Document |
| --- | --- |
| Read the full SDK API, config options, and error codes | [SDK Development Guide](docs/sdk-guide.md) |
| Run the ready-made example scenarios | [Runnable Examples](examples/README.md) |
| Handle large files, streaming, and memory quotas | [Streaming and Buffering](docs/streaming.md) |
| Deploy remote instances, ports, and directory conventions | [Deployment Contract](docs/deployment.md) |
| Check LibreOffice version and platform compatibility | [Compatibility](docs/compatibility.md) |
| Dig into the architecture and protocol implementation | [System Architecture](docs/architecture.md) · [URP Protocol](docs/protocol.md) · [Technical Design](docs/design.md) |
| Contribute or see how releases are cut | [Contributing Guide](.github/CONTRIBUTING.md) · [Release Process](docs/release.md) |

## Local Development

Run these locally before submitting a change:

```sh
# Install the repository-pinned golangci-lint version
make lint-install

# Full gate: config check, build, golangci-lint, unit tests with race detector, and coverage
make check

# Six-platform CGO_ENABLED=0 cross-compilation
make cross
```

To run integration tests that need a real LibreOffice instance, point `LO_TEST_ENDPOINT` at a dedicated test instance. See [SDK Development Guide · Testing](docs/sdk-guide.md#8-测试) for details.

## License

Released under the [Apache-2.0](LICENSE) license.
