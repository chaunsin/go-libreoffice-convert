// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
)

// classHint is the coarse document class inferred from the bytes of a staged
// source. It is a content classification only; format-to-FilterName resolution
// remains with the UNO capability layer.
type classHint string

const (
	classUnknown    classHint = ""
	classODFText    classHint = "odf:text"
	classODFSheet   classHint = "odf:spreadsheet"
	classODFImpress classHint = "odf:presentation"
	classOOXMLWord  classHint = "ooxml:word"
	classOOXMLExcel classHint = "ooxml:excel"
	classOOXMLPPT   classHint = "ooxml:powerpoint"
	classOLEWord    classHint = "ole:word"
	classOLEExcel   classHint = "ole:excel"
	classOLEPPT     classHint = "ole:powerpoint"
)

// Document families shared by content-class hints and UNO service-name lists.
// They are deliberately coarse: only the three families with distinct PDF
// export filters matter for filter resolution.
const (
	familyText         = "text"
	familySpreadsheet  = "spreadsheet"
	familyPresentation = "presentation"
)

// UNO document service strings that identify a family in an authoritative
// getSupportedServiceNames reply (JODConverter's service-name mapping).
const (
	serviceTextDocument         = "com.sun.star.text.TextDocument"
	serviceGenericTextDocument  = "com.sun.star.text.GenericTextDocument"
	serviceSpreadsheetDocument  = "com.sun.star.sheet.SpreadsheetDocument"
	servicePresentationDocument = "com.sun.star.presentation.PresentationDocument"
)

// Bounds for untrusted container parsing. Anything exceeding a limit is
// reported as classUnknown rather than partially decoded. The ZIP bounds live
// in internal/container because the encryption probe applies the same ones.
const (
	maxClassifyMIMETypeBytes = 256
	maxClassifyContentTypes  = 64 << 10
	maxClassifyDirSectors    = 4096
)

// classifySource infers a document class from a local, already validated and
// staged file. It never returns an error: unreadable, malformed, oversized or
// unrecognized inputs yield classUnknown so the caller keeps its conservative
// auto-detect path.
func classifySource(path string) classHint {
	f, err := os.Open(path) //nolint:gosec // path is a validated request source or staged file
	if err != nil {
		return classUnknown
	}
	defer func() { _ = f.Close() }()

	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return classUnknown
	}

	switch {
	case head == container.OleMagic:
		return cfbClass(f)
	case head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04:
		return zipClass(f)
	default:
		return classUnknown
	}
}

// zipClass reads the two content markers used by ODF and OOXML containers.
// Both reads are bounded and the central directory is checked before parsing.
func zipClass(f *os.File) classHint {
	stat, err := f.Stat()
	if err != nil {
		return classUnknown
	}

	if !container.ZipWithinLimit(f, stat.Size()) {
		return classUnknown
	}

	r, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return classUnknown
	}

	var (
		mime      []byte
		types     []byte
		mimeSeen  bool
		typesSeen bool
	)

	for i, entry := range r.File {
		if i >= container.ZipMaxEntries {
			break
		}

		switch entry.Name {
		case "mimetype":
			if !mimeSeen {
				mimeSeen = true
				mime = readClassifyEntry(entry, maxClassifyMIMETypeBytes)
			}
		case "[Content_Types].xml":
			if !typesSeen {
				typesSeen = true
				types = readClassifyEntry(entry, maxClassifyContentTypes)
			}
		}

		if mimeSeen && typesSeen {
			break
		}
	}

	// ODF declares its type in a dedicated entry; prefer it when both markers
	// are present (a hybrid container is not a conversion input we guess about).
	if c := classFromMIMEType(mime); c != classUnknown {
		return c
	}
	return classFromContentTypes(types)
}

// readClassifyEntry reads at most limit bytes from one zip entry. An entry
// larger than the limit is rejected outright: a decisive marker truncated
// mid-token must not be mistaken for a match.
func readClassifyEntry(entry *zip.File, limit int64) []byte {
	if entry.UncompressedSize64 > uint64(limit) {
		return nil
	}

	rc, err := entry.Open()
	if err != nil {
		return nil
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, limit))
	if err != nil {
		return nil
	}
	return data
}

