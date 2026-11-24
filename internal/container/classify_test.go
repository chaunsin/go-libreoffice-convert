// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

type classifyZipEntry struct {
	name   string
	data   []byte
	method uint16
}

type classifyCFBFixture struct {
	stream      string
	sectorShift uint16
	numFAT      uint32
	dirNext     uint32
}

func TestClassify(t *testing.T) {
	odf := func(mime string, method uint16) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			t.Helper()
			writeClassifyZip(t, path,
				classifyZipEntry{name: "mimetype", data: []byte(mime), method: method},
				classifyZipEntry{name: "content.xml", data: []byte("<office:document-content/>"), method: zip.Deflate},
			)
		}
	}

	ooxml := func(main string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			t.Helper()
			writeClassifyZip(t, path,
				classifyZipEntry{name: "[Content_Types].xml", data: classifyContentTypes(main), method: zip.Deflate},
				classifyZipEntry{name: "word/document.xml", data: []byte("<w:document/>"), method: zip.Deflate},
			)
		}
	}

	hybrid := func(mime, main string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			t.Helper()
			writeClassifyZip(t, path,
				classifyZipEntry{name: "mimetype", data: []byte(mime), method: zip.Store},
				classifyZipEntry{name: "[Content_Types].xml", data: classifyContentTypes(main), method: zip.Deflate},
			)
		}
	}

	cfb := func(fx classifyCFBFixture) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			t.Helper()
			writeClassifyCFB(t, path, fx)
		}
	}

	cases := []struct {
		name  string
		write func(*testing.T, string)
		want  Class
	}{
		{
			name: "missing file",
			want: ClassUnknown,
		},
		{
			name: "empty file",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, nil)
			},
			want: ClassUnknown,
		},
		{
			name: "short non-container",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte("hello"))
			},
			want: ClassUnknown,
		},
		{
			name: "wrong eight byte magic",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte{0, 1, 2, 3, 4, 5, 6, 7})
			},
			want: ClassUnknown,
		},
		{
			name: "directory instead of file",
			write: func(t *testing.T, path string) {
				t.Helper()

				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			},
			want: ClassUnknown,
		},
		{
			name: "truncated zip magic",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte("PK\x03\x04"))
			},
			want: ClassUnknown,
		},
		{
			name: "zip central directory entry bound",
			write: func(t *testing.T, path string) {
				t.Helper()

				b := append([]byte("PK\x03\x04"), make([]byte, 4)...)
				eocd := make([]byte, 22)
				copy(eocd, "PK\x05\x06")
				binary.LittleEndian.PutUint16(eocd[10:], math.MaxUint16)
				writeClassifyBytes(t, path, append(b, eocd...))
			},
			want: ClassUnknown,
		},
		{
			name: "zip entry count above classify limit",
			write: func(t *testing.T, path string) {
				t.Helper()

				b := append([]byte("PK\x03\x04"), make([]byte, 4)...)
				eocd := make([]byte, 22)
				copy(eocd, "PK\x05\x06")
				binary.LittleEndian.PutUint16(eocd[10:], ZipMaxEntries+1)
				writeClassifyBytes(t, path, append(b, eocd...))
			},
			want: ClassUnknown,
		},
		{
			name: "zip central directory above classify limit",
			write: func(t *testing.T, path string) {
				t.Helper()

				b := append([]byte("PK\x03\x04"), make([]byte, 4)...)
				eocd := make([]byte, 22)
				copy(eocd, "PK\x05\x06")
				binary.LittleEndian.PutUint16(eocd[10:], 1)
				binary.LittleEndian.PutUint32(eocd[12:], ZipMaxCentralDirSize+1)
				writeClassifyBytes(t, path, append(b, eocd...))
			},
			want: ClassUnknown,
		},
		{
			name:  "odf text stored mimetype",
			write: odf("application/vnd.oasis.opendocument.text", zip.Store),
			want:  ClassODFText,
		},
		{
			name:  "odf text deflated mimetype",
			write: odf("application/vnd.oasis.opendocument.text", zip.Deflate),
			want:  ClassODFText,
		},
		{
			name:  "odf spreadsheet",
			write: odf("application/vnd.oasis.opendocument.spreadsheet", zip.Store),
			want:  ClassODFSheet,
		},
		{
			name:  "odf presentation",
			write: odf("application/vnd.oasis.opendocument.presentation", zip.Store),
			want:  ClassODFImpress,
		},
		{
			name:  "odf unrecognized mimetype",
			write: odf("application/vnd.oasis.opendocument.formula", zip.Store),
			want:  ClassUnknown,
		},
		{
			name:  "odf template mimetype is not guessed",
			write: odf("application/vnd.oasis.opendocument.text-template", zip.Store),
			want:  ClassUnknown,
		},
		{
			name:  "ooxml word",
			write: ooxml("wordprocessingml.document.main+xml"),
			want:  ClassOOXMLWord,
		},
		{
			name:  "ooxml excel",
			write: ooxml("spreadsheetml.sheet.main+xml"),
			want:  ClassOOXMLExcel,
		},
		{
			name:  "ooxml powerpoint",
			write: ooxml("presentationml.presentation.main+xml"),
			want:  ClassOOXMLPPT,
		},
		{
			name: "ooxml without main part type",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyZip(t, path,
					classifyZipEntry{
						name:   "[Content_Types].xml",
						data:   []byte(`<Types><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/></Types>`),
						method: zip.Deflate,
					},
				)
			},
			want: ClassUnknown,
		},
		{
			name:  "odf marker wins in hybrid container",
			write: hybrid("application/vnd.oasis.opendocument.text", "wordprocessingml.document.main+xml"),
			want:  ClassODFText,
		},
		{
			name:  "unknown mimetype falls through to ooxml",
			write: hybrid("application/vnd.oasis.opendocument.formula", "spreadsheetml.sheet.main+xml"),
			want:  ClassOOXMLExcel,
		},
		{
			name: "oversized mimetype entry",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyZip(t, path,
					classifyZipEntry{
						name:   "mimetype",
						data:   []byte("application/vnd.oasis.opendocument.text" + strings.Repeat(" ", maxMIMETypeBytes)),
						method: zip.Deflate,
					},
				)
			},
			want: ClassUnknown,
		},
		{
			name: "oversized content types entry",
			write: func(t *testing.T, path string) {
				t.Helper()

				data := append(classifyContentTypes("wordprocessingml.document.main+xml"), make([]byte, maxContentTypesSize)...)
				writeClassifyZip(t, path,
					classifyZipEntry{name: "[Content_Types].xml", data: data, method: zip.Deflate},
				)
			},
			want: ClassUnknown,
		},
		{
			name:  "ole word",
			write: cfb(classifyCFBFixture{stream: "WordDocument", sectorShift: 9, numFAT: 1, dirNext: CFBEndOfChain}),
			want:  ClassOLEWord,
		},
		{
			name:  "ole excel",
			write: cfb(classifyCFBFixture{stream: "Workbook", sectorShift: 9, numFAT: 1, dirNext: CFBEndOfChain}),
			want:  ClassOLEExcel,
		},
		{
			name:  "ole powerpoint",
			write: cfb(classifyCFBFixture{stream: "PowerPoint Document", sectorShift: 9, numFAT: 1, dirNext: CFBEndOfChain}),
			want:  ClassOLEPPT,
		},
		{
			name:  "ole unrelated stream",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 1, dirNext: CFBEndOfChain}),
			want:  ClassUnknown,
		},
		{
			name: "ole truncated header",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, oleMagic[:])
			},
			want: ClassUnknown,
		},
		{
			name:  "ole invalid sector shift",
			write: cfb(classifyCFBFixture{stream: "WordDocument", sectorShift: 1, numFAT: 1, dirNext: CFBEndOfChain}),
			want:  ClassUnknown,
		},
		{
			name:  "ole no fat sector",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 0, dirNext: CFBEndOfChain}),
			want:  ClassUnknown,
		},
		{
			name:  "ole fat loop is bounded",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 1, dirNext: 0}),
			want:  ClassUnknown,
		},
	}

	dir := t.TempDir()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, fmt.Sprintf("case-%02d.bin", i))
			if tc.write != nil {
				tc.write(t, path)
			}

			if got := Classify(path); got != tc.want {
				t.Errorf("Classify(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func classifyContentTypes(main string) []byte {
	const prefix = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`

	return []byte(prefix +
		`<Override PartName="/document" ContentType="application/vnd.openxmlformats-officedocument.` +
		main + `"/></Types>`)
}

