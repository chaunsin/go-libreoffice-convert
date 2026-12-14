// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRealPath(t *testing.T) {
	dir := t.TempDir()

	deep := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// A symlinked ancestor must resolve to its target (TOCTOU guard).
	link := filepath.Join(t.TempDir(), "link")

	target := deep
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	got, err := realPath(filepath.Join(link, "leaf.txt"))
	if err != nil {
		t.Fatalf("realPath: %v", err)
	}

	want, err := filepath.EvalSymlinks(deep)
	if err != nil {
		t.Fatalf("eval: %v", err)
	}

	if got != filepath.Join(want, "leaf.txt") {
		t.Fatalf("realPath = %q, want %q", got, filepath.Join(want, "leaf.txt"))
	}

	// .. traversal normalizes away.
	got, err = realPath(filepath.Join(dir, "a", "..", "x"))
	if err != nil {
		t.Fatalf("realPath(..): %v", err)
	}

	if !strings.HasSuffix(got, filepath.Join(dir, "x")) && !strings.HasPrefix(got, dir) {
		t.Fatalf("realPath = %q escapes %q", got, dir)
	}
}

// TestRealPathStatError rejects a non-NotExist stat failure instead of treating
// it as "path absent" and climbing to the parent (B8). An embedded NUL makes
// os.Stat fail deterministically on every platform without relying on file
// permissions or a particular user id.
func TestRealPathStatError(t *testing.T) {
	const bad = "bad\x00path"

	_, err := realPath(bad)
	if err == nil {
		t.Fatal("realPath accepted a path with a deterministic stat error")
	}

	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want a stat failure rather than not-exist", err)
	}

	c := &Converter{opts: defaultOptions()}
	if _, err := c.resolveWhitelisted(bad); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("resolveWhitelisted err = %v, want ErrInvalidRequest chain", err)
	}
}

