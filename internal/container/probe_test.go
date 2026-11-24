// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

// Encryption-probe tests and W8 / SPEC §8.1 benchmarks (FR-26.4 memory
// ceiling). Run the benchmarks with:
//
//	go test ./internal/container -run '^$' -bench BenchmarkProbeEncrypted -benchmem -count=3
//
// They need no running LibreOffice.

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

// encryptedManifest is an ODF manifest declaring an encryption-data element.
const encryptedManifest = `<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0">` +
	`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml">` +
	`<manifest:encryption-data manifest:checksum-type="SHA1" manifest:checksum="x"/>` +
	`</manifest:file-entry></manifest:manifest>`

func TestProbeEncryptedCFB(t *testing.T) {
	if !ProbeEncrypted(makeCFB(t, "EncryptionInfo")) {
		t.Fatal("EncryptionInfo CFB not detected")
	}

	if !ProbeEncrypted(makeCFB(t, "EncryptedPackage")) {
		t.Fatal("EncryptedPackage CFB not detected")
	}

	if ProbeEncrypted(makeCFB(t, "WordDocument")) {
		t.Fatal("plain legacy .doc CFB falsely detected as encrypted")
	}
}

func TestProbeEncryptedODF(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("META-INF/manifest.xml")
	_, _ = w.Write([]byte(`<manifest:file-entry encryption-data="x"/>`))

	_ = zw.Close()

	path := filepath.Join(t.TempDir(), "enc.odt")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if !ProbeEncrypted(path) {
		t.Fatal("encrypted ODF not detected")
	}
}

func TestProbeEncryptedPlainZip(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("readme.txt")
	_, _ = w.Write([]byte("hello"))

	_ = zw.Close()

	path := filepath.Join(t.TempDir(), "plain.docx")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if ProbeEncrypted(path) {
		t.Fatal("plain zip falsely detected as encrypted")
	}
}

func TestProbeEncryptedContainerEvidence(t *testing.T) {
	t.Run("bare ole magic is not evidence", func(t *testing.T) {
		// M6c: the 8-byte CFB magic alone is no longer encryption evidence —
		// a corrupt legacy .doc shares it. The probe needs EncryptionInfo or
		// EncryptedPackage directory entries (see TestProbeEncryptedCFB).
		path := filepath.Join(t.TempDir(), "legacy.doc")
		if err := os.WriteFile(path, OleMagic[:], 0o600); err != nil {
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
	for i := range ZipMaxEntries + 1 {
		entries[fmt.Sprintf("f%06d", i)] = "x"
	}

	path := writeZip(t, entries)

	if ProbeEncrypted(path) {
		t.Fatal("over-cap zip was parsed instead of skipped")
	}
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

func TestProbeEncryptedLargeManifest(t *testing.T) {
	// A manifest whose declared size exceeds maxManifestBytes but whose
	// decisive marker sits inside the first maxManifestBytes must still be
	// detected. The padding uses literal newlines (1 byte) so the total
	// genuinely exceeds 1 MiB — a comment with the two-character "\n"
	// escape would only reach ~170 KiB and never exercise this path.
	markerFirst := encryptedManifest + strings.Repeat("\n", (1<<20)+100)

	path := writeZip(t, map[string]string{
		"META-INF/manifest.xml": markerFirst,
	})
	if !ProbeEncrypted(path) {
		t.Fatal("large encrypted manifest with early marker not detected")
	}

	// Manifest has encryption-data pushed beyond the 1MB limit.
	tooFarPadding := strings.Repeat("A", (1<<20)+100)
	tooFarContent := tooFarPadding + encryptedManifest

	pathTooFar := writeZip(t, map[string]string{
		"META-INF/manifest.xml": tooFarContent,
	})
	if ProbeEncrypted(pathTooFar) {
		t.Fatal("encryption data beyond 1MB was unexpectedly detected")
	}
}

// BenchmarkProbeEncrypted reports the allocation ceiling of the degradation
// probe. The CFB path allocates one fixed-size header buffer plus one sector
// buffer per visited directory sector; the ODF path uses archive/zip's reader.
func BenchmarkProbeEncrypted(b *testing.B) {
	truncated := cfbFixture("EncryptionInfo")[:512] // header only: no directory
	cases := []struct {
		name string
		data []byte
		ext  string
	}{
		{"cfb_encryption_info", cfbFixture("EncryptionInfo"), ".doc"},
		{"cfb_plain_legacy_doc", cfbFixture("WordDocument"), ".doc"},
		{"cfb_truncated", truncated, ".doc"},
		{"odf_encrypted", odfFixture(true), ".odt"},
		{"odf_plain", odfFixture(false), ".odt"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			path := benchFixture(b, tc.data, tc.ext)
			b.ReportAllocs()

			for b.Loop() {
				ProbeEncrypted(path)
			}
		})
	}
}

func makeCFB(t *testing.T, dirName string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "encrypted.doc")
	if err := os.WriteFile(path, cfbFixture(dirName), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// cfbFixture builds a minimal CFB: 512-byte header + one FAT sector + one
// directory sector. It is shared by the unit tests and the W8 benchmarks.
func cfbFixture(dirName string) []byte {
	var b bytes.Buffer

	hdr := make([]byte, CFBHeaderSize)
	copy(hdr, OleMagic[:])
	binary.LittleEndian.PutUint16(hdr[CFBSectorSizeOff:], 9) // sector shift = 512
	binary.LittleEndian.PutUint32(hdr[CFBNumFATOff:], 1)     // one FAT sector
	binary.LittleEndian.PutUint32(hdr[CFBDirSectorOff:], 1)  // dir starts at sector 1
	binary.LittleEndian.PutUint32(hdr[CFBFirstFATOff:], 0)   // first FAT sector = 0
	b.Write(hdr)

	fat := make([]byte, CFBHeaderSize)
	binary.LittleEndian.PutUint32(fat[1*4:], CFBEndOfChain) // sector 1 -> EOC
	b.Write(fat)

	dir := make([]byte, CFBHeaderSize)
	name := utf16LE(dirName)
	copy(dir, name)
	binary.LittleEndian.PutUint16(dir[CFBNameLenOff:], uint16(len(name)))
	b.Write(dir)
	return b.Bytes()
}

func utf16LE(s string) []byte {
	var out bytes.Buffer

	for _, r := range s {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], uint16(r))
		out.Write(b[:])
	}

	out.Write([]byte{0, 0})
	return out.Bytes()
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

func odfFixture(encrypted bool) []byte {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, _ := zw.Create("META-INF/manifest.xml")
	if encrypted {
		_, _ = w.Write([]byte(`<manifest:file-entry encryption-data="x"/>`))
	} else {
		_, _ = w.Write([]byte(`<manifest:file-entry manifest:full-path="/"/>`))
	}

	w2, _ := zw.Create("content.xml")
	_, _ = w2.Write([]byte("<office:document/>"))
	_ = zw.Close()
	return buf.Bytes()
}

func benchFixture(b *testing.B, data []byte, ext string) string {
	b.Helper()

	path := filepath.Join(b.TempDir(), "fixture"+ext)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}
