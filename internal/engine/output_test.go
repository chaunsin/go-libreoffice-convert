// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateOutput(t *testing.T) {
	c := &Converter{opts: defaultOptions()}

	write := func(t *testing.T, dir, name, content string) string {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		return path
	}

	t.Run("pdf signature accepted", func(t *testing.T) {
		dir := t.TempDir()
		path := write(t, dir, "out.pdf", "%PDF-1.7 rest")

		size, validated, err := c.validateOutput(path, "pdf")
		if err != nil || !validated {
			t.Fatalf("size=%d validated=%v err=%v", size, validated, err)
		}

		if size != int64(len("%PDF-1.7 rest")) {
			t.Fatalf("size = %d", size)
		}
	})

	t.Run("pdf signature mismatch rejected", func(t *testing.T) {
		dir := t.TempDir()

		path := write(t, dir, "out.pdf", "NOT-A-PDF")
		if _, _, err := c.validateOutput(path, "pdf"); err == nil {
			t.Fatal("wrong signature accepted")
		}
	})

	t.Run("ooxml and odf signatures", func(t *testing.T) {
		dir := t.TempDir()
		for _, format := range []string{"docx", "xlsx", "pptx", "odt"} {
			path := write(t, dir, "out."+format, "PK\x03\x04rest")
			if _, validated, err := c.validateOutput(path, format); err != nil || !validated {
				t.Fatalf("%s: validated=%v err=%v", format, validated, err)
			}
		}
	})

	t.Run("unregistered format degrades", func(t *testing.T) {
		dir := t.TempDir()
		path := write(t, dir, "out.xyz", "whatever")

		size, validated, err := c.validateOutput(path, "xyz")
		if err != nil || validated {
			t.Fatalf("degraded format must pass with validated=false; got err=%v validated=%v", err, validated)
		}

		if size != int64(len("whatever")) {
			t.Fatalf("size = %d", size)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		if _, _, err := c.validateOutput(filepath.Join(t.TempDir(), "gone.pdf"), "pdf"); err == nil {
			t.Fatal("missing export accepted")
		}
	})

	t.Run("empty file", func(t *testing.T) {
		dir := t.TempDir()

		path := write(t, dir, "empty.pdf", "")
		if _, _, err := c.validateOutput(path, "pdf"); err == nil {
			t.Fatal("empty export accepted")
		}
	})

	t.Run("output size cap", func(t *testing.T) {
		dir := t.TempDir()
		path := write(t, dir, "big.pdf", "%PDF-too big")

		c.opts.Limits.MaxOutputSize = 5
		if _, _, err := c.validateOutput(path, "pdf"); err == nil {
			t.Fatal("oversized export accepted")
		}
	})
}

func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "final.pdf")

	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatalf("seed dst: %v", err)
	}

	tmp := filepath.Join(dir, "final.pdf.tmp-abc")
	if err := os.WriteFile(tmp, []byte("%PDF-new"), 0o600); err != nil {
		t.Fatalf("seed tmp: %v", err)
	}

	if err := replaceFile(tmp, dst); err != nil {
		t.Fatalf("replaceFile: %v", err)
	}

	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "%PDF-new" {
		t.Fatalf("dst = %q err=%v", data, err)
	}

	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("temp file survived: %v", err)
	}
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "in")
	if err := os.WriteFile(src, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var out []byte

	n, err := copyFile(sliceWriter{&out}, src, 7)
	if err != nil || n != 100 || len(out) != 100 {
		t.Fatalf("n=%d len=%d err=%v", n, len(out), err)
	}
}

type sliceWriter struct{ b *[]byte }

func (w sliceWriter) Write(p []byte) (int, error) {
	*w.b = append(*w.b, p...)
	return len(p), nil
}