func TestCheckWhitelist(t *testing.T) {
	dir := t.TempDir()

	allowed := filepath.Join(dir, "in")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	c := &Converter{opts: defaultOptions()}
	c.opts.Limits.AllowedDirs = []string{allowed}
	c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

	inside := filepath.Join(allowed, "ok.docx")
	if _, err := c.resolveWhitelisted(inside); err != nil {
		t.Fatalf("inside path rejected: %v", err)
	}
	// A missing file inside an allowed directory is still whitelisted (the
	// whitelist compares locations, not existence).
	if _, err := c.resolveWhitelisted(filepath.Join(allowed, "missing.docx")); err != nil {
		t.Fatalf("missing inside path rejected: %v", err)
	}

	outside := filepath.Join(dir, "other", "bad.docx")
	if _, err := c.resolveWhitelisted(outside); err == nil {
		t.Fatal("outside path accepted")
	}

	// Symlink escape is caught because resolution happens before comparing.
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	symlink := filepath.Join(allowed, "alias")
	if err := os.Symlink(filepath.Join(dir, "secret"), symlink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := c.resolveWhitelisted(symlink); err == nil {
		t.Fatal("symlink escape accepted")
	}

	// Empty whitelist means the feature is off.
	c.opts.Limits.AllowedDirs = nil
	if _, err := c.resolveWhitelisted("/anywhere/else"); err != nil {
		t.Fatalf("disabled whitelist rejected a path: %v", err)
	}
}

func TestCheckWhitelistConfiguredButNoBasesDenies(t *testing.T) {
	c := &Converter{opts: defaultOptions()}
	// A configured whitelist whose bases all failed to resolve at construction
	// must still deny every path, not silently disable the feature (m15).
	c.opts.Limits.AllowedDirs = []string{"/configured/whitelist"}
	c.allowedDirs = nil

	if _, err := c.resolveWhitelisted(filepath.Join(t.TempDir(), "file.docx")); err == nil {
		t.Fatal("path accepted although no whitelist base resolved")
	}
}

func TestCheckSourcePath(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "in.docx")
	if err := os.WriteFile(file, []byte("12345"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := &Converter{opts: defaultOptions()}

	info, err := c.checkSourcePath(file)
	if err != nil {
		t.Fatalf("regular file rejected: %v", err)
	}

	if info == nil || info.Size() != 5 {
		t.Fatalf("checkSourcePath info = %v, want a regular 5-byte file stat", info)
	}

	if _, err := c.checkSourcePath(filepath.Join(dir, "gone.docx")); err == nil {
		t.Fatal("missing source accepted")
	}

	if _, err := c.checkSourcePath(dir); err == nil {
		t.Fatal("directory accepted as source")
	}

	c.opts.Limits.MaxInputSize = 4
	if _, err := c.checkSourcePath(file); err == nil {
		t.Fatal("oversized input accepted")
	}

	if _, err := c.checkSourcePath(file); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("size rejection classified as %v, want ErrInvalidRequest chain", err)
	}
}

func TestTempSpaceQuota(t *testing.T) {
	t.Run("charge and release", func(t *testing.T) {
		s := newTempSpace("dir", 100)

		ctx := context.Background()
		if err := s.reserve(ctx, 60); err != nil {
			t.Fatalf("reserve 60: %v", err)
		}

		// A request that does not fit waits (backpressure) until space is
		// freed, bounded by its context.
		waitCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()

		if err := s.reserve(waitCtx, 50); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want deadline exceeded", err)
		}

		s.release(60)

		if err := s.reserve(ctx, 50); err != nil {
			t.Fatalf("reserve after release: %v", err)
		}
	})

	t.Run("single file above quota fails fast", func(t *testing.T) {
		s := newTempSpace("dir", 10)
		if err := s.reserve(context.Background(), 11); err == nil {
			t.Fatal("oversized reserve accepted")
		}
	})

	t.Run("reserveNow never waits", func(t *testing.T) {
		s := newTempSpace("dir", 100)

		if !s.reserveNow(60) {
			t.Fatal("reserveNow rejected a fitting charge")
		}

		// A charge that does not fit returns false immediately instead of
		// blocking the export watchdog.
		if s.reserveNow(50) {
			t.Fatal("reserveNow accepted an over-quota charge")
		}

		if got := s.liveBytes(); got != 60 {
			t.Fatalf("liveBytes = %d, want 60 (failed charge must not stick)", got)
		}

		s.release(60)

		if !s.reserveNow(50) {
			t.Fatal("reserveNow rejected after release")
		}
	})

	t.Run("backpressure wakes on release", func(t *testing.T) {
		s := newTempSpace("dir", 100)

		ctx := context.Background()
		if err := s.reserve(ctx, 100); err != nil {
			t.Fatalf("reserve full: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			done <- s.reserve(ctx, 10)
		}()

		// The waiter must block until a release happens.
		select {
		case err := <-done:
			t.Fatalf("reserve completed without release: %v", err)
		default:
		}

		s.release(100)

		if err := <-done; err != nil {
			t.Fatalf("waiter failed: %v", err)
		}
	})

	t.Run("ctx cancel breaks the wait", func(t *testing.T) {
		s := newTempSpace("dir", 100)
		if err := s.reserve(context.Background(), 100); err != nil {
			t.Fatalf("reserve: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan error, 1)
		go func() { done <- s.reserve(ctx, 10) }()

		cancel()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestStage(t *testing.T) {
	newConv := func(dir string, quota, maxTemp, maxInput int64) *Converter {
		c := &Converter{opts: defaultOptions()}
		c.opts.TempFileQuota = quota
		c.opts.MaxTempFileSize = maxTemp
		c.opts.Limits.MaxInputSize = maxInput
		c.temp = newTempSpace(dir, quota)
		return c
	}

	t.Run("stages into temp dir", func(t *testing.T) {
		dir := t.TempDir()
		c := newConv(dir, 1<<20, 1<<20, 0)

		sf, err := c.stage(context.Background(), strings.NewReader("hello world"), false)
		if err != nil {
			t.Fatalf("stage: %v", err)
		}

		if sf.held != 11 {
			t.Fatalf("held = %d", sf.held)
		}

		data, err := os.ReadFile(sf.path)
		if err != nil || string(data) != "hello world" {
			t.Fatalf("staged content = %q err=%v", data, err)
		}

		if !strings.HasPrefix(filepath.Base(sf.path), "stage-") {
			t.Fatalf("file name = %s", sf.path)
		}

		if err := sf.cleanup(); err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		if _, err := os.Stat(sf.path); !os.IsNotExist(err) {
			t.Fatal("staged file survived cleanup")
		}
	})

	t.Run("max temp file size enforced", func(t *testing.T) {
		c := newConv(t.TempDir(), 1<<20, 5, 0)

		_, err := c.stage(context.Background(), strings.NewReader("too long"), false)
		if err == nil {
			t.Fatal("oversized staging accepted")
		}

		if !errors.Is(err, ErrIO) {
			t.Fatalf("err = %v, want ErrIO chain", err)
		}
	})

	t.Run("max input size enforced", func(t *testing.T) {
		c := newConv(t.TempDir(), 1<<20, 1<<20, 3)

		_, err := c.stage(context.Background(), strings.NewReader("too long"), false)
		if err == nil {
			t.Fatal("oversized input accepted")
		}

		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest chain", err)
		}
	})

	t.Run("quota backpressure and cancel", func(t *testing.T) {
		dir := t.TempDir()
		c := newConv(dir, 4, 1<<20, 0)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)

		go func() {
			_, err := c.stage(ctx, strings.NewReader(strings.Repeat("x", 100)), false)
			done <- err
		}()

		cancel()

		if err := <-done; err == nil {
			t.Fatal("staging over quota did not block/cancel")
		}

		waitFor(t, 3*time.Second, "staging cleanup", func() bool {
			return c.temp.liveFiles() == 0 && c.temp.liveBytes() == 0
		})

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read staging dir: %v", err)
		}

		if len(entries) != 0 {
			t.Fatalf("staging files remain after cancel: %v", entries)
		}
	})

	t.Run("mid-stream failure releases quota", func(t *testing.T) {
		dir := t.TempDir()
		c := newConv(dir, 1<<20, 1<<20, 0)

		// Some bytes are staged (and reserved) before the reader fails; the
		// reserved bytes and the file count must return to zero (M2).
		r := &stageFailReader{remaining: []byte("hello"), err: errors.New("boom")}

		if _, err := c.stage(t.Context(), r, false); !errors.Is(err, ErrIO) || !errors.Is(err, r.err) {
			t.Fatalf("stage error = %v, want ErrIO with original read error", err)
		}

		if got := c.temp.liveBytes(); got != 0 {
			t.Fatalf("liveBytes = %d after failure, want 0 (quota leak)", got)
		}

		if got := c.temp.liveFiles(); got != 0 {
			t.Fatalf("liveFiles = %d after failure, want 0", got)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read staging dir: %v", err)
		}

		if len(entries) != 0 {
			t.Fatalf("staging file survived failure: %v", entries)
		}
	})
}

// stageFailReader yields its remaining bytes once, then fails, to exercise the
// mid-stream staging failure path.
type stageFailReader struct {
	remaining []byte
	err       error
}

func (r *stageFailReader) Read(p []byte) (int, error) {
	if len(r.remaining) == 0 {
		return 0, r.err
	}

	n := copy(p, r.remaining)
	r.remaining = r.remaining[n:]
	return n, nil
}

// blockReader blocks Read until release is closed, then reports EOF, to
// simulate a hung input stream.
type blockReader struct {
	entered chan struct{}
	release chan struct{}
}

func (r *blockReader) Read([]byte) (int, error) {
	close(r.entered)
	<-r.release
	return 0, io.EOF
}

// TestStageHungReaderReleasesOnCancel verifies C-L3: a hung SourceReader cannot
// hold the task or its disk reservation past its deadline.
func TestStageHungReaderReleasesOnCancel(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(dir, 1<<20)}

	r := &blockReader{entered: make(chan struct{}), release: make(chan struct{})}
	defer close(r.release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := c.stage(ctx, r, true)
		done <- err
	}()

	select {
	case <-r.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("staging did not start the Reader")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stage did not return promptly on cancel with a hung reader")
	}

	if files, bytes := c.temp.liveFiles(), c.temp.liveBytes(); files != 0 || bytes != 0 {
		t.Fatalf("blocked reader still holds staging space: files=%d bytes=%d", files, bytes)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}

	if len(entries) != 0 {
		t.Fatalf("staging file survived cancellation: %v", entries)
	}
}

// TestExportDestinationTOCTOU verifies C-L5: the export temp is created in the
// resolved destination directory, and finalize re-resolves and re-checks the
// whitelist, so swapping a destination symlink after validation cannot land
// the export outside the allowed directories.
func TestExportDestinationTOCTOU(t *testing.T) {
	base := t.TempDir()

	allowed := filepath.Join(base, "allowed")
	realDir := filepath.Join(allowed, "real")
	outside := filepath.Join(base, "outside")

	for _, d := range []string{realDir, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	link := filepath.Join(allowed, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 1<<20)}
	c.opts.Limits.AllowedDirs = []string{allowed}
	c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

	dest := filepath.Join(link, "out.pdf")

	// At validation time the link resolves inside the whitelist.
	if _, err := c.resolveWhitelisted(dest); err != nil {
		t.Fatalf("initial whitelist check: %v", err)
	}

	tmp, err := c.exportTemp(Request{Destination: dest})
	if err != nil {
		t.Fatalf("exportTemp: %v", err)
	}

	// The temp file must live in the resolved directory, not via the symlink.
	resolvedRealDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatalf("eval real dir: %v", err)
	}

	if !strings.HasPrefix(tmp, resolvedRealDir+string(os.PathSeparator)) {
		t.Fatalf("export temp %q is not in the resolved directory %q", tmp, resolvedRealDir)
	}

	// Swap the symlink to point outside the whitelist after validation.
	if err = os.Remove(link); err != nil {
		t.Fatalf("remove link: %v", err)
	}

	if err = os.Symlink(outside, link); err != nil {
		t.Fatalf("re-symlink: %v", err)
	}

	err = c.finalizeOutput(context.Background(), tmp, dest, nil, true, nil)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("swapped destination err = %v, want ErrInvalidRequest", err)
	}

	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("read outside: %v", err)
	}

	if len(entries) != 0 {
		t.Fatalf("export landed outside the whitelist: %v", entries)
	}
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

