// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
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
		if err := s.reserve(context.Background(), 50); err != nil {
			t.Fatalf("reserve: %v", err)
		}

		done := make(chan struct{})

		go func() {
			_ = s.reserve(context.Background(), 10)

			close(done)
		}()

		time.Sleep(20 * time.Millisecond)
		s.release(50)
		<-done

		if s.waitTotal() <= 0 {
			t.Fatalf("waitTotal = %d, want > 0", s.waitTotal())
		}

		s.release(10)
	})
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

func TestReusableFailure(t *testing.T) {
	cases := []struct {
		err  *Error
		want bool
	}{
		{nil, false},
		{&Error{Code: CodeInvalidRequest}, true},
		{&Error{Code: CodeUnsupportedFormat}, true},
		{&Error{Code: CodeFilterNotFound}, true},
		{&Error{Code: CodeAmbiguousFilter}, true},
		{&Error{Code: CodeEncryptedDocument}, true},
		{&Error{Code: CodeIO}, true},
		{&Error{Code: CodeOutputInvalid}, true},
		{&Error{Code: CodeClosed}, false},
		{&Error{Code: CodeTimeout}, false},
		{&Error{Code: CodeProtocol}, false},
		{&Error{Code: CodeConnection}, false},
		{&Error{Code: CodeQueueFull}, false},
		{&Error{Code: CodeCleanupFailed}, false},
		{&Error{Code: CodeInternal}, false},
	}

	for _, c := range cases {
		got := reusableFailure(c.err)
		if got != c.want {
			t.Errorf("reusableFailure(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestValidateRequestComprehensive(t *testing.T) {
	dir := t.TempDir()

	sourceFile := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(sourceFile, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	destFile := filepath.Join(dir, "output.pdf")

	c := &Converter{opts: defaultOptions()}

	t.Run("valid request passes", func(t *testing.T) {
		req := Request{
			Source:           sourceFile,
			Destination:      destFile,
			Format:           "pdf",
			AutoDetectFilter: true,
		}
		if err := c.validateRequest(req); err != nil {
			t.Fatalf("valid request failed: %v", err)
		}
	})

	t.Run("empty format and filter name", func(t *testing.T) {
		req := Request{
			Source:      sourceFile,
			Destination: destFile,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("empty format err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("autodetect false without filter name", func(t *testing.T) {
		req := Request{
			Source:           sourceFile,
			Destination:      destFile,
			Format:           "pdf",
			AutoDetectFilter: false,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("autodetect false without filter name err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("no source or source reader", func(t *testing.T) {
		req := Request{
			Destination:      destFile,
			Format:           "pdf",
			AutoDetectFilter: true,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("no source err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("both source and source reader", func(t *testing.T) {
		req := Request{
			Source:           sourceFile,
			SourceReader:     strings.NewReader("data"),
			Destination:      destFile,
			Format:           "pdf",
			AutoDetectFilter: true,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("both source err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("no destination or destination writer", func(t *testing.T) {
		req := Request{
			Source:           sourceFile,
			Format:           "pdf",
			AutoDetectFilter: true,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("no destination err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("both destination and destination writer", func(t *testing.T) {
		req := Request{
			Source:            sourceFile,
			Destination:       destFile,
			DestinationWriter: &bytes.Buffer{},
			Format:            "pdf",
			AutoDetectFilter:  true,
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("both destination err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("invalid property maps fails validateRequest", func(t *testing.T) {
		req := Request{
			Source:           sourceFile,
			Destination:      destFile,
			Format:           "pdf",
			AutoDetectFilter: true,
			LoadOptions:      map[string]any{"Hidden": false}, // Protected key
		}
		if err := c.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("protected LoadOptions in validateRequest err = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("destination outside whitelist fails validateRequest", func(t *testing.T) {
		conv := &Converter{opts: defaultOptions()}
		conv.opts.Limits.AllowedDirs = []string{dir}
		conv.allowedDirs = resolveAllowedDirs(conv.opts.Limits.AllowedDirs)

		req := Request{
			Source:           sourceFile,
			Destination:      filepath.Join(t.TempDir(), "forbidden.pdf"),
			Format:           "pdf",
			AutoDetectFilter: true,
		}
		if err := conv.validateRequest(req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("destination outside whitelist err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestFormatKey(t *testing.T) {
	filter := uno.Filter{Extensions: []string{"pdf", "x"}}
	if got := formatKey("pdf", filter); got != "pdf" {
		t.Fatalf("formatKey with explicit format got %q, want pdf", got)
	}

	filterSingle := uno.Filter{Extensions: []string{"DOCX"}}
	if got := formatKey("", filterSingle); got != "docx" {
		t.Fatalf("formatKey with single extension got %q, want docx", got)
	}

	filterMulti := uno.Filter{Extensions: []string{"docx", "doc"}}
	if got := formatKey("", filterMulti); got != "" {
		t.Fatalf("formatKey with multi extensions got %q, want empty", got)
	}

	filterNone := uno.Filter{Extensions: nil}
	if got := formatKey("", filterNone); got != "" {
		t.Fatalf("formatKey with no extensions got %q, want empty", got)
	}
}

func TestCapabilitiesViewNil(t *testing.T) {
	if got := capabilitiesView("127.0.0.1:2002", time.Now(), nil); got != nil {
		t.Fatalf("capabilitiesView(nil) = %v, want nil", got)
	}
}
