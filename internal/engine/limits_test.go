// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestResolveWhitelisted(t *testing.T) {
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

func TestResolveWhitelistedConfiguredButNoBasesDenies(t *testing.T) {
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
func TestValidateRequestWithSourceSelfOverwrite(t *testing.T) {
	dir := t.TempDir()
	c := &Converter{opts: defaultOptions()}

	src := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	base := Request{Source: src, Format: "pdf", AutoDetectFilter: true, Overwrite: true}

	t.Run("same path rejected", func(t *testing.T) {
		req := base
		req.Format = "docx"
		req.Destination = src

		if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("same path err = %v, want ErrInvalidRequest mentioning same file", err)
		}
	})

	t.Run("hard link rejected", func(t *testing.T) {
		hard := filepath.Join(dir, "hard.pdf")
		if err := os.Link(src, hard); err != nil {
			t.Fatalf("link: %v", err)
		}

		req := base
		req.Destination = hard

		if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("hard link err = %v, want ErrInvalidRequest mentioning same file", err)
		}
	})

	t.Run("symlink rejected", func(t *testing.T) {
		sym := filepath.Join(dir, "sym.pdf")
		if err := os.Symlink(src, sym); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		req := base
		req.Destination = sym

		if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("symlink err = %v, want ErrInvalidRequest mentioning same file", err)
		}
	})

	t.Run("symlinked directory rejected", func(t *testing.T) {
		alias := filepath.Join(dir, "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Fatalf("symlink dir: %v", err)
		}

		req := base
		req.Format = "docx"
		req.Destination = filepath.Join(alias, "input.docx")

		if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("symlinked dir err = %v, want ErrInvalidRequest mentioning same file", err)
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

		req := Request{Source: srcLink, Destination: target, Format: "pdf", AutoDetectFilter: true, Overwrite: true}
		if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("source symlink err = %v, want ErrInvalidRequest mentioning same file", err)
		}
	})

	t.Run("distinct destination accepted", func(t *testing.T) {
		req := base
		req.Destination = filepath.Join(dir, "output.pdf")

		if _, _, err := c.validateRequestWithSource(req); err != nil {
			t.Fatalf("distinct destination rejected: %v", err)
		}
	})
}

// TestValidateRequestOverwrite verifies the fail-fast half of A3: an existing
// destination is rejected at validation when Overwrite is false, and accepted
// when true.
func TestValidateRequestWithSourceOverwrite(t *testing.T) {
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
	if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("existing dest with Overwrite=false err = %v, want ErrInvalidRequest", err)
	}

	req.Overwrite = true
	if _, _, err := c.validateRequestWithSource(req); err != nil {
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
