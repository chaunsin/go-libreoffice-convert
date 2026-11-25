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
	zipMaxEntries        = 10000
	zipMaxCentralDirSize = 16 << 20 // 16 MiB
)

// zipWithinLimit reports whether the ZIP end-of-central-directory (EOCD)
// record at the end of f can be parsed within the shared bounds. It returns
// false for files shorter than an EOCD record, archives declaring more than
// zipMaxEntries entries, central directories larger than zipMaxCentralDirSize,
// and the ZIP64 sentinel entry count (0xFFFF), which needs a locator this
// bounded sniff deliberately does not follow.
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
	return int(entries) <= zipMaxEntries && int64(cdSize) <= zipMaxCentralDirSize
}

// openBoundedZip validates f's central directory against the shared bounds and
// returns a reader. Both ProbeEncrypted and Classify use it so a container
// rejected by one is rejected by the other (D22).
func openBoundedZip(f *os.File) (*zip.Reader, bool) {
	stat, err := f.Stat()
	if err != nil {
		return nil, false
	}

	if !zipWithinLimit(f, stat.Size()) {
		return nil, false
	}

	r, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return nil, false
	}

	if len(r.File) > zipMaxEntries {
		return nil, false
	}
	return r, true
}

func readZipEntry(entry *zip.File, readCap int64) []byte {
	if readCap < 0 {
		return nil
	}

	rc, err := entry.Open()
	if err != nil {
		return nil
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, readCap))
	if err != nil {
		return nil
	}
	return data
}

// readEntryPrefix reads at most limit bytes from one entry, ignoring its declared
// size. Memory stays bounded by the bytes actually read. This is the probe's
// contract: a manifest larger than the limit whose decisive marker sits in the
// first limit bytes must still be detected (AC-033 / FR-26.4).
func readEntryPrefix(entry *zip.File, limit int64) []byte {
	return readZipEntry(entry, limit)
}

// readBoundedEntry reads at most limit bytes from one entry, rejecting both
// entries whose declared size exceeds limit and entries whose actual decompressed
// stream exceeds limit (reading up to limit+1 bytes to detect spoofed headers).
// The classifier uses it so a decisive marker truncated mid-token is never
// mistaken for a match.
func readBoundedEntry(entry *zip.File, limit int64) []byte {
	if limit < 0 || entry.UncompressedSize64 > uint64(limit) {
		return nil
	}

	data := readZipEntry(entry, limit+1)
	if int64(len(data)) > limit {
		return nil
	}
	return data
}
