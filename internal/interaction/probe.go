// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"os"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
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

	if head == container.OleMagic {
		return cfbHasEncryption(f)
	}

	if head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04 {
		return zipManifestEncrypted(f)
	}
	return false
}

// cfbMiniCutoff is the CFB mini-stream cutoff (MS-CFB §2.2); it bounds the
// sector sizes this probe accepts. CFB header offsets and directory parsing
// are shared with the classifier via internal/container.
const cfbMiniCutoff = 4096

// cfbHasEncryption walks the CFB directory chain and reports whether any
// directory entry name is EncryptionInfo or EncryptedPackage. Directory entry
// names are UTF-16LE; matching them (not the 8-byte magic) is what avoids the
// legacy .doc false positive.
func cfbHasEncryption(f *os.File) bool {
	stat, err := f.Stat()
	if err != nil {
		return false
	}

	size := stat.Size()
	if size < container.CFBHeaderSize {
		return false
	}

	hdr := make([]byte, container.CFBHeaderSize)
	if _, err := f.ReadAt(hdr, 0); err != nil {
		return false
	}

	sectorShift := binary.LittleEndian.Uint16(hdr[container.CFBSectorSizeOff:])

	sectorSize := 1 << sectorShift
	if sectorShift < 9 || sectorShift > 12 || int64(sectorSize) > cfbMiniCutoff {
		return false
	}

	dirSector := binary.LittleEndian.Uint32(hdr[container.CFBDirSectorOff:])
	// Bound the walk: a hostile FAT loop must not spin forever. A directory
	// larger than 8 MiB of sectors is not a conversion artifact.
	const maxDirSectors = 8 << 20 / container.CFBDirEntrySize / 4

	seen := 0
	for dirSector != container.CFBEndOfChain && dirSector != container.CFBFreeSector {
		if seen > maxDirSectors {
			return false
		}

		seen++

		off := int64(dirSector+1) * int64(sectorSize)
		if off < 0 || off+int64(sectorSize) > size {
			return false
		}

		buf := make([]byte, sectorSize)
		if _, err := f.ReadAt(buf, off); err != nil {
			return false
		}

		for i := 0; i+container.CFBDirEntrySize <= len(buf); i += container.CFBDirEntrySize {
			entry := buf[i : i+container.CFBDirEntrySize]

			nameLen := binary.LittleEndian.Uint16(entry[container.CFBNameLenOff:])
			if nameLen == 0 || nameLen > container.CFBNameBufBytes {
				continue
			}

			name := container.DecodeCFBName(entry[:nameLen])
			if name == "EncryptionInfo" || name == "EncryptedPackage" {
				return true
			}
		}

		// The next directory sector is the FAT entry of dirSector. The shared
		// helper locates the first FAT sector and reads one 32-bit link.
		next, ok := container.NextCFBSector(f, hdr, size, sectorSize, dirSector)
		if !ok {
			return false
		}

		dirSector = next
	}
	return false
}

func zipManifestEncrypted(f *os.File) bool {
	stat, err := f.Stat()
	if err != nil {
		return false
	}

	if !container.ZipWithinLimit(f, stat.Size()) {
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

		rc, err := entry.Open()
		if err != nil {
			return false
		}

		data, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		_ = rc.Close()

		if err != nil {
			return false
		}
		return strings.Contains(string(data), "encryption-data")
	}
	return false
}
