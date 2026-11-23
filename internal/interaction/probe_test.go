// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
)

// encryptedManifest is an ODF manifest declaring an encryption-data element.
const encryptedManifest = `<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0">` +
	`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml">` +
	`<manifest:encryption-data manifest:checksum-type="SHA1" manifest:checksum="x"/>` +
	`</manifest:file-entry></manifest:manifest>`

func TestProbeEncryptedContainerEvidence(t *testing.T) {
	t.Run("bare ole magic is not evidence", func(t *testing.T) {
		// M6c: the 8-byte CFB magic alone is no longer encryption evidence —
		// a corrupt legacy .doc shares it. The probe needs EncryptionInfo or
		// EncryptedPackage directory entries (see TestProbeEncryptedCFB).
		path := filepath.Join(t.TempDir(), "legacy.doc")
		if err := os.WriteFile(path, container.OleMagic[:], 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		if ProbeEncrypted(path) {
			t.Fatal("bare OLE magic falsely reported as encryption evidence")
		}
	})

	t.Run("odf encrypted manifest", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"mimetype":              "application/vnd.oasis.opendocument.text",
			"META-INF/manifest.xml": encryptedManifest,
			"content.xml":           "<office:document-content/>",
		})

		if !ProbeEncrypted(path) {
			t.Fatal("encrypted ODF manifest not detected")
		}
	})

	t.Run("odf plain manifest", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"META-INF/manifest.xml": `<manifest:manifest/>`,
		})

		if ProbeEncrypted(path) {
			t.Fatal("plain ODF manifest reported as encrypted")
		}
	})

	t.Run("not a container", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "plain.txt")
		if err := os.WriteFile(path, []byte("just text, not a zip or ole"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		if ProbeEncrypted(path) {
			t.Fatal("plain text reported as encryption evidence")
		}
	})
}

// TestProbeEncryptedZipEntryCap verifies a zip whose central directory
// exceeds the entry bound is skipped even when it carries an encrypted
// manifest, so a hostile archive cannot OOM the probe.
func TestProbeEncryptedZipEntryCap(t *testing.T) {
	entries := map[string]string{"META-INF/manifest.xml": encryptedManifest}
	for i := range container.ZipMaxEntries + 1 {
		entries[fmt.Sprintf("f%06d", i)] = "x"
	}

	path := writeZip(t, entries)

	if ProbeEncrypted(path) {
		t.Fatal("over-cap zip was parsed instead of skipped")
	}
}

func TestZipWithinLimit(t *testing.T) {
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
		if !container.ZipWithinLimit(f, size) {
			t.Fatal("small central directory rejected")
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		f, size := eocdFile(t, container.ZipMaxEntries+1, 4096)
		if container.ZipWithinLimit(f, size) {
			t.Fatal("over-cap entry count accepted")
		}
	})

	t.Run("central directory too large", func(t *testing.T) {
		f, size := eocdFile(t, 100, container.ZipMaxCentralDirSize+1)
		if container.ZipWithinLimit(f, size) {
			t.Fatal("over-cap central directory size accepted")
		}
	})

	t.Run("zip64 marker skipped", func(t *testing.T) {
		f, size := eocdFile(t, 0xFFFF, 4096)
		if container.ZipWithinLimit(f, size) {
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

		if container.ZipWithinLimit(f, 4) {
			t.Fatal("truncated EOCD accepted")
		}
	})
}

