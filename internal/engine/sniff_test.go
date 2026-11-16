// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const encryptedManifest = `<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0">` +
	`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml">` +
	`<manifest:encryption-data manifest:checksum-type="SHA1" manifest:checksum="x"/>` +
	`</manifest:file-entry></manifest:manifest>`

func TestSniffEncryptedEvidence(t *testing.T) {
	t.Run("ole compound file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "enc.docx")
		if err := os.WriteFile(path, oleCompoundFileMagic[:], 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		if !sniffEncryptedEvidence(path) {
			t.Fatal("OLE compound file not recognized as encryption evidence")
		}
	})

	t.Run("odf encrypted manifest", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"mimetype":              "application/vnd.oasis.opendocument.text",
			"META-INF/manifest.xml": encryptedManifest,
			"content.xml":           "<office:document-content/>",
		})

		if !sniffEncryptedEvidence(path) {
			t.Fatal("encrypted ODF manifest not detected")
		}
	})

	t.Run("odf plain manifest", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"META-INF/manifest.xml": `<manifest:manifest/>`,
		})

		if sniffEncryptedEvidence(path) {
			t.Fatal("plain ODF manifest reported as encrypted")
		}
	})

	t.Run("not a container", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "plain.txt")
		if err := os.WriteFile(path, []byte("just text, not a zip or ole"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		if sniffEncryptedEvidence(path) {
			t.Fatal("plain text reported as encryption evidence")
		}
	})
}

// TestZipManifestEncryptedEntryCap verifies a zip whose central directory
// exceeds the entry bound is skipped even when it carries an encrypted
// manifest, so a hostile archive cannot OOM the sniffer.
func TestZipManifestEncryptedEntryCap(t *testing.T) {
	entries := map[string]string{"META-INF/manifest.xml": encryptedManifest}
	for i := range sniffMaxZipEntries + 1 {
		entries[fmt.Sprintf("f%06d", i)] = "x"
	}

	path := writeZip(t, entries)

	if sniffEncryptedEvidence(path) {
		t.Fatal("over-cap zip was parsed instead of skipped")
	}
}

func TestZipWithinSniffLimit(t *testing.T) {
	// eocdFile writes a bare 22-byte EOCD record with the given entry count and
	// central-directory size, enough to exercise the guard without a full zip.
	eocdFile := func(t *testing.T, entries uint16, cdSize uint32) (*os.File, int64) {
		t.Helper()

		rec := make([]byte, 22)
		copy(rec, "PK\x05\x06")
		binary.LittleEndian.PutUint16(rec[10:], entries)
		binary.LittleEndian.PutUint32(rec[12:], cdSize)

		path := filepath.Join(t.TempDir(), "eocd.zip")
		if err := os.WriteFile(path, rec, 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test.
		if err != nil {
			t.Fatalf("open: %v", err)
		}

		t.Cleanup(func() { _ = f.Close() })

		return f, int64(len(rec))
	}

	t.Run("within limits", func(t *testing.T) {
		f, size := eocdFile(t, 100, 4096)
		if !zipWithinSniffLimit(f, size) {
			t.Fatal("small central directory rejected")
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		f, size := eocdFile(t, sniffMaxZipEntries+1, 4096)
		if zipWithinSniffLimit(f, size) {
			t.Fatal("over-cap entry count accepted")
		}
	})

	t.Run("central directory too large", func(t *testing.T) {
		f, size := eocdFile(t, 100, sniffMaxCentralDirSize+1)
		if zipWithinSniffLimit(f, size) {
			t.Fatal("over-cap central directory size accepted")
		}
	})

	t.Run("zip64 marker skipped", func(t *testing.T) {
		f, size := eocdFile(t, 0xFFFF, 4096)
		if zipWithinSniffLimit(f, size) {
			t.Fatal("zip64 entry marker accepted")
		}
	})

	t.Run("too short", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "short.zip")
		if err := os.WriteFile(path, []byte("PK\x05\x06"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test.
		if err != nil {
			t.Fatalf("open: %v", err)
		}

		defer func() { _ = f.Close() }()

		if zipWithinSniffLimit(f, 4) {
			t.Fatal("truncated EOCD accepted")
		}
	})
}

// writeZip builds a zip file from name→content entries and returns its path.
func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "doc.zip")

	f, err := os.Create(path) //nolint:gosec // path is a t.TempDir output of this test.
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}

	w := zip.NewWriter(f)

	for name, content := range entries {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatalf("create entry %q: %v", name, err)
		}

		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatalf("write entry %q: %v", name, err)
		}
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}

	if err := f.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}

	return path
}
