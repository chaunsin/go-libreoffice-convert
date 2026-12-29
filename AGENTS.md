# Repository Guidelines

## Project Structure & Module Organization

This Go module implements the v1.0 SDK/CLI (root `loconvert` → `internal/engine` → `internal/worker` → `internal/uno` → `internal/urp` → `internal/unotype`, plus `transport/`, `internal/platform`, `internal/runtime/{standalone,remote}` and the CLI in `cmd/loctl`). `go.mod` declares `github.com/chaunsin/go-libreoffice-convert`; `README.md` (English, default) and `README.zh-CN.md` (Chinese) are the entry points and must stay in sync, `CLAUDE.md` is a symlink to `AGENTS.md` for agent guidelines, and `docs/` holds the PRD, SPEC, SDK/deployment/protocol guides and verification reports. `docs/design.md` is the v1.0 unified technical design baseline (supersedes PRD H3/D2/A5 where noted in `docs/decisions-and-open-questions.md` D14). Read `docs/prd/prd-001-go-libreoffice-uno-urp-converter.md` for scope, `prd-001-fr-ac.md` for requirements and acceptance criteria, and `prd-001-appendix.md` for decisions and references, all under `docs/prd/`.

Follow the `loconvert` → `internal/engine` → `internal/worker` → `internal/uno` → `internal/urp` → `internal/unotype` layering, with `internal/platform` handling OS-specific process lifecycle and executable discovery, and the CLI in `cmd/loctl/`. The conversion engine, worker pool, platform, UNO type system (`internal/unotype`) and UNO/URP protocol are internal packages; only the root `loconvert` SDK and `transport/` are public. Place tests beside implementation files and fixtures in package-local `testdata/` directories. `examples/` holds one runnable multi-scenario program (`go run ./examples <scene>`) that demonstrates the public SDK without starting LibreOffice; keep its scenario table in `examples/README.md` and `examples/main_test.go` in sync.

## Development Principles

Apply these before architecture design and before writing code; they also guide review.

1. **YAGNI:** Add only what the current requirement needs. Omit speculative features, abstractions and configuration; one sentence explaining the omission is enough.
2. **Clarify uncertainty:** Investigate first, then surface unresolved questions, risks and tradeoffs that need the user's choice. Do not hide them behind an implementation assumption.
3. **Simplicity:** Prefer the smallest clear implementation and the fewest methods/files that respect ownership, layer and framework boundaries. Do not compress code at the expense of readability or merge responsibilities to save a file.
4. **Readability:** Optimize for reading speed, not typing speed. Use explicit names, straightforward control flow and limited nesting.
5. **High cohesion, low coupling:** Keep strongly related behavior together within its owning layer. Minimize dependencies and call depth; avoid shallow forwarding helpers and abstractions that add no domain meaning. A helper used once is appropriate when it clarifies a responsibility or makes the code easier to read and test.
6. **Single responsibility:** A module, class or method owns one responsibility or one cohesive group of responsibilities with a clear boundary.
7. **Reuse before adding:** Search for existing helpers, functions, types, variables, patterns, API contracts and tables before implementing a capability again. Reuse only when its semantics fit.
8. **Standard library first:** Prefer the standard library, then suitable installed dependencies. Do not add a dependency for something a few clear lines can solve.
9. **Delete carefully:** Deletion beats addition; boring beats clever. Check callers, imports, exports, routes, configuration and dynamic usage before removing code. Preserve useful comments about intent, invariants or external constraints; update them when behavior changes.
10. **Fail fast:** Validate at the owning boundary and return or propagate explicit errors with their cause. Never swallow an exception or turn failure into success/empty data. Log exceptions only at cleanup or asynchronous boundaries that cannot propagate them to a caller; retain the existing durable failure/retry state there. Do not log and rethrow at every layer.
11. **Program for maintainers:** Future teammates, agents and maintainers must be able to understand and safely change the code. Before delivery, check the implementation against the root/subtree guides, architecture and relevant quality rules.
12. **Avoid thin wrappers for dependency boundaries:** Do not add a helper whose body is a single standard-library expression (for example `errors.Is(err, platform.ErrNotFound)`) only to keep an `internal/` import out of its caller. Direct dependence on exported values of `internal/` packages is acceptable as long as the public API does not expose internal types; use the standard mechanism at the point of use instead of a forwarding layer. If removing such a wrapper changes a documented architectural constraint, update the architecture document and decision record in the same change.

## Build, Test, and Development Commands

