// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
)

// Bounds applied to untrusted ZIP containers before archive/zip walks the
// central directory. The classifier and the encryption probe use the same
// values so a container rejected by one is rejected by the other.
const (
	ZipMaxEntries        = 10000
	ZipMaxCentralDirSize = 16 << 20 // 16 MiB
)

// ZipWithinLimit reports whether the ZIP end-of-central-directory (EOCD)
// record at the end of f can be parsed within the shared bounds. It returns
// false for files shorter than an EOCD record, archives declaring more than
// ZipMaxEntries entries, central directories larger than ZipMaxCentralDirSize,
// and the ZIP64 sentinel entry count (0xFFFF), which needs a locator this
// bounded sniff deliberately does not follow.
func ZipWithinLimit(f *os.File, size int64) bool {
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
	return int(entries) <= ZipMaxEntries && int64(cdSize) <= ZipMaxCentralDirSize
}
