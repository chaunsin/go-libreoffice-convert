// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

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

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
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

func TestClassifySource(t *testing.T) {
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
		want  classHint
	}{
		{
			name: "missing file",
			want: classUnknown,
		},
		{
			name: "empty file",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, nil)
			},
			want: classUnknown,
		},
		{
			name: "short non-container",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte("hello"))
			},
			want: classUnknown,
		},
		{
			name: "wrong eight byte magic",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte{0, 1, 2, 3, 4, 5, 6, 7})
			},
			want: classUnknown,
		},
		{
			name: "directory instead of file",
			write: func(t *testing.T, path string) {
				t.Helper()

				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			},
			want: classUnknown,
		},
		{
			name: "truncated zip magic",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, []byte("PK\x03\x04"))
			},
			want: classUnknown,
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
			want: classUnknown,
		},
		{
			name: "zip entry count above classify limit",
			write: func(t *testing.T, path string) {
				t.Helper()

				b := append([]byte("PK\x03\x04"), make([]byte, 4)...)
				eocd := make([]byte, 22)
				copy(eocd, "PK\x05\x06")
				binary.LittleEndian.PutUint16(eocd[10:], 10001)
				writeClassifyBytes(t, path, append(b, eocd...))
			},
			want: classUnknown,
		},
		{
			name: "zip central directory above classify limit",
			write: func(t *testing.T, path string) {
				t.Helper()

				b := append([]byte("PK\x03\x04"), make([]byte, 4)...)
				eocd := make([]byte, 22)
				copy(eocd, "PK\x05\x06")
				binary.LittleEndian.PutUint16(eocd[10:], 1)
				binary.LittleEndian.PutUint32(eocd[12:], (16<<20)+1)
				writeClassifyBytes(t, path, append(b, eocd...))
			},
			want: classUnknown,
		},
		{
			name:  "odf text stored mimetype",
			write: odf("application/vnd.oasis.opendocument.text", zip.Store),
			want:  classODFText,
		},
		{
			name:  "odf text deflated mimetype",
			write: odf("application/vnd.oasis.opendocument.text", zip.Deflate),
			want:  classODFText,
		},
		{
			name:  "odf spreadsheet",
			write: odf("application/vnd.oasis.opendocument.spreadsheet", zip.Store),
			want:  classODFSheet,
		},
		{
			name:  "odf presentation",
			write: odf("application/vnd.oasis.opendocument.presentation", zip.Store),
			want:  classODFImpress,
		},
		{
			name:  "odf unrecognized mimetype",
			write: odf("application/vnd.oasis.opendocument.formula", zip.Store),
			want:  classUnknown,
		},
		{
			name:  "odf template mimetype is not guessed",
			write: odf("application/vnd.oasis.opendocument.text-template", zip.Store),
			want:  classUnknown,
		},
		{
			name:  "ooxml word",
			write: ooxml("wordprocessingml.document.main+xml"),
			want:  classOOXMLWord,
		},
		{
			name:  "ooxml excel",
			write: ooxml("spreadsheetml.sheet.main+xml"),
			want:  classOOXMLExcel,
		},
		{
			name:  "ooxml powerpoint",
			write: ooxml("presentationml.presentation.main+xml"),
			want:  classOOXMLPPT,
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
			want: classUnknown,
		},
		{
			name:  "odf marker wins in hybrid container",
			write: hybrid("application/vnd.oasis.opendocument.text", "wordprocessingml.document.main+xml"),
			want:  classODFText,
		},
		{
			name:  "unknown mimetype falls through to ooxml",
			write: hybrid("application/vnd.oasis.opendocument.formula", "spreadsheetml.sheet.main+xml"),
			want:  classOOXMLExcel,
		},
		{
			name: "oversized mimetype entry",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyZip(t, path,
					classifyZipEntry{
						name:   "mimetype",
						data:   []byte("application/vnd.oasis.opendocument.text" + strings.Repeat(" ", maxClassifyMIMETypeBytes)),
						method: zip.Deflate,
					},
				)
			},
			want: classUnknown,
		},
		{
			name: "oversized content types entry",
			write: func(t *testing.T, path string) {
				t.Helper()

				data := append(classifyContentTypes("wordprocessingml.document.main+xml"), make([]byte, maxClassifyContentTypes)...)
				writeClassifyZip(t, path,
					classifyZipEntry{name: "[Content_Types].xml", data: data, method: zip.Deflate},
				)
			},
			want: classUnknown,
		},
		{
			name:  "ole word",
			write: cfb(classifyCFBFixture{stream: "WordDocument", sectorShift: 9, numFAT: 1, dirNext: container.CFBEndOfChain}),
			want:  classOLEWord,
		},
		{
			name:  "ole excel",
			write: cfb(classifyCFBFixture{stream: "Workbook", sectorShift: 9, numFAT: 1, dirNext: container.CFBEndOfChain}),
			want:  classOLEExcel,
		},
		{
			name:  "ole powerpoint",
			write: cfb(classifyCFBFixture{stream: "PowerPoint Document", sectorShift: 9, numFAT: 1, dirNext: container.CFBEndOfChain}),
			want:  classOLEPPT,
		},
		{
			name:  "ole unrelated stream",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 1, dirNext: container.CFBEndOfChain}),
			want:  classUnknown,
		},
		{
			name: "ole truncated header",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeClassifyBytes(t, path, container.OleMagic[:])
			},
			want: classUnknown,
		},
		{
			name:  "ole invalid sector shift",
			write: cfb(classifyCFBFixture{stream: "WordDocument", sectorShift: 1, numFAT: 1, dirNext: container.CFBEndOfChain}),
			want:  classUnknown,
		},
		{
			name:  "ole no fat sector",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 0, dirNext: container.CFBEndOfChain}),
			want:  classUnknown,
		},
		{
			name:  "ole fat loop is bounded",
			write: cfb(classifyCFBFixture{stream: "EncryptionInfo", sectorShift: 9, numFAT: 1, dirNext: 0}),
			want:  classUnknown,
		},
	}

	dir := t.TempDir()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, fmt.Sprintf("case-%02d.bin", i))
			if tc.write != nil {
				tc.write(t, path)
			}

			if got := classifySource(path); got != tc.want {
				t.Errorf("classifySource(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

// TestServiceFamilyConsistency covers the two pure helpers behind the C7
// miss-time cache check: matching families keep the cached entry, known-but-
// differing families invalidate it, and unknowns disable the check entirely.
func TestServiceFamilyConsistency(t *testing.T) {
	const (
		text    = "com.sun.star.text.TextDocument"
		generic = "com.sun.star.text.GenericTextDocument"
		sheet   = "com.sun.star.sheet.SpreadsheetDocument"
		pres    = "com.sun.star.presentation.PresentationDocument"
	)

	cases := []struct {
		name        string
		hint        string
		services    []string
		wantHint    string
		wantService string
	}{
		{"odf text / text", "odf:text", []string{text}, familyText, familyText},
		{"ooxml word / generic text", "ooxml:word", []string{generic}, familyText, familyText},
		{"text wins over generic", "ole:word", []string{generic, text}, familyText, familyText},
		{"odf sheet / spreadsheet", "odf:spreadsheet", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"ooxml excel / spreadsheet", "ooxml:excel", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"odf presentation / presentation", "odf:presentation", []string{pres}, familyPresentation, familyPresentation},
		{"powerpoint hint / presentation", "ooxml:powerpoint", []string{pres}, familyPresentation, familyPresentation},
		{"text hint / sheet services mismatch", "odf:text", []string{sheet}, familyText, familySpreadsheet},
		{"sheet hint / presentation services mismatch", "ole:excel", []string{pres}, familySpreadsheet, familyPresentation},
		{"empty hint stays unknown", "", []string{text}, "", familyText},
		{"unrecognized hint stays unknown", "pdf", []string{text}, "", familyText},
		{"unrecognized services stay unknown", "odf:text", []string{"com.sun.star.foo.Bar"}, familyText, ""},
		{"empty services stay unknown", "odf:presentation", nil, familyPresentation, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hf := hintFamily(tc.hint)
			if hf != tc.wantHint {
				t.Errorf("hintFamily(%q) = %q, want %q", tc.hint, hf, tc.wantHint)
			}

			sf := serviceFamily(tc.services)
			if sf != tc.wantService {
				t.Errorf("serviceFamily(%v) = %q, want %q", tc.services, sf, tc.wantService)
			}

			wantInvalidate := tc.wantHint != "" && tc.wantService != "" && tc.wantHint != tc.wantService

			gotInvalidate := hf != "" && sf != "" && hf != sf
			if gotInvalidate != wantInvalidate {
				t.Errorf("invalidate for hint %q / services %v = %v, want %v",
					tc.hint, tc.services, gotInvalidate, wantInvalidate)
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

	hdr := make([]byte, container.CFBHeaderSize)
	copy(hdr, container.OleMagic[:])
	binary.LittleEndian.PutUint16(hdr[container.CFBSectorSizeOff:], fx.sectorShift)
	binary.LittleEndian.PutUint32(hdr[container.CFBNumFATOff:], fx.numFAT)
	binary.LittleEndian.PutUint32(hdr[container.CFBDirSectorOff:], 0)
	binary.LittleEndian.PutUint32(hdr[container.CFBFirstFATOff:], 1)

	// Sector 0 is the directory; entry 0 (root) is left empty so the walk skips
	// it by its zero name length, exactly like a real CFB root entry.
	dir := make([]byte, container.CFBHeaderSize)
	if fx.stream != "" {
		entry := dir[container.CFBDirEntrySize : 2*container.CFBDirEntrySize]

		units := utf16.Encode([]rune(fx.stream + "\x00"))
		for i, u := range units {
			binary.LittleEndian.PutUint16(entry[i*2:], u)
		}

		binary.LittleEndian.PutUint16(entry[container.CFBNameLenOff:], uint16(len(units)*2))
	}

	// Sector 1 is the FAT: its first link terminates (or loops) the directory
	// chain.
	fat := make([]byte, container.CFBHeaderSize)
	binary.LittleEndian.PutUint32(fat, fx.dirNext)

	data := make([]byte, 0, 3*container.CFBHeaderSize)
	data = append(data, hdr...)
	data = append(data, dir...)
	data = append(data, fat...)

	writeClassifyBytes(t, path, data)
}