Use Go 1.26+ while preserving Go 1.26 compatibility, and use the golangci-lint version pinned in `.golangci-version`. Validate configuration; package checks apply once source exists:

- `make lint-install` — install the pinned golangci-lint version into the repository root.
- `make lint-version` — print the local golangci-lint version.
- `make lint-check` — verify the local binary matches `.golangci-version`.
- `make lintfix` — run linter with auto-fix enabled (`golangci-lint run --config .golangci.yaml --fix ./...`). Fixes most style and formatting issues automatically.
- `make lint` — check code quality without modifying code (`golangci-lint run --config .golangci.yaml ./...`).
- `make fmt` — apply configured formatting (`golangci-lint fmt --config .golangci.yaml`).
- `make cover` — generate coverage report `coverage.out` and report total statement coverage (the `examples/` demo program is excluded because it needs a live LibreOffice instance).
- `make cover-check` — enforce the minimum statement coverage gate (`MIN_COVERAGE=85.0`, excluding `examples/`) using a temporary coverage profile.
- `golangci-lint config verify --config .golangci.yaml` (or `make lint-config`) — validate configuration.
- `CGO_ENABLED=0 go build ./...` (or `make build`) — verify the pure-Go build.
- `go test -race ./...` (or `make test`) — run unit tests with race detection (no LibreOffice required).
- `make cross` — six-platform `CGO_ENABLED=0` cross-compilation.
- `make check` — the full pre-commit gate (lint-config/build/test/cover-check/lint; `make test` includes race detection).
- `make clean` — clean build, coverage and `dist/` artifacts (CLI binary and GoReleaser snapshot output).
- `make buildinfo` — print the shared local build identity: version (`BUILD_VERSION` = exact git tag on HEAD, else current branch, else `dev`), branch, short commit hash (`COMMIT_HASH` = 7-char SHA with `-dirty` on a modified/untracked worktree, else `unknown`) and build time.
- `make build-cli` — build local CLI binary `$(BUILD_DIR)/loctl` (default `dist/bin/loctl`) with shared `LDFLAGS` injecting `main.Version` / `main.Commit` / `main.BuildTime`; prints `buildinfo` first (`BUILD_VERSION=vX.Y.Z` overrides the version via environment variable or Make argument).
- `make install` — install `loctl` into `GOBIN` / `GOPATH/bin` (`go install`) with the same shared `LDFLAGS` and `buildinfo` output as `build-cli`. Plain `go build` / `go install ...@version` without ldflags falls back to `runtime/debug.ReadBuildInfo()` (`Main.Version` / VCS settings, then `dev` / `unknown`).
- `make release-check` — validate `.goreleaser.yaml` with `goreleaser check`.
- `make release-snapshot` — build local snapshot archives without publishing.

CI (`.github/workflows/ci.yml`) runs the same gate on Go 1.26 and stable, the cross-compile job, a GoReleaser config check (`release-config`, `make release-check`), a LibreOffice version matrix (26.8.x and 26.2.x gates, with 26.2.x kept until LibreOffice 27.2.0 replaces it per A3), `windows-smoke` and `ssh-e2e`. `release.yml` runs GoReleaser on `v*` tags to build the full platform matrix, archive `loctl`/`loctl.exe` with `LICENSE`, generate `SHA256SUMS`, and publish the GitHub Release; `workflow_dispatch` runs a non-publishing dry run on a local tag and uploads the archives as artifacts (see `docs/release.md`).

### Agent Efficiency & Lint Auto-Fix Workflow

When developing, testing, verifying, or preparing code for delivery, follow this streamlined workflow to maximize efficiency:

1. **Focus on feature and test implementation:** Do not spend time pre-reading or analyzing the lengthy `.golangci.yaml` rules before writing code.
2. **Prioritize `make lintfix` first:** Always run `make lintfix` before manual inspection. `golangci-lint` with `--fix` automatically resolves the vast majority of stylistic, formatting, and structural issues.
3. **Analyze remaining errors after auto-fix:** Only inspect and manually fix remaining lint errors/warnings after `make lintfix` has finished its automated repairs.
4. **Validate Code Quality Gates:** Run `make check` (or individual gates `make cover`, `make build`, `make cross`, `make test`, `make lint`) to ensure all quality gates pass cleanly before finishing.

## Code Quality Gates

Every code submission, PR, and delivery must strictly satisfy the following four non-negotiable quality gates:

