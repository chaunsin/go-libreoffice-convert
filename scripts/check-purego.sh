#!/bin/sh
# Copyright (c) 2024-2026 chaunsin
# SPDX-License-Identifier: Apache-2.0
# Pure-Go gate: cgo-free builds, cross compilation, third-party deps limited
# to golang.org/x/crypto, and no LibreOffice process spawning in the conversion
# path (the Standalone runtime is the sole exception).
# Usage: sh scripts/check-purego.sh [--check-only]
set -eu

GO="${GO:-go}"
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

CHECK_ONLY=0
if [ "${1:-}" = "--check-only" ]; then
	CHECK_ONLY=1
fi

say() { printf '== %s\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1" >&2; exit 1; }

say "0. environment"
printf '   go=%s  host=%s/%s\n' "$("$GO" version)" "$("$GO" env GOOS)" "$("$GO" env GOARCH)"
printf '   module=%s\n' "$("$GO" list -m)"

if [ "$CHECK_ONLY" -eq 0 ]; then
	say "1. CGO_ENABLED=0 go build ./..."
	CGO_ENABLED=0 "$GO" build ./... || fail "native pure-Go build"

	say "2. CGO_ENABLED=0 cross compilation (6 platforms + CLI binaries)"
	OUT="${PUREGO_OUT:-$ROOT/dist/purego}"
	mkdir -p "$OUT"

	for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
		os=${target%/*}
		arch=${target#*/}
		ext=""
		if [ "$os" = "windows" ]; then ext=".exe"; fi

		printf '   -- %s/%s\n' "$os" "$arch"
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$GO" build ./... ||
			fail "cross build ./... for $target"
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$GO" build \
			-o "$OUT/lo-convert-$os-$arch$ext" ./cmd/lo-convert ||
			fail "cross build CLI for $target"
	done

	printf '   binaries in %s\n' "$OUT"
fi

say "3. no cgo source files"
CGO_FILES=$(CGO_ENABLED=0 "$GO" list -f '{{if .CgoFiles}}{{.ImportPath}} {{.CgoFiles}}{{end}}' ./...)
if [ -n "$CGO_FILES" ]; then
	fail "packages with CgoFiles: $CGO_FILES"
fi
printf '   ok (0 packages with CgoFiles)\n'

say "4. no cgo runtime dependency"
DEPS=$(CGO_ENABLED=0 "$GO" list -deps ./...)
if printf '%s\n' "$DEPS" | grep -qx 'C'; then
	fail "pseudo-package C present in dependency graph"
fi
if printf '%s\n' "$DEPS" | grep -qx 'runtime/cgo'; then
	fail "runtime/cgo present in dependency graph"
fi
printf '   ok (%s packages, no C / runtime/cgo)\n' "$(printf '%s\n' "$DEPS" | wc -l | tr -d ' ')"

say "5. third-party deps limited to golang.org/x/crypto"
# The design permits exactly one direct dependency, golang.org/x/crypto (SSH
# transport, pure Go). Its indirect golang.org/x/sys is also allowed. x/crypto's
# go.mod lists further transitive modules (x/net, x/term, x/text) that are NOT
# compiled into the SDK, so the authoritative check is the built package graph,
# not `go list -m all`. CGO freedom is still enforced by steps 3/4.
MAIN=$("$GO" list -m)
DIRECT=$(CGO_ENABLED=0 "$GO" list -m -f '{{if and (not .Indirect) (not .Main)}}{{.Path}}{{end}}' all)
if [ "$DIRECT" != "golang.org/x/crypto" ]; then
	fail "direct third-party modules must be exactly golang.org/x/crypto, got: ${DIRECT:-<none>}"
fi
DEPS=$(CGO_ENABLED=0 "$GO" list -deps ./...)
FOREIGN=$(printf '%s\n' "$DEPS" |
	awk -F/ -v main="$MAIN" '$1 ~ /\./ && $0 != main && index($0, main "/") != 1 {print}' |
	grep -vE '^golang\.org/x/(crypto|sys)(/|$)' || true)
if [ -n "$FOREIGN" ]; then
	fail "compiled packages outside golang.org/x/crypto|sys: $FOREIGN"
fi
printf '   ok (direct=%s; only x/crypto/x/sys packages compiled)\n' "$DIRECT"

say "6. conversion path never spawns LibreOffice (Standalone runtime excepted)"
# The Standalone runtime (internal/runtime/standalone) and executable discovery
# / process signaling (internal/platform) legitimately manage LO processes per
# design.md. Every other production package must not spawn processes or load
# language bridges. Integration test fixtures (spawnLO in *_test.go) are excluded.
HITS=$(find . -path ./references -prune -o -path ./.git -prune -o \
	-path ./internal/runtime/standalone -prune -o -path ./internal/platform -prune -o \
	-name '*.go' ! -name '*_test.go' -print |
	xargs grep -nE '"os/exec"|exec\.Command|plugin\.Open|syscall\.LoadLibrary' || true)
if [ -n "$HITS" ]; then
	printf '%s\n' "$HITS" >&2
	fail "conversion path contains process/dynamic-library spawning"
fi
# No production code path may shell out to the forbidden command-line converter.
CONVERT_TO=$(find . -path ./references -prune -o -path ./.git -prune -o \
	-name '*.go' ! -name '*_test.go' -print |
	xargs grep -nE '\-\-convert-to' || true)
if [ -n "$CONVERT_TO" ]; then
	printf '%s\n' "$CONVERT_TO" >&2
	fail "production code uses soffice --convert-to (forbidden by design.md)"
fi
printf '   ok (only the Standalone runtime manages processes; no --convert-to anywhere)\n'

say "7. URP over standard-library net (manual contract)"
printf '   urp/conn.go uses net.Dial; no language bridge or local SDK library\n'

if [ "$CHECK_ONLY" -eq 1 ]; then
	say "PASS (static checks only; use without --check-only for cross builds)"
else
	say "PASS (pure Go, cgo-free, cross-platform, x/crypto-only deps)"
fi
