// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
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
