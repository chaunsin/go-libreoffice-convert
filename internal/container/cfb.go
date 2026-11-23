// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package container provides bounded, stdlib-only helpers for sniffing OLE2
// Compound File Binary (CFB) and ZIP containers. The document classifier and
// the encryption probe share it so both apply identical limits and parsing
// semantics to untrusted input.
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