func TestProbeEncryptedCorruptedAndEdgeCases(t *testing.T) {
	t.Run("nonexistent file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nonexistent.docx")
		if ProbeEncrypted(path) {
			t.Fatal("nonexistent file reported as encrypted evidence")
		}
	})

	t.Run("empty file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.docx")
		if err := os.WriteFile(path, []byte{}, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		if ProbeEncrypted(path) {
			t.Fatal("empty file reported as encrypted evidence")
		}
	})

	t.Run("truncated header < 8 bytes", func(t *testing.T) {
		for size := 1; size < 8; size++ {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("trunc_%d", size))
			if err := os.WriteFile(path, []byte("PK\x03\x04abc")[:size], 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}

			if ProbeEncrypted(path) {
				t.Fatalf("truncated %d-byte file reported as encrypted", size)
			}
		}
	})

	t.Run("invalid cfb header", func(t *testing.T) {
		// First 4 bytes match OLE2 magic, but remaining bytes differ
		badCFB := []byte{0xD0, 0xCF, 0x11, 0xE0, 0x00, 0x00, 0x00, 0x00}

		path := filepath.Join(t.TempDir(), "bad_cfb.doc")
		if err := os.WriteFile(path, badCFB, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		if ProbeEncrypted(path) {
			t.Fatal("invalid CFB header reported as encrypted")
		}
	})

	t.Run("truncated zip only pk header", func(t *testing.T) {
		// Valid PK0304 header but truncated before EOCD or valid zip structure
		data := []byte("PK\x03\x04\x00\x00\x00\x00")

		path := filepath.Join(t.TempDir(), "trunc_zip.docx")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		if ProbeEncrypted(path) {
			t.Fatal("truncated zip reported as encrypted")
		}
	})

	t.Run("corrupted zip with valid eocd but invalid entries", func(t *testing.T) {
		// Build a valid zip with manifest, then corrupt the central directory entry offset
		validPath := writeZip(t, map[string]string{
			"META-INF/manifest.xml": encryptedManifest,
		})

		data, err := os.ReadFile(validPath)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		// Corrupt bytes in the middle
		for i := 10; i < 30 && i < len(data); i++ {
			data[i] = 0xFF
		}

		corruptPath := filepath.Join(t.TempDir(), "corrupt.odt")
		if err := os.WriteFile(corruptPath, data, 0o600); err != nil { //nolint:gosec // corruptPath is a t.TempDir output of this test.
			t.Fatalf("write: %v", err)
		}
		// Corrupted zip should fail parsing gracefully and return false
		if ProbeEncrypted(corruptPath) {
			t.Fatal("corrupt zip reported as encrypted")
		}
	})

	t.Run("zip without manifest", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"other/file.xml": "<hello/>",
			"content.xml":    "<content/>",
		})
		if ProbeEncrypted(path) {
			t.Fatal("zip without manifest reported as encrypted")
		}
	})
}

func TestZipWithinLimitCorruptEOCD(t *testing.T) {
	t.Run("eocd magic truncated at end of file", func(t *testing.T) {
		// File has "PK\x05\x06" at the very end, so len(buf)-idx < 22
		path := filepath.Join(t.TempDir(), "short_eocd.zip")

		data := append([]byte("some random prefix padding"), []byte("PK\x05\x06")...)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}

		defer func() { _ = f.Close() }()

		if container.ZipWithinLimit(f, int64(len(data))) {
			t.Fatal("trailing EOCD magic with < 22 bytes accepted")
		}
	})

	t.Run("read error on unseekable or closed file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "closed.zip")
		if err := os.WriteFile(path, make([]byte, 50), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}

		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}

		_ = f.Close() // Close before calling container.ZipWithinLimit to trigger ReadAt error

		if container.ZipWithinLimit(f, 50) {
			t.Fatal("closed file accepted by container.ZipWithinLimit")
		}
	})
}

func TestProbeEncryptedLargeManifest(t *testing.T) {
	// Manifest is larger than 1MB limit but contains encryption-data in the first 1MB
	largeContent := strings.Repeat("<!-- comment -->\n", 10000) + encryptedManifest

	path := writeZip(t, map[string]string{
		"META-INF/manifest.xml": largeContent,
	})
	if !ProbeEncrypted(path) {
		t.Fatal("large encrypted manifest not detected")
	}

	// Manifest has encryption-data pushed beyond the 1MB limit
	tooFarPadding := strings.Repeat("A", (1<<20)+100)
	tooFarContent := tooFarPadding + encryptedManifest

	pathTooFar := writeZip(t, map[string]string{
		"META-INF/manifest.xml": tooFarContent,
	})
	if ProbeEncrypted(pathTooFar) {
		t.Fatal("encryption data beyond 1MB was unexpectedly detected")
	}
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
