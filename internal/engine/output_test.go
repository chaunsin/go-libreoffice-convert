// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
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

		lc := &Converter{opts: defaultOptions()}
		lc.opts.Limits.MaxOutputSize = 5

		if _, _, err := lc.validateOutput(path, "pdf"); err == nil {
			t.Fatal("oversized export accepted")
		}
	})

	t.Run("directory rejected as not regular file", func(t *testing.T) {
		dir := t.TempDir()

		subDir := filepath.Join(dir, "sub")
		if err := os.Mkdir(subDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}

		if _, _, err := c.validateOutput(subDir, "pdf"); !errors.Is(err, ErrOutputInvalid) {
			t.Fatalf("directory output err = %v, want ErrOutputInvalid", err)
		}
	})

	t.Run("truncated file shorter than magic signature", func(t *testing.T) {
		dir := t.TempDir()
		// "%PDF-" is 5 bytes, write 2 bytes
		path := write(t, dir, "short.pdf", "%P")
		if _, _, err := c.validateOutput(path, "pdf"); !errors.Is(err, ErrOutputInvalid) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("truncated signature err = %v, want output-invalid and unexpected-eof", err)
		}
	})

	t.Run("remaining registered formats", func(t *testing.T) {
		dir := t.TempDir()
		c := &Converter{opts: defaultOptions()}

		for _, format := range []string{"ods", "odp", "odg"} {
			path := write(t, dir, "out."+format, "PK\x03\x04rest")

			size, validated, err := c.validateOutput(path, format)
			if err != nil || !validated {
				t.Fatalf("%s: validated=%v err=%v", format, validated, err)
			}

			if size != int64(len("PK\x03\x04rest")) {
				t.Fatalf("%s: size = %d", format, size)
			}

			// Signature mismatch
			badPath := write(t, dir, "bad."+format, "NOT-ZIP-MAGIC")
			if _, _, err := c.validateOutput(badPath, format); !errors.Is(err, ErrOutputInvalid) {
				t.Fatalf("%s: mismatch err = %v, want ErrOutputInvalid", format, err)
			}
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

	var out sliceWriter

	n, err := copyFile(context.Background(), &out, src, 7)
	if err != nil || n != 100 || len(out.data) != 100 || out.largest > 7 {
		t.Fatalf("n=%d len=%d largest write=%d err=%v", n, len(out.data), out.largest, err)
	}
}

func TestWatchExportAbortsOversized(t *testing.T) {
	dir := t.TempDir()
	c := watchConv(dir, 1<<20, 10)

	path := filepath.Join(dir, "export.pdf")
	if err := os.WriteFile(path, []byte("%PDF-"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watch := c.watchExport(ctx, cancel, path, 0)

	// Grow the file past the cap as LibreOffice would during storeToURL.
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("grow: %v", err)
	}

	select {
	case res := <-watch:
		if !errors.Is(res.err, ErrOutputInvalid) {
			t.Fatalf("err = %v, want ErrOutputInvalid", res.err)
		}

		if ctx.Err() == nil {
			t.Fatal("oversized export did not cancel the export context")
		}

		c.temp.release(res.held)
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not abort the oversized export")
	}
}

func TestWatchExportAbortsOverQuota(t *testing.T) {
	dir := t.TempDir()
	c := watchConv(dir, 50, 0) // no size cap; the staging quota is the bound

	// Another task already holds most of the quota.
	if err := c.temp.reserve(context.Background(), 40); err != nil {
		t.Fatalf("pre-reserve: %v", err)
	}

	path := filepath.Join(dir, "export.pdf")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watch := c.watchExport(ctx, cancel, path, 0)

	select {
	case res := <-watch:
		if !errors.Is(res.err, ErrIO) {
			t.Fatalf("err = %v, want ErrIO (quota)", res.err)
		}

		if ctx.Err() == nil {
			t.Fatal("over-quota export did not cancel the export context")
		}

		c.temp.release(res.held)
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not abort the over-quota export")
	}

	c.temp.release(40)

	if got := c.temp.liveBytes(); got != 0 {
		t.Fatalf("liveBytes = %d after release, want 0", got)
	}
}

func TestWatchExportChargesQuota(t *testing.T) {
	dir := t.TempDir()
	c := watchConv(dir, 1<<20, 0)

	path := filepath.Join(dir, "export.pdf")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watch := c.watchExport(ctx, cancel, path, 0)

	// The export temp must be charged against the staging quota while it grows.
	waitFor(t, 3*time.Second, "export quota charge", func() bool {
		return c.temp.liveBytes() == 100
	})

	cancel()

	res := <-watch
	if res.err != nil {
		t.Fatalf("watchdog aborted a within-quota export: %v", res.err)
	}

	if res.held != 100 {
		t.Fatalf("held = %d, want 100", res.held)
	}

	c.temp.release(res.held)

	if got := c.temp.liveBytes(); got != 0 {
		t.Fatalf("liveBytes = %d after release, want 0", got)
	}
}

// TestCopyFileHungWriterReleasesOnCancel verifies C-L3: a hung
// DestinationWriter cannot hold the task past its deadline.
func TestCopyFileHungWriterReleasesOnCancel(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "in")
	if err := os.WriteFile(src, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	w := newBlockWriter()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := copyFile(ctx, w, src, 7)
		done <- err
	}()

	select {
	case <-w.started:
	case <-time.After(3 * time.Second):
		t.Fatal("copy did not enter writer")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("copyFile did not return promptly on cancel with a hung writer")
	}

	// Unblock the writer so the abandoned copy goroutine can finish.
	close(w.release)
}

func TestFinalizeOutputWriter(t *testing.T) {
	c := &Converter{opts: defaultOptions()}
	dir := t.TempDir()

	tmp := filepath.Join(dir, "temp.pdf")
	if err := os.WriteFile(tmp, []byte("streamed data"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	var buf bytes.Buffer
	if err := c.finalizeOutput(context.Background(), tmp, "", &buf, true, nil); err != nil {
		t.Fatalf("finalizeOutput writer: %v", err)
	}

	if buf.String() != "streamed data" {
		t.Fatalf("buffer got %q, want 'streamed data'", buf.String())
	}

	// Failure case: missing temp file
	if err := c.finalizeOutput(context.Background(), filepath.Join(dir, "nonexistent"), "", &buf, true, nil); err == nil {
		t.Fatal("finalizeOutput expected error for nonexistent temp file, got nil")
	}
}

func TestFinalizeOutputFile(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}
	c.opts.Limits.AllowedDirs = []string{dir}
	c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

	tmp := filepath.Join(dir, "tmp.pdf")
	if err := os.WriteFile(tmp, []byte("output data"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	dest := filepath.Join(dir, "final.pdf")
	if err := c.finalizeOutput(context.Background(), tmp, dest, nil, true, nil); err != nil {
		t.Fatalf("finalizeOutput file: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "output data" {
		t.Fatalf("read final.pdf: %s, err: %v", string(data), err)
	}

	// Destination outside allowed dirs
	outside := filepath.Join(t.TempDir(), "forbidden.pdf")
	if err := c.finalizeOutput(context.Background(), tmp, outside, nil, true, nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("finalizeOutput outside allowed dirs err = %v, want ErrInvalidRequest", err)
	}
}

func TestFinalizeOutputCanceledAfterWrite(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}
	tmp := filepath.Join(dir, "export.tmp")

	dest := filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	if err := os.WriteFile(tmp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	cancel()

	if err := c.finalizeOutput(ctx, tmp, dest, nil, true, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("finalize canceled export = %v, want context.Canceled", err)
	}

	if got, err := os.ReadFile(dest); err != nil || string(got) != "old" {
		t.Errorf("destination after cancellation = %q, %v, want original content", got, err)
	}
}

// TestFinalizeOutputOverwrite verifies A3: overwrite=false refuses to replace an
// existing destination (leaving it intact), overwrite=true replaces it, and a
// missing destination is allowed regardless of the flag.
func TestFinalizeOutputOverwrite(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	newTmp := func() string {
		tmp := filepath.Join(dir, "tmp.pdf")
		if err := os.WriteFile(tmp, []byte("new"), 0o600); err != nil {
			t.Fatalf("write tmp: %v", err)
		}
		return tmp
	}

	dest := filepath.Join(dir, "final.pdf")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatalf("write dest: %v", err)
	}

	t.Run("false refuses existing destination", func(t *testing.T) {
		err := c.finalizeOutput(context.Background(), newTmp(), dest, nil, false, nil)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}

		data, readErr := os.ReadFile(dest)
		if readErr != nil || string(data) != "old" {
			t.Fatalf("destination was modified: %q (err %v)", data, readErr)
		}
	})

	t.Run("true replaces existing destination", func(t *testing.T) {
		if err := c.finalizeOutput(context.Background(), newTmp(), dest, nil, true, nil); err != nil {
			t.Fatalf("overwrite=true: %v", err)
		}

		data, readErr := os.ReadFile(dest)
		if readErr != nil || string(data) != "new" {
			t.Fatalf("destination = %q (err %v), want new", data, readErr)
		}
	})

	t.Run("false allows missing destination", func(t *testing.T) {
		fresh := filepath.Join(dir, "fresh.pdf")
		if err := c.finalizeOutput(context.Background(), newTmp(), fresh, nil, false, nil); err != nil {
			t.Fatalf("missing destination with overwrite=false: %v", err)
		}
	})
}

// TestFinalizeOutputRejectsSourceSwapAfterValidation covers B1: a symlink
// swapped after validation must not let the final rename overwrite the source.
func TestFinalizeOutputRejectsSourceSwapAfterValidation(t *testing.T) {
	base := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	safeDir := filepath.Join(base, "safe")
	if err := os.Mkdir(safeDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	src := filepath.Join(base, "source.docx")
	if err := os.WriteFile(src, []byte("original"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	canonicalSrc, err := c.resolveWhitelisted(src)
	if err != nil {
		t.Fatalf("resolve source: %v", err)
	}

	info, err := os.Stat(canonicalSrc)
	if err != nil {
		t.Fatalf("stat source: %v", err)
	}

	ref := &sourceRef{path: canonicalSrc, info: info}

	tmp := filepath.Join(base, "temp.pdf")
	if werr := os.WriteFile(tmp, []byte("%PDF-new"), 0o600); werr != nil {
		t.Fatalf("write temp: %v", werr)
	}

	alias := filepath.Join(base, "alias")
	if lerr := os.Symlink(safeDir, alias); lerr != nil {
		t.Fatalf("symlink: %v", lerr)
	}

	dest := filepath.Join(alias, "out.pdf")

	before, err := c.resolveWhitelisted(dest)
	if err != nil {
		t.Fatalf("resolve destination: %v", err)
	}

	if before == canonicalSrc {
		t.Fatal("test setup: destination already resolves to the source")
	}

	// Swap the parent symlink and point the destination name at the source, so
	// the final re-resolution canonicalizes dest to the source path.
	if rerr := os.Remove(alias); rerr != nil {
		t.Fatalf("remove alias: %v", rerr)
	}

	if lerr := os.Symlink(base, alias); lerr != nil {
		t.Fatalf("re-symlink: %v", lerr)
	}

	if lerr := os.Symlink(src, filepath.Join(base, "out.pdf")); lerr != nil {
		t.Fatalf("link destination to source: %v", lerr)
	}

	err = c.finalizeOutput(context.Background(), tmp, dest, nil, true, ref)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("finalize after swap err = %v, want ErrInvalidRequest", err)
	}

	data, err := os.ReadFile(canonicalSrc)
	if err != nil || string(data) != "original" {
		t.Fatalf("source was modified: %q err=%v", data, err)
	}
}

// TestFinalizeOutputSourceRemovedSkipsRecheck covers 5.3: once LO has loaded
// the document, an external cleanup may remove the source. There is no inode
// left to overwrite, so finalize must still complete (the B1 recheck degrades
// rather than blocking an unrelated destination).
func TestFinalizeOutputSourceRemovedSkipsRecheck(t *testing.T) {
	base := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	src := filepath.Join(base, "source.docx")
	if err := os.WriteFile(src, []byte("original"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	canonicalSrc, err := c.resolveWhitelisted(src)
	if err != nil {
		t.Fatalf("resolve source: %v", err)
	}

	info, err := os.Stat(canonicalSrc)
	if err != nil {
		t.Fatalf("stat source: %v", err)
	}

	ref := &sourceRef{path: canonicalSrc, info: info}

	tmp := filepath.Join(base, "temp.pdf")
	if werr := os.WriteFile(tmp, []byte("%PDF-new"), 0o600); werr != nil {
		t.Fatalf("write temp: %v", werr)
	}

	if rerr := os.Remove(src); rerr != nil {
		t.Fatalf("remove source: %v", rerr)
	}

	dest := filepath.Join(base, "out.pdf")
	if ferr := c.finalizeOutput(context.Background(), tmp, dest, nil, true, ref); ferr != nil {
		t.Fatalf("finalize with removed source: %v", ferr)
	}

	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "%PDF-new" {
		t.Fatalf("destination = %q err=%v, want %%PDF-new", data, err)
	}
}

func TestCopyFileErrors(t *testing.T) {
	var buf bytes.Buffer
	// File does not exist
	_, err := copyFile(context.Background(), &buf, "no-such-file-12345", 1024)
	if err == nil {
		t.Fatal("copyFile expected error for missing file, got nil")
	}

	// Canceled context
	dir := t.TempDir()

	file := filepath.Join(dir, "f.txt")

	err = os.WriteFile(file, []byte("abc"), 0o600)
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = copyFile(ctx, &buf, file, 1024)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copyFile with canceled ctx err = %v, want context.Canceled", err)
	}
}

func TestCtxWriter(t *testing.T) {
	var buf bytes.Buffer

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cw := ctxWriter{ctx: ctx, w: &buf}

	n, err := cw.Write([]byte("hello"))
	if err != nil || n != 5 {
		t.Fatalf("cw.Write got (%d, %v), want (5, nil)", n, err)
	}

	cancel()

	n, err = cw.Write([]byte("world"))
	if !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("cw.Write on canceled context got (%d, %v), want (0, context.Canceled)", n, err)
	}
}

func TestNextExportWatchInterval(t *testing.T) {
	tests := []struct {
		name string
		base time.Duration
		want []time.Duration
	}{
		{
			name: "default base",
			base: DefaultExportWatchInterval,
			want: []time.Duration{
				2 * DefaultExportWatchInterval,
				4 * DefaultExportWatchInterval,
				8 * DefaultExportWatchInterval,
				exportWatchMaxInterval,
				exportWatchMaxInterval,
			},
		},
		{
			name: "short configured base",
			base: time.Millisecond,
			want: []time.Duration{
				2 * time.Millisecond,
				4 * time.Millisecond,
				8 * time.Millisecond,
				16 * time.Millisecond,
				32 * time.Millisecond,
				64 * time.Millisecond,
				128 * time.Millisecond,
				256 * time.Millisecond,
				512 * time.Millisecond,
				exportWatchMaxInterval,
				exportWatchMaxInterval,
			},
		},
		{
			name: "base above the floor becomes the cap",
			base: 2 * time.Second,
			want: []time.Duration{2 * time.Second, 2 * time.Second},
		},
		{
			name: "huge base saturates instead of overflowing",
			base: time.Duration(1<<63 - 1),
			want: []time.Duration{time.Duration(1<<63 - 1), time.Duration(1<<63 - 1)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cur := tt.base
			for i, exp := range tt.want {
				cur = nextExportWatchInterval(cur, tt.base)
				if cur != exp {
					t.Fatalf("step %d: interval = %v, want %v", i, cur, exp)
				}
			}
		})
	}
}

func TestNextExportWatchErrorInterval(t *testing.T) {
	base := 10 * time.Millisecond
	notExist := &os.PathError{Op: "stat", Path: "export.pdf", Err: os.ErrNotExist}
	other := &os.PathError{Op: "stat", Path: "export.pdf", Err: os.ErrPermission}

	if got := nextExportWatchErrorInterval(base, base, notExist); got != base {
		t.Fatalf("not-exist interval = %v, want %v", got, base)
	}

	if got := nextExportWatchErrorInterval(base, base, other); got != 2*base {
		t.Fatalf("stat-error interval = %v, want %v", got, 2*base)
	}

	if got := nextExportWatchErrorInterval(exportWatchMaxInterval, DefaultExportWatchInterval, other); got != exportWatchMaxInterval {
		t.Fatalf("stat-error interval at cap = %v, want %v", got, exportWatchMaxInterval)
	}
}

// TestWatchExportKeepsWatchingOnStatError verifies a non-NotExist Stat error
// neither aborts the watchdog nor cancels the export.
func TestWatchExportKeepsWatchingOnStatError(t *testing.T) {
	dir := t.TempDir()
	c := watchConv(dir, 1<<20, 0)
	WithExportWatchInterval(5 * time.Millisecond)(&c.opts)

	// A NUL byte makes os.Stat fail with a non-ErrNotExist error on every
	// platform, so the test does not depend on permissions or root.
	path := "bad\x00export.pdf"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watch := c.watchExport(ctx, cancel, path, 0)

	select {
	case res := <-watch:
		t.Fatalf("watchdog returned on stat error: %+v", res)
	case <-time.After(30 * time.Millisecond):
	}

	if ctx.Err() != nil {
		t.Fatal("stat error canceled the export context")
	}

	cancel()

	select {
	case res := <-watch:
		if res.err != nil || res.held != 0 {
			t.Fatalf("result after cancel = %+v, want no error and no charge", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not stop after cancel")
	}
}

// TestWatchExportUsesConfiguredInterval verifies the watchdog starts from the
// configured base and that a hand-built Converter falls back to the default.
func TestWatchExportUsesConfiguredInterval(t *testing.T) {
	c := watchConv(t.TempDir(), 1<<20, 0)
	if got := c.exportWatchBase(); got != DefaultExportWatchInterval {
		t.Fatalf("default base = %v, want %v", got, DefaultExportWatchInterval)
	}

	WithExportWatchInterval(time.Millisecond)(&c.opts)

	if got := c.exportWatchBase(); got != time.Millisecond {
		t.Fatalf("configured base = %v, want 1ms", got)
	}

	c.opts.ExportWatchInterval = 0
	if got := c.exportWatchBase(); got != DefaultExportWatchInterval {
		t.Fatalf("zero base = %v, want %v", got, DefaultExportWatchInterval)
	}
}

type sliceWriter struct {
	data    []byte
	largest int
}

func (w *sliceWriter) Write(p []byte) (int, error) {
	w.largest = max(w.largest, len(p))
	w.data = append(w.data, p...)
	return len(p), nil
}

// blockWriter blocks Write until release is closed, to simulate a hung
// destination stream. started is closed on the first Write so tests can wait
// for the copy to enter the writer.
type blockWriter struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (w *blockWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func TestSyncHelpers(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "data")
	if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := syncFile(path); err != nil {
		t.Fatalf("syncFile: %v", err)
	}

	if err := syncFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("syncFile accepted a missing file")
	}

	if runtime.GOOS != "windows" {
		if err := syncDir(dir); err != nil {
			t.Fatalf("syncDir: %v", err)
		}

		if err := syncDir(filepath.Join(dir, "missing-dir")); err == nil {
			t.Fatal("syncDir accepted a missing directory")
		}
	}
}

func TestReplaceFileMissingTemp(t *testing.T) {
	dir := t.TempDir()

	if err := replaceFile(filepath.Join(dir, "missing"), filepath.Join(dir, "final")); err == nil {
		t.Fatal("replaceFile accepted a missing temp file")
	}
}

func TestUnsupportedSync(t *testing.T) {
	for _, err := range []error{
		syscall.EINVAL,
		syscall.EOPNOTSUPP,
		syscall.ENOTSUP,
		fmt.Errorf("wrapped: %w", syscall.EINVAL),
	} {
		if !unsupportedSync(err) {
			t.Fatalf("unsupportedSync(%v) = false, want true", err)
		}
	}

	if unsupportedSync(errors.New("disk I/O error")) {
		t.Fatal("unsupportedSync accepted an unrelated error")
	}
}

func TestRefuseExistingDestDanglingSymlinkAndStatError(t *testing.T) {
	dir := t.TempDir()

	// Dangling symlink must still be detected by Lstat and refused.
	dangling := filepath.Join(dir, "dangling.pdf")
	if err := os.Symlink(filepath.Join(dir, "missing-target.pdf"), dangling); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if err := refuseExistingDest(dangling, false); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("dangling symlink err = %v, want ErrInvalidRequest", err)
	}

	// Non-ErrNotExist error (ENOTDIR when parent is a file) must be returned explicitly.
	parentFile := filepath.Join(dir, "file-parent")
	if err := os.WriteFile(parentFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("write parent: %v", err)
	}

	if err := refuseExistingDest(filepath.Join(parentFile, "out.pdf"), false); err == nil {
		t.Fatal("refuseExistingDest swallowed non-ErrNotExist Lstat error")
	}
}

func TestCopyFileZeroBufSizeFallback(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "export.pdf")

	if err := os.WriteFile(src, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	var buf bytes.Buffer

	n, err := copyFile(context.Background(), &buf, src, 0)
	if err != nil {
		t.Fatalf("copyFile with bufSize=0: %v", err)
	}

	if n != int64(len("%PDF-1.7\n")) || buf.String() != "%PDF-1.7\n" {
		t.Fatalf("copied (%d, %q), want (%d, %q)", n, buf.String(), len("%PDF-1.7\n"), "%PDF-1.7\n")
	}
}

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

// watchConv builds a Converter wired only for the export watchdog: a staging
// quota and an output cap, no pool or LibreOffice.
func watchConv(dir string, quota, maxOutput int64) *Converter {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(dir, quota)}
	c.opts.Limits.MaxOutputSize = maxOutput
	return c
}

func newBlockWriter() *blockWriter {
	return &blockWriter{release: make(chan struct{}), started: make(chan struct{})}
}
