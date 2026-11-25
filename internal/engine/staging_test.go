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

		ref, err := c.validateRequestWithSource(req)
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
		}, nil, func() { leaks.Add(1) })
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

	got, err := runIO(context.Background(), func() (int, error) { return 42, nil }, nil, func() { leaks.Add(1) })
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

func TestRunIOAbandonCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		abandoned := make(chan int, 1)

		var resultErr error

		done := make(chan struct{})

		go func() {
			_, resultErr = runIO(ctx, func() (int, error) {
				<-release
				return 99, nil
			}, func(v int) {
				abandoned <- v
			})

			close(done)
		}()

		synctest.Wait()
		cancel()
		<-done

		if !errors.Is(resultErr, context.Canceled) {
			t.Fatalf("runIO err = %v, want context.Canceled", resultErr)
		}

		close(release)
		synctest.Wait()

		select {
		case got := <-abandoned:
			if got != 99 {
				t.Fatalf("abandoned value = %d, want 99", got)
			}
		default:
			t.Fatal("onAbandon was not called for late-completing callback")
		}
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
		sf, err := c.stage(ctx, &cancelAtEOFReader{data: []byte("payload"), cancel: cancel})
		if !errors.Is(err, context.Canceled) || sf != nil {
			t.Fatalf("stage = (%v, %v), want (nil, context.Canceled)", sf, err)
		}

		// Wait for the background stageCopy goroutine to finish its cleanup/onAbandon.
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

func TestStageCopyMaxInputSizeFailFastBeforeReserve(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{
		opts: defaultOptions(),
		// Quota equals MaxInputSize so reserving an over-limit chunk would
		// fail with a quota error instead of ErrInvalidRequest if not checked first.
		temp: newTempSpace(dir, 4),
	}
	c.opts.Limits.MaxInputSize = 4

	_, err := c.stage(context.Background(), strings.NewReader("12345678"))
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("stage err = %v, want ErrInvalidRequest before reserve", err)
	}

	if c.temp.liveFiles() != 0 || c.temp.liveBytes() != 0 {
		t.Fatalf("leaked temp accounting: files=%d bytes=%d", c.temp.liveFiles(), c.temp.liveBytes())
	}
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

	sf, err := c.stage(context.Background(), strings.NewReader("hand-built"))
	if err != nil {
		t.Fatalf("stage with zero StreamBufferSize: %v", err)
	}
	defer func() { _ = sf.cleanup() }()

	if sf.held != int64(len("hand-built")) {
		t.Fatalf("staged bytes = %d, want %d", sf.held, len("hand-built"))
	}
}