func writeClassifyBytes(t *testing.T, path string, data []byte) {
	t.Helper()

	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func writeClassifyZip(t *testing.T, path string, entries ...classifyZipEntry) {
	t.Helper()

	f, err := os.Create(path) //nolint:gosec // test fixture path is inside t.TempDir()
	if err != nil {
		t.Fatalf("create zip fixture: %v", err)
	}

	zw := zip.NewWriter(f)

	for _, entry := range entries {
		hdr := &zip.FileHeader{Name: entry.name, Method: entry.method}

		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip entry %q: %v", entry.name, err)
		}

		if _, err := w.Write(entry.data); err != nil {
			t.Fatalf("write zip entry %q: %v", entry.name, err)
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}

	if err := f.Close(); err != nil {
		t.Fatalf("close zip fixture: %v", err)
	}
}

func writeClassifyCFB(t *testing.T, path string, fx classifyCFBFixture) {
	t.Helper()

	hdr := make([]byte, CFBHeaderSize)
	copy(hdr, oleMagic[:])
	binary.LittleEndian.PutUint16(hdr[CFBSectorSizeOff:], fx.sectorShift)
	binary.LittleEndian.PutUint32(hdr[CFBNumFATOff:], fx.numFAT)
	binary.LittleEndian.PutUint32(hdr[CFBDirSectorOff:], 0)
	binary.LittleEndian.PutUint32(hdr[CFBFirstFATOff:], 1)

	// Sector 0 is the directory; entry 0 (root) is left empty so the walk skips
	// it by its zero name length, exactly like a real CFB root entry.
	dir := make([]byte, CFBHeaderSize)
	if fx.stream != "" {
		entry := dir[CFBDirEntrySize : 2*CFBDirEntrySize]

		units := utf16.Encode([]rune(fx.stream + "\x00"))
		for i, u := range units {
			binary.LittleEndian.PutUint16(entry[i*2:], u)
		}

		binary.LittleEndian.PutUint16(entry[CFBNameLenOff:], uint16(len(units)*2))
	}

	// Sector 1 is the FAT: its first link terminates (or loops) the directory
	// chain.
	fat := make([]byte, CFBHeaderSize)
	binary.LittleEndian.PutUint32(fat, fx.dirNext)

	data := make([]byte, 0, 3*CFBHeaderSize)
	data = append(data, hdr...)
	data = append(data, dir...)
	data = append(data, fat...)

	writeClassifyBytes(t, path, data)
}
