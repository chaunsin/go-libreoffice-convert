// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
)

// oleCompoundFileMagic is the OLE2 Compound File Binary signature. It is kept
// only as a test fixture seed; the decision path no longer treats the bare
// magic as encryption evidence (a legacy .doc shares it — SPEC M6c).
var oleCompoundFileMagic = [8]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// sniffEncryptedEvidence is the engine-side adapter over the capability
// layer's bounded container probe. The OLE2 8-byte magic check was removed: a
// legacy .doc is also an OLE compound file, so magic alone misclassified a
// corrupt .doc as encrypted (SPEC M6c / FR-26.4 / AC-038). The probe matches
// CFB directory stream names (EncryptionInfo/EncryptedPackage) and the ODF
// manifest encryption-data declaration with the same size bounds as before.
func sniffEncryptedEvidence(path string) bool {
	return interaction.ProbeEncrypted(path)
}

// Size bounds exercised by the engine's sniff tests; the probe in
// interaction/probe.go uses identical values.
const (
	sniffMaxZipEntries     = 10000
	sniffMaxCentralDirSize = 16 << 20
)

// zipWithinSniffLimit reads the End Of Central Directory record and reports
// whether the central directory is small enough to parse safely, capping both
// the entry count and the directory byte size. It mirrors the probe's bound and
// is retained here so the bound has a directly testable engine-local helper.
func zipWithinSniffLimit(f *os.File, size int64) bool {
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
	return int(entries) <= sniffMaxZipEntries && int64(cdSize) <= sniffMaxCentralDirSize
}
