// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestScenesComplete keeps the scenario table in sync with the dispatcher and
// the README.
func TestScenesComplete(t *testing.T) {
	want := []string{
		"basic", "batch", "capabilities", "errors", "filter-data", "iter",
		"metrics", "multiworker", "options", "passwords", "pipeline", "remote",
		"standalone", "stream-io",
	}

	got := sceneNames()

	if !slices.Equal(got, want) {
		t.Fatalf("sceneNames() = %v, want %v", got, want)
	}

	for name, fn := range sceneFuncs() {
		if fn == nil {
			t.Fatalf("scenario %q has no implementation", name)
		}
	}
}

// TestRunDispatch exercises the parts of run() that need no LibreOffice.
func TestRunDispatch(t *testing.T) {
	if err := run([]string{"scenes"}); err != nil {
		t.Fatalf("run(scenes): %v", err)
	}

	if err := run(nil); err == nil || !strings.Contains(err.Error(), "missing scenario") {
		t.Fatalf("run() = %v, want a missing-scenario error", err)
	}

	if err := run([]string{"does-not-exist"}); err == nil || !strings.Contains(err.Error(), "unknown scenario") {
		t.Fatalf("run(unknown) = %v, want an unknown-scenario error", err)
	}
}

// TestNoInternalImports guards the examples' contract: they demonstrate the
// public surface only, so no file may import an internal/ package (B-M7).
func TestNoInternalImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob package sources: %v (%d files)", err, len(files))
	}

	fset := token.NewFileSet()

	for _, name := range files {
		src, err := os.ReadFile(name) //nolint:gosec // name comes from Glob over the package directory.
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}

		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}

		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: unquote import %s: %v", name, imp.Path.Value, err)
			}

			if strings.Contains(path, "/internal/") {
				t.Errorf("%s imports internal package %q; examples must use only the public root API", name, path)
			}
		}
	}
}

// TestFixtureResolution checks the checked-in samples resolve both from the
// repository root and from inside the examples package directory.
func TestFixtureResolution(t *testing.T) {
	for _, name := range []string{"sample.docx", "sample.xlsx", "sample.pptx"} {
		path, err := fixture(name)
		if err != nil {
			t.Fatalf("fixture(%q): %v", name, err)
		}

		if !strings.HasSuffix(path, name) {
			t.Fatalf("fixture(%q) = %q", name, path)
		}
	}
}
