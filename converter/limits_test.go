package converter

import (
	"context"
	"errors"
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

func TestCheckWhitelist(t *testing.T) {
	dir := t.TempDir()

	allowed := filepath.Join(dir, "in")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	c := &Converter{opts: defaultOptions()}
	c.opts.Limits.AllowedDirs = []string{allowed}

	inside := filepath.Join(allowed, "ok.docx")
	if err := c.checkWhitelist(inside); err != nil {
		t.Fatalf("inside path rejected: %v", err)
	}
	// A missing file inside an allowed directory is still whitelisted (the
	// whitelist compares locations, not existence).
	if err := c.checkWhitelist(filepath.Join(allowed, "missing.docx")); err != nil {
		t.Fatalf("missing inside path rejected: %v", err)
	}

	outside := filepath.Join(dir, "other", "bad.docx")
	if err := c.checkWhitelist(outside); err == nil {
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

	if err := c.checkWhitelist(symlink); err == nil {
		t.Fatal("symlink escape accepted")
	}

	// Empty whitelist means the feature is off.
	c.opts.Limits.AllowedDirs = nil
	if err := c.checkWhitelist("/anywhere/else"); err != nil {
		t.Fatalf("disabled whitelist rejected a path: %v", err)
	}
}

func TestCheckSourcePath(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "in.docx")
	if err := os.WriteFile(file, []byte("12345"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := &Converter{opts: defaultOptions()}
	if err := c.checkSourcePath(file); err != nil {
		t.Fatalf("regular file rejected: %v", err)
	}

	if err := c.checkSourcePath(filepath.Join(dir, "gone.docx")); err == nil {
		t.Fatal("missing source accepted")
	}

	if err := c.checkSourcePath(dir); err == nil {
		t.Fatal("directory accepted as source")
	}

	c.opts.Limits.MaxInputSize = 4
	if err := c.checkSourcePath(file); err == nil {
		t.Fatal("oversized input accepted")
	}

	if err := c.checkSourcePath(file); !errors.Is(err, ErrInvalidRequest) {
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

		sf, err := c.stage(context.Background(), strings.NewReader("hello world"))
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

		_, err := c.stage(context.Background(), strings.NewReader("too long"))
		if err == nil {
			t.Fatal("oversized staging accepted")
		}

		if !errors.Is(err, ErrIO) {
			t.Fatalf("err = %v, want ErrIO chain", err)
		}
	})

	t.Run("max input size enforced", func(t *testing.T) {
		c := newConv(t.TempDir(), 1<<20, 1<<20, 3)

		_, err := c.stage(context.Background(), strings.NewReader("too long"))
		if err == nil {
			t.Fatal("oversized input accepted")
		}

		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest chain", err)
		}
	})

	t.Run("quota backpressure and cancel", func(t *testing.T) {
		c := newConv(t.TempDir(), 4, 1<<20, 0)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)

		go func() {
			_, err := c.stage(ctx, strings.NewReader(strings.Repeat("x", 100)))
			done <- err
		}()

		cancel()

		if err := <-done; err == nil {
			t.Fatal("staging over quota did not block/cancel")
		}
	})
}
