// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"io"
	"os"
	"strings"
)

// ProbeEncrypted inspects a source file's storage shape for encryption
// evidence. It replaces the engine's old OLE2 8-byte magic check: a legacy
// .doc is also an OLE2 compound file, so the magic alone misclassified a
// corrupt .doc as encrypted (SPEC M6c / FR-26.4 / AC-038).
//
// Two shapes are recognized:
//   - OLE2 Compound File Binary whose directory contains an "EncryptionInfo"
//     stream (the ECMA-376 encrypted-OOXML marker) or "EncryptedPackage".
//   - ODF zip whose META-INF/manifest.xml declares encryption-data.
//
// Both checks are bounded: an oversized or malformed container is reported as
// "not encrypted" rather than risking OOM, so the failure classifies as IO.
func ProbeEncrypted(path string) bool {
	f, err := os.Open(path) //nolint:gosec // path is a validated request source or staged file
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	var head [8]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return false
	}

	switch {
	case head == OleMagic:
		return cfbHasEncryption(f)
	case head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04:
		return zipManifestEncrypted(f)
	default:
		return false
	}
}

// cfbHasEncryption walks the bounded CFB directory chain and reports whether
// any entry is EncryptionInfo or EncryptedPackage. Matching names (not the
// 8-byte magic) is what avoids the legacy .doc false positive.
func cfbHasEncryption(f *os.File) bool {
	found := false

	walkCFBDirectory(f, func(name string) bool {
		if name == "EncryptionInfo" || name == "EncryptedPackage" {
			found = true
			return false
		}
		return true
	})
	return found
}

// maxManifestBytes bounds the encryption-data scan of an ODF manifest. It is
// intentionally larger than the classifier's marker bounds: the manifest is a
// whole XML document, not a single decisive token.
const maxManifestBytes = 1 << 20

func zipManifestEncrypted(f *os.File) bool {
	r, ok := openBoundedZip(f)
	if !ok {
		return false
	}

	for _, entry := range r.File {
		if entry.Name != "META-INF/manifest.xml" {
			continue
		}

		data := readEntryPrefix(entry, maxManifestBytes)
		return strings.Contains(string(data), "encryption-data")
	}
	return false
}
