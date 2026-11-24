// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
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

// openBoundedZip validates f's central directory against the shared bounds and
// returns a reader. Both ProbeEncrypted and Classify use it so a container
// rejected by one is rejected by the other (D22).
func openBoundedZip(f *os.File) (*zip.Reader, bool) {
	stat, err := f.Stat()
	if err != nil {
		return nil, false
	}

	if !ZipWithinLimit(f, stat.Size()) {
		return nil, false
	}

	r, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return nil, false
	}
	return r, true
}

// readEntryPrefix reads at most limit bytes from one entry, ignoring its declared
// size. Memory stays bounded by the bytes actually read. This is the probe's
// contract: a manifest larger than the limit whose decisive marker sits in the
// first limit bytes must still be detected (AC-033 / FR-26.4).
func readEntryPrefix(entry *zip.File, limit int64) []byte {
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

// readBoundedEntry reads at most limit bytes from one entry but rejects an entry
// whose declared size already exceeds the limit. The classifier uses it so a
// decisive marker truncated mid-token is never mistaken for a match. The probe
// deliberately uses readEntryPrefix instead: for encryption evidence an
// oversized manifest with an early marker is a true positive, not noise.
func readBoundedEntry(entry *zip.File, limit int64) []byte {
	if entry.UncompressedSize64 > uint64(limit) {
		return nil
	}
	return readEntryPrefix(entry, limit)
}
