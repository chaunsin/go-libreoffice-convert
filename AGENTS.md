# Repository Guidelines

## Project Structure & Module Organization

This Go module implements the v1.0 SDK/CLI (`urp` → `uno` → `pool` → `converter` → `cmd/lo-convert`). `go.mod` declares `github.com/chaunsin/go-libreoffice-convert` with zero third-party dependencies; `README.md` is the entry point and `docs/` holds the PRD, SPEC, SDK/deployment/protocol guides and verification reports. Read `docs/prd/prd-001-go-libreoffice-uno-urp-converter.md` for scope, `prd-001-fr-ac.md` for requirements and acceptance criteria, and `prd-001-appendix.md` for decisions and references, all under `docs/prd/`.

Follow the planned `converter` → `pool` → `uno` → `urp` layering, with the CLI in `cmd/lo-convert/`. Place tests beside implementation files and fixtures in package-local `testdata/` directories. `examples/` holds one runnable multi-scenario program (`go run ./examples <scene>`) that demonstrates the public SDK without starting LibreOffice; keep its scenario table in `examples/README.md` and `examples/main_test.go` in sync.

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

## Build, Test, and Development Commands

Use Go 1.26+ while preserving Go 1.26 compatibility, and golangci-lint v2. Validate configuration; package checks apply once source exists:

- `golangci-lint config verify --config .golangci.yaml` — validate configuration.
- `CGO_ENABLED=0 go build ./...` — verify the pure-Go build.
- `go test ./...` — run tests.
- `go test -race ./...` — detect data races; use a race-supported toolchain with cgo enabled.
- `golangci-lint run --config .golangci.yaml ./...` — check code quality, including tests.
- `golangci-lint fmt --config .golangci.yaml` — apply configured formatting.
- `make check` — the full pre-commit gate (lint-config/build/vet/test/race/lint).
- `make cross` — six-platform `CGO_ENABLED=0` builds plus the AC-012 static checks (`scripts/check-purego.sh`); `make purego` runs the static checks only.
- `make build-cli` — local CLI binary with version / build time / commit hash injected via ldflags (`VERSION=vX.Y.Z` overrides the version).

CI (`.github/workflows/ci.yml`) runs the same gate on Go 1.26 and stable, the cross-compile job and a LibreOffice version matrix (26.8.x gate + 26.2.x observational). `release.yml` builds versioned CLI binaries on `v*` tags.

## Coding Style & Naming Conventions

Follow Effective Go and Go Code Review Comments. Use tabs and follow `.golangci.yaml` for linting and formatting (`gci`, `gofumpt`, `goimports`, `golines`, `swaggo`). Use lowercase package names, exported `MixedCaps` identifiers, and descriptive filenames such as `handshake.go`. Keep v1.0 free of third-party dependencies, including test libraries. Preserve error chains using `%w`, `errors.Is`, and `errors.As`; use `log/slog` for logging. Keep UNO references out of public APIs.

## Testing Guidelines

Use standard-library `testing`, `*_test.go` files, and `TestXxx` functions. Unit tests must work without LibreOffice; document runtime prerequisites for integration tests. Verify URP against official reference vectors or real LibreOffice, beyond encoder/decoder round trips. Cover cancellation, cleanup, reconnection, and concurrency. No numeric coverage threshold is defined; map tests to relevant FR/AC identifiers and record unverified scenarios.

## Commit & Pull Request Guidelines

History contains only `Initial commit`, so no established message convention exists. Use concise, imperative subjects, such as `Add URP handshake vectors`. Keep commits focused. Pass configured quality checks before submitting changes. PRs should describe behavior, link related issues and FR/AC identifiers, report validation results and tested LibreOffice versions, and update affected documentation and limitations.

## Architecture & Runtime Constraints

Pass the documented M0 protocol feasibility gate before implementing conversion APIs. SDK and CLI conversion must use UNO/URP without spawning LibreOffice or language bridges. Deploy LibreOffice separately on the same host with shared filesystem access and loopback endpoints. Keep `references/`, `.env`, and generated artifacts out of commits.
