// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSourcePath(t *testing.T) {
	c := &Converter{opts: defaultOptions()}

	t.Run("staged file takes precedence", func(t *testing.T) {
		sf := &stagedFile{path: "/tmp/staged.docx"}

		path, err := c.sourcePath(sf, nil)
		if err != nil || path != "/tmp/staged.docx" {
			t.Fatalf("sourcePath = (%q, %v), want (/tmp/staged.docx, nil)", path, err)
		}
	})

	t.Run("regular file path passes unchanged", func(t *testing.T) {
		dir := t.TempDir()

		src := filepath.Join(dir, "doc.docx")
		if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		resolved, err := c.resolveWhitelisted(src)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}

		info, err := c.checkSourcePath(resolved)
		if err != nil {
			t.Fatalf("check: %v", err)
		}

		ref := &sourceRef{path: resolved, info: info}

		path, err := c.sourcePath(nil, ref)
		if err != nil || path != resolved {
			t.Fatalf("sourcePath = (%q, %v), want (%q, nil)", path, err, resolved)
		}
		// Re-checking an unchanged inode must keep succeeding.
		if _, err := c.sourcePath(nil, ref); err != nil {
			t.Fatalf("second sourcePath on unchanged file: %v", err)
		}
	})

	t.Run("missing both returns error", func(t *testing.T) {
		_, err := c.sourcePath(nil, nil)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("sourcePath without source err = %v, want ErrInvalidRequest", err)
		}
	})
}

