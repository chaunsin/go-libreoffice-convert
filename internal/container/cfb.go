// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package container provides bounded, stdlib-only sniffing of OLE2 Compound
// File Binary (CFB) and ZIP containers, including the encryption probe
// (ProbeEncrypted) and the document classifier (Classify). Both share the
// same limits and parsing skeletons for untrusted input.
package container

import (
	"encoding/binary"
	"os"
	"unicode/utf16"
)

// OleMagic is the 8-byte signature at the start of every OLE2 Compound File
// Binary (MS-CFB §2.2). It is shared by the classifier and the encryption
// probe; neither decides document type or encryption from the magic alone.
var OleMagic = [8]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// CFB header fields needed to locate the directory chain (MS-CFB §2.2).
// Callers that read a header must first check that len(hdr) >= CFBHeaderSize.
const (
	CFBHeaderSize    = 512
	CFBSectorSizeOff = 30
	CFBDirSectorOff  = 48
	CFBNumFATOff     = 44
	CFBFirstFATOff   = 76
	CFBDirEntrySize  = 128
	CFBNameLenOff    = 64
	CFBNameBufBytes  = 64 // UTF-16LE name, up to 32 code units including NUL.
	CFBEndOfChain    = 0xFFFFFFFE
	CFBFreeSector    = 0xFFFFFFFF
)

// DecodeCFBName decodes a UTF-16LE CFB directory entry name, stopping at the
// first NUL code unit (the standard terminator in a 64-byte name buffer).
// Malformed short buffers decode to an empty string.
func DecodeCFBName(b []byte) string {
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

// NextCFBSector reads the FAT link for one sector from the first FAT sector.
// Only the first FAT sector is consulted: a conversion-size CFB directory
// cannot need more, and this bounds the walk on crafted input. The caller must
// have validated hdr (at least CFBHeaderSize bytes) and the sector size.
func NextCFBSector(f *os.File, hdr []byte, size int64, sectorSize int, sec uint32) (uint32, bool) {
	if binary.LittleEndian.Uint32(hdr[CFBNumFATOff:]) == 0 {
		return 0, false
	}

	firstFAT := binary.LittleEndian.Uint32(hdr[CFBFirstFATOff:])
	if firstFAT >= CFBEndOfChain {
		return 0, false
	}

	entryOff := int64(sec) * 4
	if entryOff+4 > int64(sectorSize) {
		return 0, false
	}

	off := (int64(firstFAT)+1)*int64(sectorSize) + entryOff
	if off < 0 || off+4 > size {
		return 0, false
	}

	var link [4]byte
	if _, err := f.ReadAt(link[:], off); err != nil {
		return 0, false
	}
	return binary.LittleEndian.Uint32(link[:]), true
}

const (
	// maxCFBSectorSize is the largest sector this bounded walk accepts. It is
	// the CFB mini-stream cutoff (MS-CFB §2.2); sectorShift 12 yields 4096.
	maxCFBSectorSize = 4096
	// maxCFBDirSectors bounds the directory-chain walk so a hostile FAT loop
	// cannot spin forever. 8 MiB of directory sectors is not a conversion
	// artifact (8<<20 / CFBDirEntrySize / 4).
	maxCFBDirSectors = 8 << 20 / CFBDirEntrySize / 4
)

// walkCFBDirectory walks the bounded CFB directory chain, calling visit for
// every named entry. visit returns false to stop early (a match was found).
// Malformed input or excessive bounds simply end the walk; callers capture
// matches in the closure and need no status from the walk itself. Both
// ProbeEncrypted and Classify use it so the untrusted-input limits have a
// single source of truth (D22).
func walkCFBDirectory(f *os.File, visit func(name string) bool) {
	stat, err := f.Stat()
	if err != nil {
		return
	}

	size := stat.Size()
	if size < CFBHeaderSize {
		return
	}

	hdr := make([]byte, CFBHeaderSize)
	if _, err := f.ReadAt(hdr, 0); err != nil {
		return
	}

	sectorShift := binary.LittleEndian.Uint16(hdr[CFBSectorSizeOff:])

	sectorSize := 1 << sectorShift
	if sectorShift < 9 || sectorShift > 12 || int64(sectorSize) > maxCFBSectorSize {
		return
	}

	dirSector := binary.LittleEndian.Uint32(hdr[CFBDirSectorOff:])

	seen := 0
	for dirSector != CFBEndOfChain && dirSector != CFBFreeSector {
		// The original interaction probe visited up to maxCFBDirSectors+1 sectors
		// (it checked seen > bound at the top). Keep that bound so a match in the
		// last sector is not lost (D22 review follow-up).
		if seen > maxCFBDirSectors {
			return
		}

		seen++

		off := int64(dirSector+1) * int64(sectorSize)
		if off < 0 || off+int64(sectorSize) > size {
			return
		}

		buf := make([]byte, sectorSize)
		if _, err := f.ReadAt(buf, off); err != nil {
			return
		}

		for i := 0; i+CFBDirEntrySize <= len(buf); i += CFBDirEntrySize {
			entry := buf[i : i+CFBDirEntrySize]

			nameLen := binary.LittleEndian.Uint16(entry[CFBNameLenOff:])
			if nameLen == 0 || nameLen > CFBNameBufBytes {
				continue
			}

			if !visit(DecodeCFBName(entry[:nameLen])) {
				return
			}
		}

		next, ok := NextCFBSector(f, hdr, size, sectorSize, dirSector)
		if !ok {
			return
		}

		dirSector = next
	}
}
