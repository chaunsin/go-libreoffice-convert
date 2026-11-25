// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZipWithinLimit(t *testing.T) {
	t.Run("within limits", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, nil)
		if !zipWithinLimit(f, size) {
			t.Fatal("small central directory rejected")
		}
	})

	t.Run("at the entry bound", func(t *testing.T) {
		f, size := eocdFile(t, zipMaxEntries, 4096, nil)
		if !zipWithinLimit(f, size) {
			t.Fatal("central directory at the entry bound rejected")
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		f, size := eocdFile(t, zipMaxEntries+1, 4096, nil)
		if zipWithinLimit(f, size) {
			t.Fatal("over-cap entry count accepted")
		}
	})

	t.Run("central directory too large", func(t *testing.T) {
		f, size := eocdFile(t, 100, zipMaxCentralDirSize+1, nil)
		if zipWithinLimit(f, size) {
			t.Fatal("over-cap central directory size accepted")
		}
	})

	t.Run("zip64 sentinel skipped", func(t *testing.T) {
		f, size := eocdFile(t, 0xFFFF, 4096, nil)
		if zipWithinLimit(f, size) {
			t.Fatal("zip64 entry marker accepted")
		}
	})

	t.Run("trailing comment", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, []byte("a zip comment"))
		if !zipWithinLimit(f, size) {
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

		if zipWithinLimit(f, 4) {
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

		if zipWithinLimit(f, int64(len(data))) {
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

		if zipWithinLimit(f, 32) {
			t.Fatal("archive without an EOCD record accepted")
		}
	})

	t.Run("read error", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096, nil)
		if err := f.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}

		if zipWithinLimit(f, size) {
			t.Fatal("read error reported as a valid EOCD")
		}
	})
}

func TestOpenBoundedZipRejectsSpoofedEntryCount(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	for i := range zipMaxEntries + 1 {
		w, err := zw.Create(fmt.Sprintf("e-%05d", i))
		if err != nil {
			t.Fatalf("create entry %d: %v", i, err)
		}

		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatalf("write entry %d: %v", i, err)
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	raw := buf.Bytes()
	// Spoof EOCD entry counts to 1 so zipWithinLimit passes, forcing
	// openBoundedZip to catch the real central-directory length via len(r.File).
	eocd := raw[len(raw)-22:]
	if string(eocd[:4]) != "PK\x05\x06" {
		t.Fatalf("unexpected EOCD magic: %x", eocd[:4])
	}

	binary.LittleEndian.PutUint16(eocd[8:], 1)
	binary.LittleEndian.PutUint16(eocd[10:], 1)

	path := filepath.Join(t.TempDir(), "spoofed_count.zip")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	f, err := os.Open(path) //nolint:gosec // path is inside t.TempDir()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = f.Close() }()

	if _, ok := openBoundedZip(f); ok {
		t.Fatal("openBoundedZip accepted archive with len(r.File) > zipMaxEntries")
	}
}

func TestReadBoundedEntryRejectsSpoofedUncompressedSize(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, err := zw.CreateHeader(&zip.FileHeader{
		Name:   "mimetype",
		Method: zip.Deflate,
	})
	if err != nil {
		t.Fatalf("create header: %v", err)
	}

	// Real decompressed payload exceeds maxMIMETypeBytes (256).
	payload := "application/vnd.oasis.opendocument.text" + strings.Repeat(" ", maxMIMETypeBytes)
	if _, writeErr := w.Write([]byte(payload)); writeErr != nil {
		t.Fatalf("write: %v", writeErr)
	}

	if closeErr := zw.Close(); closeErr != nil {
		t.Fatalf("close: %v", closeErr)
	}

	raw := buf.Bytes()
	// Overwrite both local header (offset 22) and central-directory header (offset 24)
	// uncompressed size fields to a tiny spoofed value (10 bytes).
	if string(raw[:4]) != "PK\x03\x04" {
		t.Fatalf("unexpected local header magic: %x", raw[:4])
	}

	binary.LittleEndian.PutUint32(raw[22:], 10)

	cdIdx := bytes.Index(raw, []byte("PK\x01\x02"))
	if cdIdx < 0 {
		t.Fatal("central directory header not found")
	}

	binary.LittleEndian.PutUint32(raw[cdIdx+24:], 10)

	r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}

	if got := readBoundedEntry(r.File[0], maxMIMETypeBytes); got != nil {
		t.Fatalf("readBoundedEntry accepted spoofed uncompressed size, got %d bytes", len(got))
	}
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