// TestResolveWhitelistedOffStillResolves verifies that with the whitelist off
// the helper still returns a canonical absolute path for operations.
func TestResolveWhitelistedOffStillResolves(t *testing.T) {
	c := &Converter{opts: defaultOptions()}

	dir := t.TempDir()

	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}

	got, err := c.resolveWhitelisted(filepath.Join(dir, "out.pdf"))
	if err != nil {
		t.Fatalf("resolveWhitelisted: %v", err)
	}

	if got != filepath.Join(resolvedDir, "out.pdf") {
		t.Fatalf("resolved = %q, want %q", got, filepath.Join(resolvedDir, "out.pdf"))
	}
}

func TestSameFileOrPath(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "src.docx")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	t.Run("identical path", func(t *testing.T) {
		same, err := sameFileOrPath(src, src)
		if err != nil || !same {
			t.Fatalf("sameFileOrPath(identical) = (%v, %v), want (true, nil)", same, err)
		}
	})

	t.Run("hard link", func(t *testing.T) {
		hard := filepath.Join(dir, "hard.pdf")
		if err := os.Link(src, hard); err != nil {
			t.Fatalf("link: %v", err)
		}

		same, err := sameFileOrPath(src, hard)
		if err != nil || !same {
			t.Fatalf("sameFileOrPath(hard link) = (%v, %v), want (true, nil)", same, err)
		}
	})

	t.Run("distinct missing destination", func(t *testing.T) {
		same, err := sameFileOrPath(src, filepath.Join(dir, "dst.pdf"))
		if err != nil || same {
			t.Fatalf("sameFileOrPath(distinct) = (%v, %v), want (false, nil)", same, err)
		}
	})

	t.Run("missing source errors", func(t *testing.T) {
		if _, err := sameFileOrPath(filepath.Join(dir, "gone.docx"), src); err == nil {
			t.Fatal("missing source accepted")
		}
	})
}