// TestSourceSwapRejected exercises B2: after a path is validated, a swap before
// the load must be rejected — symlink to another file, inode replacement, a
// non-regular replacement, and a symlink escaping the whitelist.
func TestSourceSwapRejected(t *testing.T) {
	newReq := func(src, dst string) Request {
		return Request{Source: src, Destination: dst, Format: "pdf", AutoDetectFilter: true}
	}
	pin := func(t *testing.T, c *Converter, req Request) *sourceRef {
		t.Helper()

		ref, _, err := c.validateRequestWithSource(req)
		if err != nil {
			t.Fatalf("validateRequestWithSource: %v", err)
		}
		return ref
	}
	assertRejected := func(t *testing.T, err error, msg string) {
		t.Helper()

		if err == nil {
			t.Fatalf("%s: swap was accepted", msg)
		}

		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("%s: err = %v, want ErrInvalidRequest chain", msg, err)
		}

		if !strings.Contains(err.Error(), msg) {
			t.Fatalf("%s: err = %v, want message containing %q", msg, err, msg)
		}
	}

	t.Run("symlink to another file", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "in.docx")
		repl := filepath.Join(dir, "replacement.docx")

		if err := os.WriteFile(src, []byte("validated"), 0o600); err != nil {
			t.Fatalf("seed src: %v", err)
		}

		if err := os.WriteFile(repl, []byte("swapped in with different length"), 0o600); err != nil {
			t.Fatalf("seed repl: %v", err)
		}

		c := &Converter{opts: defaultOptions()}
		req := newReq(src, filepath.Join(dir, "out.pdf"))
		ref := pin(t, c, req)

		if err := os.Remove(src); err != nil {
			t.Fatalf("remove src: %v", err)
		}

		if err := os.Symlink(repl, src); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		_, err := c.sourcePath(nil, ref)
		assertRejected(t, err, "redirected")
	})

	t.Run("replaced by a different inode", func(t *testing.T) {
		dir := t.TempDir()

		src := filepath.Join(dir, "in.docx")
		if err := os.WriteFile(src, []byte("validated"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		c := &Converter{opts: defaultOptions()}
		req := newReq(src, filepath.Join(dir, "out.pdf"))
		ref := pin(t, c, req)

		// Keep the original inode alive so the replacement cannot reuse it.
		keep, openErr := os.Open(src)
		if openErr != nil {
			t.Fatalf("open: %v", openErr)
		}
		defer func() { _ = keep.Close() }()

		if err := os.Remove(src); err != nil {
			t.Fatalf("remove: %v", err)
		}

		if err := os.WriteFile(src, []byte("a different file with a different inode"), 0o600); err != nil {
			t.Fatalf("replace: %v", err)
		}

		_, err := c.sourcePath(nil, ref)
		assertRejected(t, err, "was replaced")
	})

	t.Run("replaced by a directory", func(t *testing.T) {
		dir := t.TempDir()

		src := filepath.Join(dir, "in.docx")
		if err := os.WriteFile(src, []byte("validated"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}

		c := &Converter{opts: defaultOptions()}
		req := newReq(src, filepath.Join(dir, "out.pdf"))
		ref := pin(t, c, req)

		if err := os.Remove(src); err != nil {
			t.Fatalf("remove: %v", err)
		}

		if err := os.Mkdir(src, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}

		_, err := c.sourcePath(nil, ref)
		assertRejected(t, err, "no longer a regular file")
	})

	t.Run("symlink escaping the whitelist", func(t *testing.T) {
		allowed := t.TempDir()
		outside := t.TempDir()
		src := filepath.Join(allowed, "in.docx")
		repl := filepath.Join(outside, "secret.docx")

		if err := os.WriteFile(src, []byte("validated"), 0o600); err != nil {
			t.Fatalf("seed src: %v", err)
		}

		if err := os.WriteFile(repl, []byte("outside the whitelist"), 0o600); err != nil {
			t.Fatalf("seed repl: %v", err)
		}

		c := &Converter{opts: defaultOptions()}
		c.opts.Limits.AllowedDirs = []string{allowed}
		c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)
		req := newReq(src, filepath.Join(allowed, "out.pdf"))
		ref := pin(t, c, req)

		if err := os.Remove(src); err != nil {
			t.Fatalf("remove: %v", err)
		}

		if err := os.Symlink(repl, src); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		_, err := c.sourcePath(nil, ref)
		assertRejected(t, err, "outside the allowed directories")
	})
}

func TestExportTemp(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(dir, 1<<20)}

	t.Run("no destination creates in temp dir", func(t *testing.T) {
		req := Request{DestinationWriter: &bytes.Buffer{}}

		tmp, err := c.exportTemp(req)
		if err != nil {
			t.Fatalf("exportTemp: %v", err)
		}

		defer func() { _ = os.Remove(tmp) }()

		if !strings.HasPrefix(filepath.Base(tmp), "export-") {
			t.Fatalf("export temp %s does not have prefix export-", tmp)
		}

		if filepath.Dir(tmp) != dir {
			t.Fatalf("export temp dir = %s, want %s", filepath.Dir(tmp), dir)
		}
	})

	t.Run("destination in allowed dirs", func(t *testing.T) {
		outDir := filepath.Join(dir, "output")
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}

		c.opts.Limits.AllowedDirs = []string{dir}
		c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

		dest := filepath.Join(outDir, "target.pdf")
		req := Request{Destination: dest}

		tmp, err := c.exportTemp(req)
		if err != nil {
			t.Fatalf("exportTemp: %v", err)
		}

		defer func() { _ = os.Remove(tmp) }()

		if !strings.HasPrefix(filepath.Base(tmp), "target.pdf.tmp-") {
			t.Fatalf("export temp %s does not start with target.pdf.tmp-", tmp)
		}
	})

	t.Run("destination outside allowed dirs fails", func(t *testing.T) {
		c.opts.Limits.AllowedDirs = []string{dir}
		c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

		req := Request{Destination: filepath.Join(t.TempDir(), "forbidden.pdf")}

		_, err := c.exportTemp(req)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("exportTemp outside allowed dirs err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestStagedFileCleanup(t *testing.T) {
	t.Run("nil stagedFile cleanup returns nil", func(t *testing.T) {
		var sf *stagedFile
		if err := sf.cleanup(); err != nil {
			t.Fatalf("nil cleanup err = %v, want nil", err)
		}
	})

	t.Run("file already removed before cleanup", func(t *testing.T) {
		dir := t.TempDir()
		s := newTempSpace(dir, 100)
		s.register()

		if err := s.reserve(context.Background(), 20); err != nil {
			t.Fatalf("reserve: %v", err)
		}

		path := filepath.Join(dir, "gone.tmp")
		sf := &stagedFile{path: path, held: 20, files: s}

		if err := sf.cleanup(); err != nil {
			t.Fatalf("cleanup of nonexistent file err = %v, want nil", err)
		}

		if s.liveBytes() != 0 {
			t.Fatalf("liveBytes = %d, want 0", s.liveBytes())
		}

		if s.liveFiles() != 0 {
			t.Fatalf("liveFiles = %d, want 0", s.liveFiles())
		}
	})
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

	if files, liveBytes := c.temp.liveFiles(), c.temp.liveBytes(); files != 0 || liveBytes != 0 {
		t.Fatalf("blocked reader still holds staging space: files=%d bytes=%d", files, liveBytes)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read staging dir: %v", err)
	}

	if len(entries) != 0 {
		t.Fatalf("staging file survived cancellation: %v", entries)
	}
}

func TestTempSpaceEdgeCases(t *testing.T) {
	s := newTempSpace("dir", 50)

	t.Run("release non-positive is no-op", func(t *testing.T) {
		s.release(0)
		s.release(-10)

		if s.liveBytes() != 0 {
			t.Fatalf("liveBytes = %d, want 0", s.liveBytes())
		}
	})

	t.Run("reserve exceeding quota", func(t *testing.T) {
		err := s.reserve(context.Background(), 100)
		if err == nil {
			t.Fatal("reserve exceeding quota accepted")
		}

		if !strings.Contains(err.Error(), "staging needs 100 bytes, quota is 50") {
			t.Fatalf("unexpected err message: %v", err)
		}
	})

	t.Run("waitTotal increases after backpressure wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// Create the space inside the bubble so its wake channel belongs
			// to the bubble and synctest.Wait can see the waiter as blocked.
			s := newTempSpace("dir", 50)
			if err := s.reserve(context.Background(), 50); err != nil {
				t.Fatalf("reserve: %v", err)
			}

			done := make(chan struct{})

			go func() {
				_ = s.reserve(context.Background(), 10)

				close(done)
			}()

			synctest.Wait()                   // the second reserve is now blocked on the quota
			time.Sleep(20 * time.Millisecond) // advance the fake clock while it waits
			s.release(50)
			<-done

			if s.waitTotal() <= 0 {
				t.Fatalf("waitTotal = %d, want > 0", s.waitTotal())
			}

			s.release(10)
		})
	})
}

