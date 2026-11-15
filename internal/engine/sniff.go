// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"strings"
)

// errEncryptedEvidence marks a null load result whose source container
// carries structural encryption evidence (sniffEncryptedEvidence), which
// codeOf maps to ErrEncryptedDocument. Without it a null load maps to ErrIO:
// LibreOffice aborts both password prompts and unrecognizable content with a
// null component reference (verified against 26.8.3.1).
var errEncryptedEvidence = errors.New("converter: source carries encryption evidence")

// oleCompoundFileMagic is the OLE2 Compound File Binary signature. ECMA-376
// password-encrypted OOXML packages are stored as OLE compound files holding
// an EncryptedPackage stream.
var oleCompoundFileMagic = [8]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// sniffEncryptedEvidence reports whether the file's storage shape proves an
// encrypted office document. The runtime answers both password prompts and
// unrecognizable content with a null component reference, and without an
// InteractionHandler (FR-03: headless, never interact) the client cannot ask
// it why — so the container format is inspected instead.
//
// Two shapes carry encryption evidence:
//   - OOXML encrypted packages: an OLE2 Compound File Binary header.
//   - ODF encrypted documents: a zip whose META-INF/manifest.xml declares
//     manifest:encryption-data.
//
// A legacy .doc (also an OLE compound file) that fails to load for other
// reasons is therefore reported as encrypted; that is the documented
// limitation of content-based disambiguation without runtime interaction.
func sniffEncryptedEvidence(path string) bool {
	f, err := os.Open(path) //nolint:gosec // path is the validated request source or a converter-staged file
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return false
	}

	if head == oleCompoundFileMagic {
		return true
	}

	if head[0] != 'P' || head[1] != 'K' || head[2] != 0x03 || head[3] != 0x04 {
		return false
	}

	return zipManifestEncrypted(f)
}

// zipManifestEncrypted reports whether the zip stream of f contains a
// META-INF/manifest.xml with an ODF encryption declaration. os.File.ReadAt
// ignores the current offset, so the ReadFull above does not disturb it.
func zipManifestEncrypted(f *os.File) bool {
	stat, err := f.Stat()
	if err != nil {
		return false
	}

	r, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return false
	}

	for _, entry := range r.File {
		if entry.Name != "META-INF/manifest.xml" {
			continue
		}

		return manifestEncrypted(entry)
	}

	return false
}

// manifestEncrypted reads the zip entry's content and reports whether the
// manifest declares an ODF encryption-data element.
func manifestEncrypted(entry *zip.File) bool {
	rc, err := entry.Open()
	if err != nil {
		return false
	}

	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil {
		return false
	}

	return strings.Contains(string(data), "encryption-data")
}