func classFromMIMEType(data []byte) classHint {
	switch strings.TrimSpace(string(data)) {
	case "application/vnd.oasis.opendocument.text":
		return classODFText
	case "application/vnd.oasis.opendocument.spreadsheet":
		return classODFSheet
	case "application/vnd.oasis.opendocument.presentation":
		return classODFImpress
	default:
		return classUnknown
	}
}

func classFromContentTypes(data []byte) classHint {
	s := string(data)
	switch {
	case strings.Contains(s, "wordprocessingml.document.main+xml"):
		return classOOXMLWord
	case strings.Contains(s, "spreadsheetml.sheet.main+xml"):
		return classOOXMLExcel
	case strings.Contains(s, "presentationml.presentation.main+xml"):
		return classOOXMLPPT
	default:
		return classUnknown
	}
}

// cfbClass walks a bounded CFB directory chain and matches well-known stream
// names. Matching names rather than the 8-byte magic alone keeps a corrupt OLE
// file from being classified as a specific application.
func cfbClass(f *os.File) classHint {
	stat, err := f.Stat()
	if err != nil {
		return classUnknown
	}

	size := stat.Size()
	if size < container.CFBHeaderSize {
		return classUnknown
	}

	hdr := make([]byte, container.CFBHeaderSize)
	if _, err := f.ReadAt(hdr, 0); err != nil {
		return classUnknown
	}

	sectorShift := binary.LittleEndian.Uint16(hdr[container.CFBSectorSizeOff:])
	if sectorShift < 9 || sectorShift > 12 {
		return classUnknown
	}

	sectorSize := 1 << sectorShift

	dirSector := binary.LittleEndian.Uint32(hdr[container.CFBDirSectorOff:])

	seen := 0
	for dirSector != container.CFBEndOfChain && dirSector != container.CFBFreeSector {
		// A hostile FAT loop must not spin forever.
		if seen >= maxClassifyDirSectors {
			return classUnknown
		}

		seen++

		off := (int64(dirSector) + 1) * int64(sectorSize)
		if off < 0 || off+int64(sectorSize) > size {
			return classUnknown
		}

		buf := make([]byte, sectorSize)
		if _, err := f.ReadAt(buf, off); err != nil {
			return classUnknown
		}

		for i := 0; i+container.CFBDirEntrySize <= len(buf); i += container.CFBDirEntrySize {
			entry := buf[i : i+container.CFBDirEntrySize]

			nameLen := binary.LittleEndian.Uint16(entry[container.CFBNameLenOff:])
			if nameLen == 0 || nameLen > container.CFBNameBufBytes {
				continue
			}

			switch container.DecodeCFBName(entry[:nameLen]) {
			case "WordDocument":
				return classOLEWord
			case "Workbook":
				return classOLEExcel
			case "PowerPoint Document":
				return classOLEPPT
			}
		}

		next, ok := container.NextCFBSector(f, hdr, size, sectorSize, dirSector)
		if !ok {
			return classUnknown
		}

		dirSector = next
	}
	return classUnknown
}

// hintFamily maps a content-class hint to its document family. Only the hint's
// suffix carries class information ("odf:text", "ooxml:word", "ole:excel", ...).
// An empty or unrecognized hint yields "" so callers can skip consistency
// checks instead of rejecting a document they cannot classify.
func hintFamily(hint string) string {
	switch {
	case strings.HasSuffix(hint, ":text"), strings.HasSuffix(hint, ":word"):
		return familyText
	case strings.HasSuffix(hint, ":spreadsheet"), strings.HasSuffix(hint, ":excel"):
		return familySpreadsheet
	case strings.HasSuffix(hint, ":presentation"), strings.HasSuffix(hint, ":powerpoint"), strings.HasSuffix(hint, ":ppt"):
		return familyPresentation
	default:
		return ""
	}
}

// serviceFamily maps an authoritative UNO service-name list to the document
// family it describes. The specific TextDocument marker wins over the more
// generic GenericTextDocument marker (JODConverter precedence); an
// unrecognized list yields "" so a service set without a known document marker
// is not treated as a mismatch.
func serviceFamily(services []string) string {
	switch {
	case slices.Contains(services, serviceTextDocument), slices.Contains(services, serviceGenericTextDocument):
		return familyText
	case slices.Contains(services, serviceSpreadsheetDocument):
		return familySpreadsheet
	case slices.Contains(services, servicePresentationDocument):
		return familyPresentation
	default:
		return ""
	}
}
