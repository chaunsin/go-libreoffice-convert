// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestFrameHeaderAndPayload(t *testing.T) {
	body := []byte("hello world")

	out := frame(body)
	defer releaseFrame(out)

	if len(out.data) != frameHeaderSize+len(body) {
		t.Fatalf("len = %d, want %d", len(out.data), frameHeaderSize+len(body))
	}

	if got := binary.BigEndian.Uint32(out.data[0:4]); got != uint32(len(body)) {
		t.Fatalf("body size = %d, want %d", got, len(body))
	}

	if got := binary.BigEndian.Uint32(out.data[4:8]); got != 1 {
		t.Fatalf("message count = %d, want 1", got)
	}

	if !bytes.Equal(out.data[frameHeaderSize:], body) {
		t.Fatalf("payload = %q, want %q", out.data[frameHeaderSize:], body)
	}
}

// TestFrameReuseCycles verifies that a released buffer can be acquired again
// and re-encoded correctly with a different payload (the hot-path reuse).
func TestFrameReuseCycles(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte("a"),
		[]byte(strings.Repeat("x", 512)),
		[]byte(""),
		[]byte("final"),
	} {
		out := frame(payload)
		if len(out.data) != frameHeaderSize+len(payload) {
			t.Fatalf("len = %d, want %d", len(out.data), frameHeaderSize+len(payload))
		}

		if got := binary.BigEndian.Uint32(out.data[0:4]); got != uint32(len(payload)) {
			t.Fatalf("body size = %d, want %d", got, len(payload))
		}

		if !bytes.Equal(out.data[frameHeaderSize:], payload) {
			t.Fatalf("payload mismatch for %d-byte body", len(payload))
		}

		releaseFrame(out)
	}
}

func BenchmarkFrame(b *testing.B) {
	body := make([]byte, 128)
	for range b.N {
		out := frame(body)
		releaseFrame(out)
	}
}
