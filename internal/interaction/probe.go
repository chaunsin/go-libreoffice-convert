// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"os"
	"strings"
	"unicode/utf16"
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

	if head == oleCompoundFileMagic {
		return cfbHasEncryption(f)
	}

	if head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04 {
		return zipManifestEncrypted(f)
	}
	return false
}

var oleCompoundFileMagic = [8]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// CFB header fields needed to locate the directory chain (MS-CFB §2.2).
const (
	cfbHeaderSize    = 512
	cfbSectorSizeOff = 30
	cfbDirSectorOff  = 48
	cfbMiniCutoff    = 4096
	cfbDirEntrySize  = 128
	cfbNameLenOff    = 64
	cfbNameBufBytes  = 64 // UTF-16LE name, up to 32 UTF-16 code units incl. NUL
	cfbEndOfChain    = 0xFFFFFFFE
	cfbFreeSector    = 0xFFFFFFFF
)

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
	if size < cfbHeaderSize {
		return false
	}

	hdr := make([]byte, cfbHeaderSize)
	if _, err := f.ReadAt(hdr, 0); err != nil {
		return false
	}

	sectorShift := binary.LittleEndian.Uint16(hdr[cfbSectorSizeOff:])

	sectorSize := 1 << sectorShift
	if sectorShift < 9 || sectorShift > 12 || int64(sectorSize) > 4096 {
		return false
	}

	dirSector := binary.LittleEndian.Uint32(hdr[cfbDirSectorOff:])
	// Bound the walk: a hostile FAT loop must not spin forever. A directory
	// larger than 8 MiB of sectors is not a conversion artifact.
	const maxDirSectors = 8 << 20 / cfbDirEntrySize / 4

	seen := 0
	for dirSector != cfbEndOfChain && dirSector != cfbFreeSector {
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

		for i := 0; i+cfbDirEntrySize <= len(buf); i += cfbDirEntrySize {
			entry := buf[i : i+cfbDirEntrySize]

			nameLen := binary.LittleEndian.Uint16(entry[cfbNameLenOff:])
			if nameLen == 0 || nameLen > cfbNameBufBytes {
				continue
			}

			name := decodeCFBName(entry[:nameLen])
			if name == "EncryptionInfo" || name == "EncryptedPackage" {
				return true
			}
		}

		// The next directory sector is the FAT entry of dirSector. Locate the
		// FAT from the header and read one 32-bit link.
		next, ok := cfbNextSector(f, hdr, size, sectorSize, dirSector)
		if !ok {
			return false
		}

		dirSector = next
	}
	return false
}

// cfbNextSector reads the FAT link for one sector. Only the first FAT sector
// is consulted: a conversion-size CFB directory never needs FAT sectors beyond
// the first, and this bounds hostile parsing.
func cfbNextSector(f *os.File, hdr []byte, size int64, sectorSize int, sec uint32) (uint32, bool) {
	numFatSectors := binary.LittleEndian.Uint32(hdr[44:])
	if numFatSectors == 0 {
		return 0, false
	}

	firstFat := binary.LittleEndian.Uint32(hdr[76:])
	if firstFat >= cfbEndOfChain {
		return 0, false
	}

	// The FAT sector holds sectorSize/4 entries; sec indexes within it.
	entryOffset := int64(sec) * 4
	if entryOffset+4 > int64(sectorSize) {
		return 0, false
	}

	off := int64(firstFat+1)*int64(sectorSize) + entryOffset
	if off < 0 || off+4 > size {
		return 0, false
	}

	var link [4]byte
	if _, err := f.ReadAt(link[:], off); err != nil {
		return 0, false
	}
	return binary.LittleEndian.Uint32(link[:]), true
}

// decodeCFBName decodes a UTF-16LE directory entry name and strips the trailing
// NUL code unit.
func decodeCFBName(b []byte) string {
	if len(b) < 2 {
		return ""
	}

	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if u == 0 {
			break
		}

		units = append(units, u)
	}
	return string(utf16.Decode(units))
}

// Zip sniffing bounds, mirroring the engine's previous implementation so the
// M6a→M6c move is behavior-preserving for the ODF case.
const (
	probeMaxZipEntries     = 10000
	probeMaxCentralDirSize = 16 << 20
)

func zipManifestEncrypted(f *os.File) bool {
	stat, err := f.Stat()
	if err != nil {
		return false
	}

	if !zipWithinLimit(f, stat.Size()) {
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

func zipWithinLimit(f *os.File, size int64) bool {
	const eocdLen = 22
	if size < eocdLen {
		return false
	}

	tail := min(size, eocdLen+math.MaxUint16)

	buf := make([]byte, tail)
	if _, err := f.ReadAt(buf, size-tail); err != nil {
		return false
	}

	idx := bytes.LastIndex(buf, []byte("PK\x05\x06"))
	if idx < 0 || len(buf)-idx < eocdLen {
		return false
	}

	rec := buf[idx:]
	entries := binary.LittleEndian.Uint16(rec[10:])
	cdSize := binary.LittleEndian.Uint32(rec[12:])

	if entries == math.MaxUint16 {
		return false
	}
	return int(entries) <= probeMaxZipEntries && int64(cdSize) <= probeMaxCentralDirSize
}