1. **Overall Test Coverage >= 85%:** Total statement coverage across all packages except the `examples/` demo program (it needs a live LibreOffice instance) must reach at least 85% (enforced by `make cover-check` and `make check`; use `make cover` for a local `coverage.out` report). Tests should cover happy paths, edge cases, error handling, cancellation, cleanup, and concurrency.
2. **Pure Go / Zero CGO:** Code must be 100% pure Go with zero CGO dependencies or bindings. Must pass `CGO_ENABLED=0` builds (`make build` and `make cross`).
3. **0 Lint Errors and 0 Warnings:** Zero lint errors and zero warnings under `golangci-lint run --config .golangci.yaml ./...` (`make lint`). All issues must be completely resolved.
4. **Zero Data Races:** The race-enabled test target (`make test` / `go test -race ./...`) must pass cleanly without any race warnings or deadlocks.

## Coding Style & Naming Conventions

Follow Effective Go and Go Code Review Comments. Use tabs and follow `.golangci.yaml` for linting and formatting (`gci`, `gofumpt`, `goimports`, `golines`, `swaggo`). Use lowercase package names, exported `MixedCaps` identifiers, and descriptive filenames such as `handshake.go`. Keep third-party dependencies strictly minimal: only `golang.org/x/crypto` (SSH transport, with transitive `golang.org/x/sys`) is permitted; no external test libraries or assertion frameworks are allowed (use standard library `testing`). Preserve error chains using `%w`, `errors.Is`, and `errors.As`; use `log/slog` for logging. Keep UNO references out of the root `loconvert` public API; `internal/unotype` holds the protocol-independent UNO type vocabulary, and `internal/uno`/`internal/urp` are internal low-level packages whose callers own protocol semantics. Never invoke external `soffice --convert-to` in any conversion path. Every code-related file (Go sources, shell scripts, `Makefile`, CI workflows and `.golangci.yaml`) must begin with a short two-line license header — `Copyright (c) 2026 chaunsin` followed by `SPDX-License-Identifier: Apache-2.0` (`//` for Go, `#` for hash-comment files) — placed after any shebang and before build tags; the copyright year is the current year and becomes a range (e.g. `2026-2027`) once a file is modified in a later year.

## Testing Guidelines

Use standard-library `testing`, `*_test.go` files, and `TestXxx` functions without third-party test frameworks.

- **Unit Tests:** Must be self-contained and run without LibreOffice installed or running (`go test -race ./...`). Use mock streams, protocol vectors, and in-memory test doubles.
- **Integration Tests:** Document runtime prerequisites for integration tests that interact with live LibreOffice instances. Verify URP against official reference vectors or real LibreOffice, beyond encoder/decoder round trips.
- **Coverage & Robustness:** Overall test coverage must reach at least 85% (`make cover`), excluding the `examples/` demo program. Tests must cover cancellation (`context.Context`), resource cleanup, reconnection, edge cases, and concurrency safety. Map tests to relevant FR/AC identifiers and record unverified scenarios.

## Commit & Pull Request Guidelines

Follow the Conventional Commits specification (e.g. `feat(cli): ...`, `fix(urp): ...`, `test(engine): ...`, `chore: ...`, `docs: ...`, `ci: ...`). Use concise, imperative subjects in commit messages. Keep commits focused on a single logical change. All Code Quality Gates (`make cover`, `make build`, `make cross`, `make lint`, `make test`) must pass cleanly before committing or submitting a PR. Pull requests should describe behavior changes, link related issues and FR/AC identifiers, report validation results and tested LibreOffice versions, and update affected documentation and limitations.

## GitHub Issues & AI Protocol

When creating, updating, or triaging GitHub Issues via GitHub CLI (`gh`) or GitHub MCP tools (`issue_write`), follow the mandatory protocol in [.github/ISSUE_GUIDELINES.md](.github/ISSUE_GUIDELINES.md). All rules, pre-flight deduplication checks, environment collection, template conformance, and formatting standards are centralized there.

## Architecture & Runtime Constraints

The conversion path must use UNO/URP protocol without language bridges and never shell out to `soffice --convert-to`. Per the `docs/design.md` v1.0 baseline (decision D14), the Standalone runtime may discover, start and manage its own LibreOffice processes on loopback endpoints, and the Remote runtime connects to separately deployed LibreOffice through an SSH tunnel; both share the same UNO bridge and conversion engine. Keep `references/`, `.env`, and generated artifacts (such as `dist/`, `coverage.out`, binaries) out of git commits.