func TestRunIOReportsLeakedCallback(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	var leaks atomic.Int64

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		_, err := runIO(ctx, func() (int, error) {
			close(started)
			<-release // deliberately ignores ctx: a hung Read/Write stand-in.
			return 1, nil
		}, func() { leaks.Add(1) })
		done <- err
	}()

	<-started
	cancel()

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("runIO error = %v, want context.Canceled", err)
	}

	if got := leaks.Load(); got != 1 {
		t.Fatalf("leak reports = %d, want 1", got)
	}

	close(release)
}

func TestRunIODoesNotReportCompletedCallback(t *testing.T) {
	var leaks atomic.Int64

	got, err := runIO(context.Background(), func() (int, error) { return 42, nil }, func() { leaks.Add(1) })
	if err != nil || got != 42 {
		t.Fatalf("runIO = %d, %v", got, err)
	}

	if got := leaks.Load(); got != 0 {
		t.Fatalf("leak reports = %d, want 0", got)
	}
}

func TestCleanupTempHelper(t *testing.T) {
	log := slog.Default()

	// Empty path
	cleanupTemp([]string{""}, log)

	// Non-existent path
	cleanupTemp([]string{filepath.Join(t.TempDir(), "nonexistent")}, log)

	// Real file
	dir := t.TempDir()

	path := filepath.Join(dir, "temp.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cleanupTemp([]string{path}, log)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file survived cleanupTemp: %v", err)
	}
}

func TestRunIOLateCallbackReturnsAfterCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		done := make(chan error, 1)

		go func() {
			_, err := runIO(ctx, func() (int, error) {
				<-release
				return 99, nil
			})
			done <- err
		}()

		synctest.Wait()
		cancel()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("runIO: %v, want cancellation", err)
		}
		// The result has no receiver. A blocked send would leak a goroutine
		// and prevent the synctest bubble from completing.
		close(release)
	})
}

type cancelAtEOFReader struct {
	data   []byte
	read   bool
	cancel context.CancelFunc
}

func (r *cancelAtEOFReader) Read(p []byte) (int, error) {
	if !r.read {
		r.read = true
		n := copy(p, r.data)
		r.cancel()
		return n, io.EOF
	}

	return 0, io.EOF
}

func TestStageAbandonReleasesFileAndQuota(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		c := &Converter{
			opts: defaultOptions(),
			temp: newTempSpace(dir, 1<<20),
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Reader cancels ctx right as it returns payload + io.EOF, exercising
		// the stage() deadline/abandonment cleanup path.
		sf, err := c.stage(ctx, &cancelAtEOFReader{data: []byte("payload"), cancel: cancel}, true)
		if !errors.Is(err, context.Canceled) || sf != nil {
			t.Fatalf("stage = (%v, %v), want (nil, context.Canceled)", sf, err)
		}

		// Wait for the abandoned copy to return.
		synctest.Wait()

		if c.temp.liveFiles() != 0 || c.temp.liveBytes() != 0 {
			t.Fatalf("quota leaked after canceled stage: files=%d bytes=%d", c.temp.liveFiles(), c.temp.liveBytes())
		}

		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			t.Fatalf("readdir: %v", readErr)
		}

		if len(entries) != 0 {
			t.Fatalf("temp dir not empty after canceled stage: %d entries", len(entries))
		}

		snap := c.m.snapshot(c.temp)
		if snap.StagedBytes != 0 || snap.BufferedBytes != 0 || snap.Spills != 0 {
			t.Fatalf("metrics recorded canceled stage: %+v", snap)
		}
	})
}

func TestStagePrioritizesInputLimitAtQuota(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{
		opts: defaultOptions(),
		// The same chunk exceeds both limits. Preserve the input-size error.
		temp: newTempSpace(dir, 4),
	}
	c.opts.Limits.MaxInputSize = 4

	_, err := c.stage(context.Background(), strings.NewReader("12345678"), false)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("stage err = %v, want ErrInvalidRequest", err)
	}

	if c.temp.liveFiles() != 0 || c.temp.liveBytes() != 0 {
		t.Fatalf("leaked temp accounting: files=%d bytes=%d", c.temp.liveFiles(), c.temp.liveBytes())
	}
}

func TestStagePreservesReadErrorAlongsideEOF(t *testing.T) {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 1024)}
	checksumErr := errors.New("checksum mismatch")
	input := &stageFailReader{remaining: []byte("payload"), err: errors.Join(io.EOF, checksumErr)}

	staged, err := c.stage(t.Context(), input, false)
	if staged != nil || !errors.Is(err, checksumErr) || !errors.Is(err, ErrIO) {
		t.Fatalf("stage = (%v, %v), want checksum failure", staged, err)
	}

	if c.temp.liveFiles() != 0 || c.temp.liveBytes() != 0 {
		t.Fatalf("staging leaked files=%d bytes=%d", c.temp.liveFiles(), c.temp.liveBytes())
	}
}

func TestStageWaitsWithNoPartialReservation(t *testing.T) {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 16)}
	c.opts.MaxTempFileSize = 8
	c.opts.Limits.MaxOutputSize = 8

	first, err := c.stage(t.Context(), strings.NewReader("12345678"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.cleanup() }()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()

	if _, waitErr := c.stage(ctx, strings.NewReader("second"), true); !errors.Is(waitErr, context.DeadlineExceeded) {
		t.Fatalf("stage with no available quota = %v, want deadline exceeded", waitErr)
	}

	if files, held := c.temp.liveFiles(), c.temp.liveBytes(); files != 1 || held != 16 {
		t.Fatalf("waiting or canceled stage changed the quota: files=%d bytes=%d", files, held)
	}

	if cleanupErr := first.cleanup(); cleanupErr != nil {
		t.Fatal(cleanupErr)
	}

	first = nil

	next, err := c.stage(t.Context(), strings.NewReader("second"), true)
	if err != nil {
		t.Fatal(err)
	}

	if err := next.cleanup(); err != nil {
		t.Fatal(err)
	}

	if files, held := c.temp.liveFiles(), c.temp.liveBytes(); files != 0 || held != 0 {
		t.Fatalf("staging residue: files=%d bytes=%d", files, held)
	}
}

