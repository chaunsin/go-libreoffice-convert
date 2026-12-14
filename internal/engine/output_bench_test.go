// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkCopyExport(b *testing.B) {
	path := filepath.Join(b.TempDir(), "pdf")
	if err := os.WriteFile(path, make([]byte, 64<<10), 0o600); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()

	for b.Loop() {
		n, err := copyFile(b.Context(), io.Discard, path, DefaultStreamBufferSize)
		if n != 64<<10 || err != nil {
			b.Fatal(n, err)
		}
	}
}
