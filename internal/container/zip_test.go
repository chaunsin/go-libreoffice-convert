// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestZipWithinLimit(t *testing.T) {
	t.Run("within limits", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, nil)
		if !ZipWithinLimit(f, size) {
			t.Fatal("small central directory rejected")
		}
	})

	t.Run("at the entry bound", func(t *testing.T) {
		f, size := eocdFile(t, ZipMaxEntries, 4096, nil)
		if !ZipWithinLimit(f, size) {
			t.Fatal("central directory at the entry bound rejected")
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		f, size := eocdFile(t, ZipMaxEntries+1, 4096, nil)
		if ZipWithinLimit(f, size) {
			t.Fatal("over-cap entry count accepted")
		}
	})

	t.Run("central directory too large", func(t *testing.T) {
		f, size := eocdFile(t, 100, ZipMaxCentralDirSize+1, nil)
		if ZipWithinLimit(f, size) {
			t.Fatal("over-cap central directory size accepted")
		}
	})

	t.Run("zip64 sentinel skipped", func(t *testing.T) {
		f, size := eocdFile(t, 0xFFFF, 4096, nil)
		if ZipWithinLimit(f, size) {
			t.Fatal("zip64 entry marker accepted")
		}
	})

	t.Run("trailing comment", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, []byte("a zip comment"))
		if !ZipWithinLimit(f, size) {
			t.Fatal("valid EOCD followed by a comment rejected")
		}
	})

	t.Run("too short", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "short.zip")
		if err := os.WriteFile(path, []byte("PK\x05\x06"), 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test
		if err != nil {
			t.Fatalf("open fixture: %v", err)
		}
		defer func() { _ = f.Close() }()

		if ZipWithinLimit(f, 4) {
			t.Fatal("truncated EOCD accepted")
		}
	})

	t.Run("trailing magic with short EOCD", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "short_eocd.zip")

		data := append([]byte("some random prefix padding"), []byte("PK\x05\x06")...)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test
		if err != nil {
			t.Fatalf("open fixture: %v", err)
		}
		defer func() { _ = f.Close() }()

		if ZipWithinLimit(f, int64(len(data))) {
			t.Fatal("trailing EOCD magic with < 22 bytes accepted")
		}
	})

	t.Run("no EOCD magic", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "no_eocd.zip")
		if err := os.WriteFile(path, make([]byte, 32), 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test
		if err != nil {
			t.Fatalf("open fixture: %v", err)
		}
		defer func() { _ = f.Close() }()

		if ZipWithinLimit(f, 32) {
			t.Fatal("archive without an EOCD record accepted")
		}
	})

	t.Run("read error", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, nil)
		if err := f.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}

		if ZipWithinLimit(f, size) {
			t.Fatal("read error reported as a valid EOCD")
		}
	})
}

// eocdFile writes a bare 22-byte end-of-central-directory record (optionally
// followed by a comment) and returns the open file plus its size. A bare EOCD
// is enough to exercise the guard without building a full archive.
func eocdFile(t *testing.T, entries uint16, cdSize uint32, comment []byte) (*os.File, int64) {
	t.Helper()

	rec := make([]byte, 0, 22+len(comment))
	rec = append(rec, "PK\x05\x06"...)
	rec = append(rec, make([]byte, 18)...)
	binary.LittleEndian.PutUint16(rec[10:], entries)
	binary.LittleEndian.PutUint32(rec[12:], cdSize)
	rec = append(rec, comment...)

	path := filepath.Join(t.TempDir(), "eocd.zip")
	if err := os.WriteFile(path, rec, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}

	t.Cleanup(func() { _ = f.Close() })

	return f, int64(len(rec))
}