// TestValidateRequestSelfOverwrite verifies the P0 data-loss guard: a path-mode
// source and destination that resolve to one file (identical path, hard link,
// symlink, or symlinked directory) are rejected before any export can replace
// the source.
func TestValidateRequestSelfOverwrite(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	src := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	base := Request{Source: src, Format: "pdf", AutoDetectFilter: true}

	t.Run("same path rejected", func(t *testing.T) {
		req := base
		req.Destination = src

		if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("same path err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("hard link rejected", func(t *testing.T) {
		hard := filepath.Join(dir, "hard.pdf")
		if err := os.Link(src, hard); err != nil {
			t.Fatalf("link: %v", err)
		}

		req := base
		req.Destination = hard

		if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("hard link err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("symlink rejected", func(t *testing.T) {
		sym := filepath.Join(dir, "sym.pdf")
		if err := os.Symlink(src, sym); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		req := base
		req.Destination = sym

		if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("symlink err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("symlinked directory rejected", func(t *testing.T) {
		alias := filepath.Join(dir, "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Fatalf("symlink dir: %v", err)
		}

		req := base
		req.Destination = filepath.Join(alias, "input.docx")

		if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("symlinked dir err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("source symlink to destination rejected", func(t *testing.T) {
		target := filepath.Join(dir, "real.pdf")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatalf("write real: %v", err)
		}

		srcLink := filepath.Join(dir, "src-link.docx")
		if err := os.Symlink(target, srcLink); err != nil {
			t.Fatalf("symlink src: %v", err)
		}

		req := Request{Source: srcLink, Destination: target, Format: "pdf", AutoDetectFilter: true}
		if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("source symlink err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("distinct destination accepted", func(t *testing.T) {
		req := base
		req.Destination = filepath.Join(dir, "output.pdf")

		if _, err := c.validateRequestWithSource(req); err != nil {
			t.Fatalf("distinct destination rejected: %v", err)
		}
	})
}

// TestValidateRequestOverwrite verifies the fail-fast half of A3: an existing
// destination is rejected at validation when Overwrite is false, and accepted
// when true.
func TestValidateRequestOverwrite(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	src := filepath.Join(dir, "in.docx")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	dest := filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatalf("write dest: %v", err)
	}

	req := Request{Source: src, Destination: dest, Format: "pdf", AutoDetectFilter: true}
	if _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("existing dest with Overwrite=false err = %v, want ErrInvalidRequest", err)
	}

	req.Overwrite = true
	if _, err := c.validateRequestWithSource(req); err != nil {
		t.Fatalf("existing dest with Overwrite=true rejected: %v", err)
	}
}

func TestResolveWhitelistedRootBase(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "doc.pdf")

	c := &Converter{opts: defaultOptions()}
	c.opts.Limits.AllowedDirs = []string{string(os.PathSeparator)}
	c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

	got, err := c.resolveWhitelisted(target)
	if err != nil {
		t.Fatalf("resolveWhitelisted with root base failed: %v", err)
	}

	want, err := realPath(target)
	if err != nil {
		t.Fatalf("realPath: %v", err)
	}

	if got != want {
		t.Fatalf("resolved = %q, want %q", got, want)
	}

	// An empty entry in allowedDirs must never match arbitrary paths.
	c.allowedDirs = []string{""}
	if _, err := c.resolveWhitelisted(target); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty allowedDirs entry err = %v, want ErrInvalidRequest", err)
	}
}
