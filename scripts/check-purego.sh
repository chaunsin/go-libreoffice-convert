#!/bin/sh
# AC-012 pure-Go gate: cgo-free builds, cross compilation, zero third-party
# dependencies and no LibreOffice process spawning in production code.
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

say "5. zero third-party dependencies"
if grep -qE '^[[:space:]]*require' go.mod; then
	fail "go.mod declares a require directive"
fi
if [ -s go.sum ]; then
	fail "go.sum is not empty (third-party checksums present)"
fi
MODULES=$("$GO" list -m all)
COUNT=$(printf '%s\n' "$MODULES" | wc -l | tr -d ' ')
if [ "$COUNT" -ne 1 ]; then
	fail "go list -m all returned $COUNT modules, want 1"
fi
printf '   ok (%s)\n' "$MODULES"

say "6. production code never spawns LibreOffice"
# Integration test fixtures (spawnLO in *_test.go) are test-only and excluded.
HITS=$(find . -path ./references -prune -o -path ./.git -prune -o \
	-name '*.go' ! -name '*_test.go' -print |
	xargs grep -nE '"os/exec"|exec\.Command|plugin\.Open|syscall\.LoadLibrary' || true)
if [ -n "$HITS" ]; then
	printf '%s\n' "$HITS" >&2
	fail "production code contains process/dynamic-library spawning"
fi
printf '   ok (no os/exec, exec.Command, plugin.Open or syscall.LoadLibrary)\n'

say "7. URP over standard-library net (manual contract)"
printf '   urp/conn.go uses net.Dial; no language bridge or local SDK library\n'

if [ "$CHECK_ONLY" -eq 1 ]; then
	say "PASS (static checks only; use without --check-only for cross builds)"
else
	say "PASS (AC-012: pure Go, cgo-free, cross-platform, no third-party deps)"
fi
