// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

// W8 / SPEC §8.1 formal benchmarks. Run with:
//
//	go test ./internal/interaction -run '^$' -bench . -benchmem -count=3
//
// These measure the per-task handler allocation budget. The bounded CFB/ODF
// probe benchmark (FR-26.4 memory ceiling) lives with the probe itself in
// internal/container. They need no running LibreOffice.

import (
	"context"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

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
		Args:       []any{unotype.Interface{OID: "req", Type: uno.XInteractionRequest}},
	}

	b.ReportAllocs()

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

	for b.Loop() {
		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		h.Close()
	}
}