// FR-20 / AC-029: two readers must be able to stage together while leaving
// an export enough room to finish. Neither reader advertises its size.
func TestConcurrentStageDefaultBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := defaultOptions()
		c := &Converter{opts: opts, temp: newTempSpace(t.TempDir(), opts.TempFileQuota)}
		started := make(chan struct{}, 2)
		release := make(chan struct{})

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		var wg sync.WaitGroup
		for _, size := range []int{1, opts.StreamBufferSize + 5} {
			wg.Go(func() {
				r := strings.NewReader(strings.Repeat("x", size))

				var once sync.Once

				input := directInputReaderFunc(func(p []byte) (int, error) {
					once.Do(func() {
						started <- struct{}{}

						<-release
					})
					return r.Read(p)
				})

				file, err := c.stage(ctx, input, true)
				if err != nil {
					t.Error(err)
					return
				}

				if file.held != int64(size) {
					t.Errorf("staged input size = %d, want %d", file.held, size)
				}

				if err := file.cleanup(); err != nil {
					t.Error(err)
				}
			})
		}

		synctest.Wait()

		if len(started) != 2 {
			t.Errorf("only %d readers started with %d bytes reserved", len(started), c.temp.liveBytes())
		}

		close(release)
		wg.Wait()

		if c.temp.liveBytes() != 0 || c.temp.liveFiles() != 0 {
			t.Fatal("staging resources were not released")
		}
	})
}

func TestStageLeavesRoomForExport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 17)}
		c.opts.MaxTempFileSize = 8
		c.opts.Limits.MaxOutputSize = 8
		stage := func() *stagedFile {
			file, err := c.stage(t.Context(), strings.NewReader("a"), true)
			if err != nil {
				t.Fatal(err)
			}
			return file
		}
		first, second := stage(), stage()

		// A text-only reader must also leave the last export's space free.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		if _, err := c.stage(ctx, strings.NewReader("12345678"), false); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("text-only reader consumed export capacity: %v", err)
		}

		reserved, err := c.reserveExport(t.Context(), first)
		if err != nil || reserved != 8 {
			t.Fatalf("first export reserved %d bytes: %v", reserved, err)
		}

		wait, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()

		if _, err := c.reserveExport(wait, second); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("second export while first holds quota: %v", err)
		}

		if got := c.temp.liveBytes(); got != 10 {
			t.Fatalf("canceled wait changed quota: %d held, want 10", got)
		}

		c.temp.release(reserved)

		if err := errors.Join(first.cleanup(), second.cleanup()); err != nil {
			t.Fatal(err)
		}

		if c.temp.liveFiles() != 0 || c.temp.liveBytes() != 0 {
			t.Fatal("staging residue after canceled export")
		}
	})
}

func TestStreamBufferSizeFallback(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{
		opts: Options{
			MaxTempFileSize: 1024,
			SpillThreshold:  1024,
		},
		temp: newTempSpace(dir, 1024),
	}

	if got := c.streamBufferSize(); got != DefaultStreamBufferSize {
		t.Fatalf("streamBufferSize() = %d, want %d", got, DefaultStreamBufferSize)
	}

	sf, err := c.stage(context.Background(), strings.NewReader("hand-built"), false)
	if err != nil {
		t.Fatalf("stage with zero StreamBufferSize: %v", err)
	}
	defer func() { _ = sf.cleanup() }()

	if sf.held != int64(len("hand-built")) {
		t.Fatalf("staged bytes = %d, want %d", sf.held, len("hand-built"))
	}
}
