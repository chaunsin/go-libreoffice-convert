// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TestReleaseUntracksAndIsIdempotent verifies M1: Release removes the reference
// from the session and a second Release sends nothing, so the remote refcount is
// never decremented twice.
func TestReleaseUntracksAndIsIdempotent(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	obj, err := s.Context().QueryInterface(context.Background(), XComponentLoader)
	if err != nil {
		t.Fatalf("QueryInterface: %v", err)
	}

	before := trackedCount(s)

	if err := obj.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	if got := trackedCount(s); got != before-1 {
		t.Fatalf("refs = %d after Release, want %d", got, before-1)
	}

	releasesAfterFirst := len(f.released)

	if err := obj.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}

	if len(f.released) != releasesAfterFirst {
		t.Fatalf("second Release sent more URP releases: %+v", f.released)
	}
}

// TestLoadComponentRefsBounded verifies M1 across repeated conversions: the
// bootstrap chain and the document reference are released per task, so a
// long-lived session keeps only its session-lifetime context references.
func TestLoadComponentRefsBounded(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == LoadComponentFromURL {
			return urp.Interface{OID: "doc-1", Type: XComponent}, nil, nil
		}

		return bootstrapHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	const cycles = 5

	for range cycles {
		doc, err := s.LoadComponent(context.Background(), "file:///x.docx", nil)
		if err != nil {
			t.Fatalf("LoadComponent: %v", err)
		}

		if err := doc.Release(); err != nil {
			t.Fatalf("doc Release: %v", err)
		}

		if err := doc.Release(); err != nil {
			t.Fatalf("idempotent doc Release: %v", err)
		}

		if got := trackedCount(s); got != base {
			t.Fatalf("refs = %d after cycle, want %d (leak)", got, base)
		}
	}

	// Each cycle releases four references: intermediate XInterface, service
	// manager, desktop XComponentLoader and the document. The idempotent second
	// doc Release adds nothing.
	if want := cycles * 4; len(f.released) != want {
		t.Fatalf("released %d references after %d cycles, want %d: %+v", len(f.released), cycles, want, f.released)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Close releases only the session-lifetime context references that remain.
	if want := cycles*4 + base; len(f.released) != want {
		t.Fatalf("released %d references after Close, want %d: %+v", len(f.released), want, f.released)
	}
}

func trackedCount(s *Session) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.refs)
}
