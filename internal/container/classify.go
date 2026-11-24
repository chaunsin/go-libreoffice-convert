// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"io"
	"os"
	"strings"
)

// Class is the coarse document class inferred from a staged source's bytes. The
// values are also the engine's service-cache keys; format-to-FilterName
// resolution remains with the UNO capability layer (D22).
type Class string

const (
	ClassUnknown    Class = ""
	ClassODFText    Class = "odf:text"
	ClassODFSheet   Class = "odf:spreadsheet"
	ClassODFImpress Class = "odf:presentation"
	ClassOOXMLWord  Class = "ooxml:word"
	ClassOOXMLExcel Class = "ooxml:excel"
	ClassOOXMLPPT   Class = "ooxml:powerpoint"
	ClassOLEWord    Class = "ole:word"
	ClassOLEExcel   Class = "ole:excel"
	ClassOLEPPT     Class = "ole:powerpoint"
)

// Bounds for the two content markers read by the classifier. They are kept
// separate from the container bounds in zip.go because they bound individual
// marker values, not the archive's central directory.
const (
	maxMIMETypeBytes    = 256
	maxContentTypesSize = 64 << 10
)

// Classify infers a document class from a local, already validated and staged
// file. It never returns an error: unreadable, malformed, oversized or
// unrecognized inputs yield ClassUnknown so the caller keeps its conservative
// auto-detect path.
func Classify(path string) Class {
	f, err := os.Open(path) //nolint:gosec // path is a validated request source or staged file
	if err != nil {
		return ClassUnknown
	}
	defer func() { _ = f.Close() }()

	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return ClassUnknown
	}

	switch {
	case head == oleMagic:
		return cfbClass(f)
	case head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04:
		return zipClass(f)
	default:
		return ClassUnknown
	}
}

// zipClass reads the two content markers used by ODF and OOXML containers.
// Both reads are bounded and the central directory is checked before parsing.
func zipClass(f *os.File) Class {
	r, ok := openBoundedZip(f)
	if !ok {
		return ClassUnknown
	}

	var (
		mime      []byte
		types     []byte
		mimeSeen  bool
		typesSeen bool
	)

	for i, entry := range r.File {
		if i >= ZipMaxEntries {
			break
		}

		switch entry.Name {
		case "mimetype":
			if !mimeSeen {
				mimeSeen = true
				mime = readBoundedEntry(entry, maxMIMETypeBytes)
			}
		case "[Content_Types].xml":
			if !typesSeen {
				typesSeen = true
				types = readBoundedEntry(entry, maxContentTypesSize)
			}
		}

		if mimeSeen && typesSeen {
			break
		}
	}

	// ODF declares its type in a dedicated entry; prefer it when both markers
	// are present (a hybrid container is not a conversion input we guess about).
	if c := classFromMIMEType(mime); c != ClassUnknown {
		return c
	}
	return classFromContentTypes(types)
}

func classFromMIMEType(data []byte) Class {
	switch strings.TrimSpace(string(data)) {
	case "application/vnd.oasis.opendocument.text":
		return ClassODFText
	case "application/vnd.oasis.opendocument.spreadsheet":
		return ClassODFSheet
	case "application/vnd.oasis.opendocument.presentation":
		return ClassODFImpress
	default:
		return ClassUnknown
	}
}

func classFromContentTypes(data []byte) Class {
	switch {
	case bytes.Contains(data, []byte("wordprocessingml.document.main+xml")):
		return ClassOOXMLWord
	case bytes.Contains(data, []byte("spreadsheetml.sheet.main+xml")):
		return ClassOOXMLExcel
	case bytes.Contains(data, []byte("presentationml.presentation.main+xml")):
		return ClassOOXMLPPT
	default:
		return ClassUnknown
	}
}

// cfbClass walks the bounded CFB directory chain and matches well-known stream
// names. Matching names rather than the 8-byte magic alone keeps a corrupt OLE
// file from being classified as a specific application.
func cfbClass(f *os.File) Class {
	var found Class

	walkCFBDirectory(f, func(name string) bool {
		switch name {
		case "WordDocument":
			found = ClassOLEWord
		case "Workbook":
			found = ClassOLEExcel
		case "PowerPoint Document":
			found = ClassOLEPPT
		}
		return found == ClassUnknown
	})
	return found
}
