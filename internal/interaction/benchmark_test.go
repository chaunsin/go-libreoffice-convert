// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

// W8 / SPEC §8.1 formal benchmarks. Run with:
//
//	go test ./internal/interaction -run '^$' -bench . -benchmem -count=3
//
// These measure the bounded CFB/ODF probe (FR-26.4 memory ceiling) and the
// per-task handler allocation budget. They need no running LibreOffice.

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func odfFixture(encrypted bool) []byte { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, _ := zw.Create("META-INF/manifest.xml")
	if encrypted {
		_, _ = w.Write([]byte(`<manifest:file-entry encryption-data="x"/>`))
	} else {
		_, _ = w.Write([]byte(`<manifest:file-entry manifest:full-path="/"/>`))
	}

	w2, _ := zw.Create("content.xml")
	_, _ = w2.Write([]byte("<office:document/>"))
	_ = zw.Close()
	return buf.Bytes()
}

func benchFixture(b *testing.B, data []byte, ext string) string { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	b.Helper()

	path := filepath.Join(b.TempDir(), "fixture"+ext)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}

// BenchmarkProbeEncrypted reports the allocation ceiling of the degradation
// probe. The CFB path allocates one fixed-size header buffer plus one sector
// buffer per visited directory sector; the ODF path uses archive/zip's reader.
func BenchmarkProbeEncrypted(b *testing.B) {
	truncated := cfbFixture("EncryptionInfo")[:512] // header only: no directory
	cases := []struct {
		name string
		data []byte
		ext  string
	}{
		{"cfb_encryption_info", cfbFixture("EncryptionInfo"), ".doc"},
		{"cfb_plain_legacy_doc", cfbFixture("WordDocument"), ".doc"},
		{"cfb_truncated", truncated, ".doc"},
		{"odf_encrypted", odfFixture(true), ".odt"},
		{"odf_plain", odfFixture(false), ".odt"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			path := benchFixture(b, tc.data, tc.ext)
			b.ReportAllocs()
			b.ResetTimer()

			for range b.N {
				ProbeEncrypted(path)
			}
		})
	}
}

// BenchmarkInteractionPerTask measures the heap cost of one task's interaction
// lifecycle: construction, one callback, deferred reply, and shutdown. The
// SPEC §8.1 budget is <= 16 KiB per task.
func BenchmarkInteractionPerTask(b *testing.B) {
	call := &urp.IncomingCall{
		TID:        "bench-tid",
		OID:        "exported",
		Iface:      uno.XInteractionHandler,
		Method:     uno.Handle,
		FunctionID: 3,
		Args:       []any{urp.Interface{OID: "req", Type: uno.XInteractionRequest}},
	}

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}

		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		if _, err := h.Handle(call); err != nil {
			b.Fatal(err)
		}

		<-sc.replies
		h.Close()
	}
}

// BenchmarkInteractionConstruction isolates the per-task construction cost from
// the callback path, so the report can separate fixed and per-callback costs.
func BenchmarkInteractionConstruction(b *testing.B) {
	sc := &scriptedCaller{replies: make(chan replyCall, 4)}

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		h.Close()
	}
}
