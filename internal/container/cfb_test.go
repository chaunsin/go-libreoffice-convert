// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestOleMagic(t *testing.T) {
	want := []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
	if got := oleMagic[:]; !bytes.Equal(got, want) {
		t.Fatalf("oleMagic = %x, want %x", got, want)
	}
}

func TestDecodeCFBName(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{name: "empty", want: ""},
		{name: "single byte", in: []byte{0x41}, want: ""},
		{
			name: "ascii",
			in:   utf16LE("EncryptionInfo"),
			want: "EncryptionInfo",
		},
		{
			name: "nul terminated",
			in:   append(utf16LE("WordDocument"), 0, 0, 'X', 0),
			want: "WordDocument",
		},
		{
			name: "leading nul",
			in:   append([]byte{0, 0}, utf16LE("tail")...),
			want: "",
		},
		{
			name: "surrogate pair",
			in:   utf16LE("a💡b"),
			want: "a💡b",
		},
		{
			name: "truncated trailing unit",
			in:   append(utf16LE("abc"), 0xD8),
			want: "abc",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeCFBName(tc.in); got != tc.want {
				t.Errorf("DecodeCFBName(%x) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNextCFBSector(t *testing.T) {
	t.Run("valid links", func(t *testing.T) {
		f, hdr, size := cfbSectorFixture(t)

		got, ok := NextCFBSector(f, hdr, size, CFBHeaderSize, 0)
		if !ok || got != 2 {
			t.Fatalf("NextCFBSector(sec=0) = (%d, %v), want (2, true)", got, ok)
		}

		got, ok = NextCFBSector(f, hdr, size, CFBHeaderSize, 3)
		if !ok || got != CFBEndOfChain {
			t.Fatalf("NextCFBSector(sec=3) = (%d, %v), want (%d, true)", got, ok, uint32(CFBEndOfChain))
		}
	})

	t.Run("no FAT sectors", func(t *testing.T) {
		f, hdr, size := cfbSectorFixture(t)
		binary.LittleEndian.PutUint32(hdr[CFBNumFATOff:], 0)

		if _, ok := NextCFBSector(f, hdr, size, CFBHeaderSize, 0); ok {
			t.Fatal("zero FAT sectors accepted")
		}
	})

	t.Run("reserved first FAT sector", func(t *testing.T) {
		f, hdr, size := cfbSectorFixture(t)
		binary.LittleEndian.PutUint32(hdr[CFBFirstFATOff:], CFBEndOfChain)

		if _, ok := NextCFBSector(f, hdr, size, CFBHeaderSize, 0); ok {
			t.Fatal("end-of-chain first FAT sector accepted")
		}
	})

	t.Run("sector index past one FAT sector", func(t *testing.T) {
		f, hdr, size := cfbSectorFixture(t)

		if _, ok := NextCFBSector(f, hdr, size, CFBHeaderSize, CFBHeaderSize/4); ok {
			t.Fatal("sector index beyond the FAT sector accepted")
		}
	})

	t.Run("link outside file", func(t *testing.T) {
		f, hdr, _ := cfbSectorFixture(t)

		if _, ok := NextCFBSector(f, hdr, 1025, CFBHeaderSize, 3); ok {
			t.Fatal("link beyond declared file size accepted")
		}
	})

	t.Run("read error", func(t *testing.T) {
		f, hdr, size := cfbSectorFixture(t)
		if err := f.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}

		if _, ok := NextCFBSector(f, hdr, size, CFBHeaderSize, 0); ok {
			t.Fatal("read error reported as a valid link")
		}
	})
}

// cfbSectorFixture writes a minimal CFB image with a 512-byte header, one
// directory sector (sector 0) and one FAT sector (sector 1). The FAT maps
// sector 0 to 2 and sector 3 to the end-of-chain marker.
func cfbSectorFixture(t *testing.T) (*os.File, []byte, int64) {
	t.Helper()

	const firstFATSector = 1

	hdr := make([]byte, CFBHeaderSize)
	copy(hdr, oleMagic[:])
	binary.LittleEndian.PutUint16(hdr[CFBSectorSizeOff:], 9) // 512-byte sectors
	binary.LittleEndian.PutUint32(hdr[CFBNumFATOff:], 1)
	binary.LittleEndian.PutUint32(hdr[CFBDirSectorOff:], 0)
	binary.LittleEndian.PutUint32(hdr[CFBFirstFATOff:], firstFATSector)

	data := make([]byte, 3*CFBHeaderSize) // header + dir sector + FAT sector
	copy(data, hdr)

	fat := (firstFATSector + 1) * CFBHeaderSize // (1 + 1) * 512 == 1024
	binary.LittleEndian.PutUint32(data[fat+0*4:], 2)
	binary.LittleEndian.PutUint32(data[fat+3*4:], CFBEndOfChain)

	path := filepath.Join(t.TempDir(), "cfb.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}

	t.Cleanup(func() { _ = f.Close() })

	return f, hdr, int64(len(data))
}

// utf16LE encodes s into little-endian UTF-16 bytes using standard library utf16.Encode.
func utf16LE(s string) []byte {
	units := utf16.Encode([]rune(s))

	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}

	return out
}
