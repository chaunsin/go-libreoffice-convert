// Copyright (c) 2026-2027 chaunsin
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

	out, err := frame(body)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	defer out.release()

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
		out, err := frame(payload)
		if err != nil {
			t.Fatalf("frame: %v", err)
		}

		if len(out.data) != frameHeaderSize+len(payload) {
			t.Fatalf("len = %d, want %d", len(out.data), frameHeaderSize+len(payload))
		}

		if got := binary.BigEndian.Uint32(out.data[0:4]); got != uint32(len(payload)) {
			t.Fatalf("body size = %d, want %d", got, len(payload))
		}

		if !bytes.Equal(out.data[frameHeaderSize:], payload) {
			t.Fatalf("payload mismatch for %d-byte body", len(payload))
		}

		out.release()
	}
}

func TestFrameRejectsOversizedBodyAndDropsLargePoolBuffer(t *testing.T) {
	oversized := make([]byte, maxBlockSize+1)
	if _, err := frame(oversized); err == nil {
		t.Fatal("frame(>maxBlockSize) accepted, want error")
	}

	const largeCap = maxPooledFrameCap + 1234
	(&frameBuf{data: make([]byte, 0, largeCap)}).release()
	(*frameBuf)(nil).release()

	got, err := frame([]byte("small"))
	if err != nil {
		t.Fatalf("frame(small): %v", err)
	}
	defer got.release()

	if cap(got.data) == largeCap {
		t.Fatalf("frameBuf.release pooled oversized buffer with cap %d > %d", cap(got.data), maxPooledFrameCap)
	}
}

func BenchmarkFrame(b *testing.B) {
	body := make([]byte, 128)
	for b.Loop() {
		out, err := frame(body)
		if err != nil {
			b.Fatal(err)
		}

		out.release()
	}
}

func TestFrameHeader(t *testing.T) {
	body := []byte{1, 2, 3}

	out, err := frame(body)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	defer out.release()

	if len(out.data) != 11 {
		t.Fatalf("frame length = %d, want 11", len(out.data))
	}

	if got := binary.BigEndian.Uint32(out.data[0:4]); got != 3 {
		t.Fatalf("block size = %d, want 3", got)
	}

	if got := binary.BigEndian.Uint32(out.data[4:8]); got != 1 {
		t.Fatalf("message count = %d, want 1", got)
	}

	if !bytes.Equal(out.data[8:], body) {
		t.Fatalf("body = %v, want %v", out.data[8:], body)
	}
}
