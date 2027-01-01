// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func TestBatchDestination(t *testing.T) {
	cases := []struct {
		name   string
		source string
		outdir string
		format string
		want   string
	}{
		{"format extension", "/in/a.docx", "", "pdf", "/in/a.pdf"},
		{"format with dot", "/in/a.docx", "", ".pdf", "/in/a.pdf"},
		{"format padded", "/in/a.docx", "", " .PDF ", "/in/a.PDF"},
		{"outdir override", "/in/a.docx", "/out", "pdf", "/out/a.pdf"},
		{"empty format strips ext", "/in/a.docx", "", "", "/in/a"},
		{"empty format with outdir", "/in/a.docx", "/out", "", "/out/a"},
		{"derived filter extension", "/in/a.docx", "", "png", "/in/a.png"},
		{"derived filter extension outdir", "/in/a.docx", "/out", "png", "/out/a.png"},
		{"no source ext", "/in/a", "", "pdf", "/in/a.pdf"},
		{"format with path traversal sanitized", "/in/a.docx", "/out", "pdf/../../escape", "/out/a.escape"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := batchDestination(c.source, c.outdir, c.format); got != c.want {
				t.Errorf("batchDestination(%q, %q, %q) = %q, want %q", c.source, c.outdir, c.format, got, c.want)
			}
		})
	}
}

// TestBatchExitCode covers stream completion counting and exit status:
// - exitOK (0) only when seen == total and failed == 0.
// - exitFailed (2) on pipeline interruption (seen < total) or all failed.
// - exitPartial (3) on partial batch failure (seen == total, 0 < failed < total).
func TestBatchExitCode(t *testing.T) {
	cases := []struct {
		name   string
		seen   int
		failed int
		total  int
		want   int
	}{
		{
			name:   "all succeeded",
			seen:   3,
			failed: 0,
			total:  3,
			want:   exitOK,
		},
		{
			name:   "all failed",
			seen:   3,
			failed: 3,
			total:  3,
			want:   exitFailed,
		},
		{
			name:   "partial failure (1 of 3 failed)",
			seen:   3,
			failed: 1,
			total:  3,
			want:   exitPartial,
		},
		{
			name:   "partial failure (2 of 3 failed)",
			seen:   3,
			failed: 2,
			total:  3,
			want:   exitPartial,
		},
		{
			name:   "stream broken before any result (seen 0 of 3)",
			seen:   0,
			failed: 0,
			total:  3,
			want:   exitFailed,
		},
		{
			name:   "stream interrupted partially (seen 2 of 3, 0 failed)",
			seen:   2,
			failed: 0,
			total:  3,
			want:   exitFailed,
		},
		{
			name:   "stream interrupted partially (seen 1 of 3, 1 failed)",
			seen:   1,
			failed: 1,
			total:  3,
			want:   exitFailed,
		},
		{
			name:   "single file succeeded",
			seen:   1,
			failed: 0,
			total:  1,
			want:   exitOK,
		},
		{
			name:   "single file failed",
			seen:   1,
			failed: 1,
			total:  1,
			want:   exitFailed,
		},
		{
			name:   "single file broken stream",
			seen:   0,
			failed: 0,
			total:  1,
			want:   exitFailed,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := batchExitCode(c.seen, c.failed, c.total); got != c.want {
				t.Errorf("batchExitCode(seen=%d, failed=%d, total=%d) = %d, want %d",
					c.seen, c.failed, c.total, got, c.want)
			}
		})
	}
}

// TestBatchFailureLine checks the stdout FAIL line: the prefix stays FAIL for
// every failure, and only an unknown terminal status appends the marker inside
// the parentheses (design.md §11.3).
func TestBatchFailureLine(t *testing.T) {
	typed := &loconvert.Error{Code: loconvert.ErrTimeout, Op: "export", Message: "deadline exceeded"}

	cases := []struct {
		name string
		res  *loconvert.Result
		want string
	}{
		{
			name: "failed keeps original line",
			res: &loconvert.Result{
				InputPath:  "a.docx",
				OutputPath: "a.pdf",
				Err:        typed,
				Status:     loconvert.TaskFailed,
			},
			want: fmt.Sprintf("FAIL a.docx -> a.pdf (%s: %v)\n", loconvert.ErrTimeout, typed),
		},
		{
			name: "canceled keeps original line",
			res: &loconvert.Result{
				InputPath:  "a.docx",
				OutputPath: "a.pdf",
				Err:        typed,
				Status:     loconvert.TaskCanceled,
			},
			want: fmt.Sprintf("FAIL a.docx -> a.pdf (%s: %v)\n", loconvert.ErrTimeout, typed),
		},
		{
			name: "unknown appends status marker",
			res: &loconvert.Result{
				InputPath:  "a.docx",
				OutputPath: "a.pdf",
				Err:        typed,
				Status:     loconvert.TaskUnknown,
			},
			want: fmt.Sprintf("FAIL a.docx -> a.pdf (%s: %v, status=unknown)\n", loconvert.ErrTimeout, typed),
		},
		{
			name: "plain error falls back to INTERNAL_ERROR",
			res: &loconvert.Result{
				InputPath:  "a.docx",
				OutputPath: "a.pdf",
				Err:        errors.New("boom"),
				Status:     loconvert.TaskFailed,
			},
			want: "FAIL a.docx -> a.pdf (INTERNAL_ERROR: boom)\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := batchFailureLine(c.res); got != c.want {
				t.Errorf("batchFailureLine() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestBatchFlagShorthandAndPrecedence tests short flags (-f, -n, -o, -r, -P)
// and precedence/override behavior in the batch subcommand, especially -r=false.
func TestBatchFlagShorthandAndPrecedence(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantFormat   string
		wantFilter   string
		wantOutdir   string
		wantReadOnly bool
		wantPWFile   string
	}{
		{
			name: "shorthand parsing",
			args: []string{
				"-f", "pdf",
				"-n", "writer_pdf_Export",
				"-o", "/custom/out",
				"-r=false",
				"-P", "-",
				"file1.docx", "file2.docx",
			},
			wantFormat:   "pdf",
			wantFilter:   "writer_pdf_Export",
			wantOutdir:   "/custom/out",
			wantReadOnly: false,
			wantPWFile:   "-",
		},
		{
			name:         "default read-only is true",
			args:         []string{"-f", "pdf", "file1.docx"},
			wantFormat:   "pdf",
			wantReadOnly: true,
		},
		{
			name: "precedence later flags take effect",
			args: []string{
				"-f", "doc", "--format", "pdf",
				"--filter", "filter1", "-n", "filter2",
				"-o", "/dir1", "--outdir", "/dir2",
				"-r=true", "-r=false",
				"--password-file", "f1", "-P", "-",
				"file1.docx",
			},
			wantFormat:   "pdf",
			wantFilter:   "filter2",
			wantOutdir:   "/dir2",
			wantReadOnly: false,
			wantPWFile:   "-",
		},
		{
			name:         "long read-only overridden by short -r=false",
			args:         []string{"--read-only=true", "-r=false", "-f", "pdf", "file1.docx"},
			wantFormat:   "pdf",
			wantReadOnly: false,
		},
		{
			name:         "short read-only overridden by long --read-only=false",
			args:         []string{"-r=true", "--read-only=false", "-f", "pdf", "file1.docx"},
			wantFormat:   "pdf",
			wantReadOnly: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var flags batchFlags

			fs := newBatchFlagSet(&flags)
			if err := fs.Parse(c.args); err != nil {
				t.Fatalf("fs.Parse: %v", err)
			}

			if flags.format != c.wantFormat {
				t.Errorf("format = %q, want %q", flags.format, c.wantFormat)
			}

			if flags.filterName != c.wantFilter {
				t.Errorf("filterName = %q, want %q", flags.filterName, c.wantFilter)
			}

			if flags.outdir != c.wantOutdir {
				t.Errorf("outdir = %q, want %q", flags.outdir, c.wantOutdir)
			}

			if flags.readOnly != c.wantReadOnly {
				t.Errorf("readOnly = %v, want %v", flags.readOnly, c.wantReadOnly)
			}

			if flags.passwordFile != c.wantPWFile {
				t.Errorf("passwordFile = %q, want %q", flags.passwordFile, c.wantPWFile)
			}
		})
	}
}

func TestBatchUsage(t *testing.T) {
	out := captureStderr(t, batchUsage)
	for _, exp := range []string{
		"Usage:\n  loctl batch (--format F | --filter N) [flags] FILE...",
		"-f, --format F",
		"-n, --filter N",
		"-o, --outdir D",
		"-r, --read-only",
		"--passwords P",
		"-P, --password-file F",
		"'-' for stdin",
		"-r=false",
		"-h, --help",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("batchUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

// TestResolvePasswords covers per-file password mapping, including the empty
// entries used for unencrypted files in a mixed batch.
func TestResolvePasswords(t *testing.T) {
	got, err := resolvePasswords("alpha,,gamma", "", 3)
	if err != nil {
		t.Fatalf("resolvePasswords: %v", err)
	}

	want := []string{"alpha", "", "gamma"}
	if !slices.Equal(got, want) {
		t.Fatalf("resolvePasswords = %v, want %v", got, want)
	}

	plain, err := resolvePasswords("", "", 2)
	if err != nil || len(plain) != 2 || plain[0] != "" || plain[1] != "" {
		t.Fatalf("no-spec result = %v / %v", plain, err)
	}

	if _, err := resolvePasswords("a,b", "", 3); err == nil {
		t.Fatal("a mismatched --passwords count must be rejected")
	}
}

// TestResolvePasswordsFile checks the line-based form (commas allowed, CRLF
// tolerated, empty line means no password).
func TestResolvePasswordsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passwords.txt")

	content := "alpha,with,commas\r\n\r\nbeta\r\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	got, err := resolvePasswords("", path, 3)
	if err != nil {
		t.Fatalf("resolvePasswords(file): %v", err)
	}

	want := []string{"alpha,with,commas", "", "beta"}
	if !slices.Equal(got, want) {
		t.Fatalf("resolvePasswords = %v, want %v", got, want)
	}

	if _, err := resolvePasswords("", path, 2); err == nil {
		t.Fatal("a mismatched line count must be rejected")
	}
}

// TestResolvePasswordsFilePermissions checks the batch-side password file
// consumer accepts owner-only files and rejects group/world-accessible ones
// with actionable guidance that never echoes the secret.
func TestResolvePasswordsFilePermissions(t *testing.T) {
	const secret = "do-not-echo-me"

	cases := []struct {
		name    string
		mode    os.FileMode
		allowed bool
	}{
		{name: "owner only", mode: 0o600, allowed: true},
		{name: "group readable", mode: 0o640, allowed: false},
		{name: "world readable", mode: 0o644, allowed: false},
		{name: "world readable writable", mode: 0o666, allowed: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pws, err := resolvePasswords("", writePasswordFile(t, secret+"\n", tc.mode), 1)
			if tc.allowed {
				if err != nil {
					t.Fatalf("rejected mode %04o: %v", tc.mode, err)
				}

				if len(pws) != 1 || pws[0] != secret {
					t.Errorf("passwords = %v, want [%s]", pws, secret)
				}
				return
			}

			if err == nil {
				t.Fatalf("accepted mode %04o", tc.mode)
			}

			if !strings.Contains(err.Error(), "chmod 600") {
				t.Errorf("error lacks chmod guidance: %v", err)
			}

			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaked the password: %v", err)
			}
		})
	}
}

// TestBatchPasswordsMutuallyExclusive verifies the CLI rejects both forms at
// once without contacting LibreOffice.
func TestBatchPasswordsMutuallyExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passwords.txt")
	if err := os.WriteFile(path, []byte("a\n"), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	code := run([]string{"batch", "--format", "pdf", "--passwords", "a", "--password-file", path, "a.docx"})
	if code != exitUsage {
		t.Fatalf("run(batch with both password forms) = %d, want %d", code, exitUsage)
	}
}

// TestResolvePasswordsStdin checks the '-' form reads passwords from stdin
// (one password per line, CRLF tolerated, empty line means no encryption).
// The stand-in is deliberately world-readable: the '-' form must bypass the
// password-file permission check entirely, so a 0600 file would hide a
// regression that applies that check to stdin.
func TestResolvePasswordsStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdin_passwords.txt")

	content := "alpha,with,commas\r\n\r\ngamma\n"
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("write stdin stand-in: %v", err)
	}

	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("chmod stdin stand-in: %v", err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open stdin stand-in: %v", err)
	}

	orig := os.Stdin
	os.Stdin = f

	t.Cleanup(func() {
		os.Stdin = orig
		_ = f.Close()
	})

	got, err := resolvePasswords("", "-", 3)
	if err != nil {
		t.Fatalf("resolvePasswords(stdin): %v", err)
	}

	want := []string{"alpha,with,commas", "", "gamma"}
	if !slices.Equal(got, want) {
		t.Fatalf("resolvePasswords = %v, want %v", got, want)
	}
}

// TestResolvePasswordsStdinLineCountMismatch checks that stdin reading fails
// when the line count doesn't match the number of files. The stand-in is
// deliberately world-readable: the '-' form must bypass the password-file
// permission check entirely.
func TestResolvePasswordsStdinLineCountMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdin_mismatch.txt")

	content := "p1\np2\n"
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("write stdin stand-in: %v", err)
	}

	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("chmod stdin stand-in: %v", err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open stdin stand-in: %v", err)
	}

	orig := os.Stdin
	os.Stdin = f

	t.Cleanup(func() {
		os.Stdin = orig
		_ = f.Close()
	})

	if _, err := resolvePasswords("", "-", 3); err == nil {
		t.Fatal("a mismatched line count from stdin must be rejected")
	}
}

func TestBatchFormatPathTraversalRejected(t *testing.T) {
	code := run([]string{"batch", "--format", "pdf/../../escape", "a.docx"})
	if code != exitUsage {
		t.Errorf("run(batch with traversal format) = %d, want %d", code, exitUsage)
	}
}

func TestBatchSelfOverwriteRejected(t *testing.T) {
	// Filter-only derives .pdf: when the source itself is a .pdf and no outdir
	// separates the destination, destination == source must be rejected.
	withMockConverter(t, &fakeConverterClient{caps: batchTestCaps()})

	code := run([]string{"batch", "--filter", "writer_pdf_Export", "/tmp/a.pdf"})
	if code != exitUsage {
		t.Errorf("run(batch with self-overwrite) = %d, want %d", code, exitUsage)
	}
}

func TestResolveBatchFormat(t *testing.T) {
	cases := []struct {
		name       string
		format     string
		filterName string
		wantFormat string
		wantCode   int
		wantOK     bool
	}{
		{"format only does not query capabilities", "pdf", "", "pdf", exitOK, true},
		{"filter-only derives first extension", "", "writer_png_Export", "png", exitOK, true},
		{"filter-only skips leading dot in extension", "", "writer_jpg_Export", "jpg", exitOK, true},
		{"matching format and filter accepted", "pdf", "writer_pdf_Export", "pdf", exitOK, true},
		{"case and dot normalized for match", ".PDF", "writer_pdf_Export", ".PDF", exitOK, true},
		{"alias in secondary extension matches", "jpeg", "writer_jpg_Export", "jpeg", exitOK, true},
		{"conflicting format and filter rejected", "pdf", "writer_png_Export", "", exitUsage, false},
		{"format alias differing from filter rejected", "jpg", "writer_pdf_Export", "", exitUsage, false},
		{"unknown filter rejected", "", "no_such_filter", "", exitUsage, false},
		{"non-export filter rejected", "", "import_only_filter", "", exitUsage, false},
		{"non-export filter rejected even with format", "pdf", "import_only_filter", "", exitUsage, false},
		{"filter without extensions requires format", "", "no_ext_filter", "", exitUsage, false},
		{"filter without extensions matches via Type", "CUSTOM_MEDIA_TYPE", "no_ext_filter", "CUSTOM_MEDIA_TYPE", exitOK, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeConverterClient{caps: batchTestCaps()}

			got, code, ok := resolveBatchFormat(t.Context(), c, tc.format, tc.filterName)
			if got != tc.wantFormat || code != tc.wantCode || ok != tc.wantOK {
				t.Fatalf("resolveBatchFormat(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.format, tc.filterName, got, code, ok, tc.wantFormat, tc.wantCode, tc.wantOK)
			}
		})
	}

	t.Run("capabilities error exits failed", func(t *testing.T) {
		c := &fakeConverterClient{capsErr: errors.New("boom")}

		_, code, ok := resolveBatchFormat(t.Context(), c, "", "writer_pdf_Export")
		if ok || code != exitFailed {
			t.Fatalf("got code=%d ok=%v, want exitFailed", code, ok)
		}
	})

	t.Run("nil capabilities exits failed", func(t *testing.T) {
		c := &fakeConverterClient{}

		_, code, ok := resolveBatchFormat(t.Context(), c, "", "writer_pdf_Export")
		if ok || code != exitFailed {
			t.Fatalf("got code=%d ok=%v, want exitFailed", code, ok)
		}
	})
}

func TestCmdBatchFilterFormatResolution(t *testing.T) {
	dir := t.TempDir()
	srcDocx := filepath.Join(dir, "a.docx")
	srcRaw := filepath.Join(dir, "rawdata")

	for _, src := range []string{srcDocx, srcRaw} {
		if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	t.Run("filter-only derives extension for destination", func(t *testing.T) {
		var gotReqs []*loconvert.Request

		withMockConverter(t, &fakeConverterClient{
			caps: batchTestCaps(),
			convertStreamFn: func(_ context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					for req := range in {
						gotReqs = append(gotReqs, req)
						out <- &loconvert.Result{
							InputPath:  req.InputPath,
							OutputPath: req.OutputPath,
							FilterName: req.FilterName,
							Status:     loconvert.TaskSucceeded,
						}
					}
				}()
				return out
			},
		})

		code := cmdBatch(t.Context(), []string{"--filter", "writer_png_Export", srcDocx, srcRaw}, invalidConfig)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d", code, exitOK)
		}

		wantDests := []string{filepath.Join(dir, "a.png"), filepath.Join(dir, "rawdata.png")}
		for i, req := range gotReqs {
			if req.OutputPath != wantDests[i] || req.FilterName != "writer_png_Export" || req.OutputFormat != "" {
				t.Fatalf("req[%d] = %+v, want OutputPath=%s FilterName=writer_png_Export OutputFormat empty", i, req, wantDests[i])
			}
		}
	})

	t.Run("conflicting filter and format exits before streaming", func(t *testing.T) {
		streamCalled := false

		withMockConverter(t, &fakeConverterClient{
			caps: batchTestCaps(),
			convertStreamFn: func(context.Context, <-chan *loconvert.Request) <-chan *loconvert.Result {
				streamCalled = true
				return nil
			},
		})

		stderr := captureStderr(t, func() {
			code := cmdBatch(t.Context(), []string{"--filter", "writer_png_Export", "--format", "pdf", srcDocx}, invalidConfig)
			if code != exitUsage {
				t.Errorf("exit = %d, want %d", code, exitUsage)
			}
		})

		if streamCalled {
			t.Error("ConvertStream called despite format/filter conflict")
		}

		if !strings.Contains(stderr, "conflicts with --filter") {
			t.Errorf("stderr = %q, want conflict message", stderr)
		}
	})
}

func TestBatchUserSecurityProtection(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"file other user", []string{"batch", "--format", "pdf", "~root/test.docx"}},
		{"outdir other user", []string{"batch", "--format", "pdf", "-o", "~admin/out", "test.docx"}},
		{"password file other user", []string{"batch", "--format", "pdf", "-P", "~alice/.pwd", "test.docx"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stderr := captureStderr(t, func() {
				code := run(tc.args)
				if code != exitUsage {
					t.Errorf("run(%v) = %d, want %d", tc.args, code, exitUsage)
				}
			})
			if !strings.Contains(stderr, "expanding ~<user> paths is not allowed for security reasons") {
				t.Errorf("stderr missing security reason, got:\n%s", stderr)
			}
		})
	}
}

func TestBatchHomePathSupported(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)

	pwFile := filepath.Join(tempHome, ".lo_test_batch_pw")
	if err := os.WriteFile(pwFile, []byte("pw1\npw2\n"), 0o600); err != nil {
		t.Fatalf("failed to write test pw file: %v", err)
	}

	pws, err := resolvePasswords("", "~/.lo_test_batch_pw", 2)
	if err != nil {
		t.Fatalf("resolvePasswords(~/.lo_test_batch_pw) err = %v", err)
	}

	if len(pws) != 2 || pws[0] != "pw1" || pws[1] != "pw2" {
		t.Fatalf("resolvePasswords() = %v, want [pw1 pw2]", pws)
	}
}

func TestCmdBatchValidations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	src := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	subDir := filepath.Join(dir, "sub")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	dup := filepath.Join(subDir, "input.docx")
	if err := os.WriteFile(dup, []byte("data"), 0o600); err != nil {
		t.Fatalf("write dup: %v", err)
	}

	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o700); err != nil {
		t.Fatalf("mkdir out: %v", err)
	}

	pwFile := writePasswordFile(t, "pw\n", 0o600)

	// Guard against false-positive passes from invalidConfig: validation failures
	// must trigger before newConverter is ever called.
	withMockConverter(t, &fakeConverterClient{})

	cases := []struct {
		name    string
		args    []string
		want    int
		wantErr string
	}{
		{"help flag", []string{"--help"}, exitOK, ""},
		{"invalid flag", []string{"--invalid-flag"}, exitUsage, "flag provided but not defined"},
		{"no files", []string{"--format", "pdf"}, exitUsage, "requires at least one FILE"},
		{"missing format and filter", []string{src}, exitUsage, "requires --format or --filter"},
		{"format traversal", []string{"--format", "../pdf", src}, exitUsage, "path separators"},
		{"format dot-only", []string{"--format", ".", src}, exitUsage, "format must contain a name"},
		{"whitespace-only filter", []string{"--filter", "   ", src}, exitUsage, "leading or trailing whitespace"},
		{"padded filter", []string{"--filter", " writer_pdf_Export ", src}, exitUsage, "leading or trailing whitespace"},
		{"outdir missing", []string{"--format", "pdf", "--outdir", filepath.Join(dir, "missing-out"), src}, exitUsage, "is not a directory"},
		{"missing password file", []string{"--format", "pdf", "--password-file", filepath.Join(dir, "no-pw"), src}, exitUsage, "open password file"},
		{"mismatched passwords count", []string{"--format", "pdf", "--passwords", "p1,p2", src}, exitUsage, "--passwords has 2 entries, want 1"},
		{"mutually exclusive passwords", []string{"--format", "pdf", "--passwords", "p1", "-P", pwFile, src}, exitUsage, "mutually exclusive"},
		{"destination collision", []string{"--format", "pdf", "--outdir", outDir, src, dup}, exitUsage, "map to the same output path"},
		{"invalid interaction policy", []string{"--format", "pdf", "--interaction-policy", "invalid", src}, exitUsage, "unknown interaction policy"},
		{"invalid filter-data json", []string{"--format", "pdf", "--filter-data", "null", src}, exitUsage, "--filter-data"},
		{"invalid load-options json", []string{"--format", "pdf", "--load-options", "{bad", src}, exitUsage, "--load-options"},
		{"invalid store-options json", []string{"--format", "pdf", "--store-options", "[]", src}, exitUsage, "--store-options"},
		{"forbidden interaction log tilde", []string{"--format", "pdf", "--interaction-log", "~root/out.log", src}, exitUsage, "--interaction-log"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got int

			stderr := captureStderr(t, func() {
				got = cmdBatch(ctx, tc.args, invalidConfig)
			})
			if got != tc.want {
				t.Fatalf("cmdBatch(%v) = %d, want %d (stderr=%q)", tc.args, got, tc.want, stderr)
			}

			if tc.wantErr != "" && !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestCmdBatchExecutionAndExitCodes(t *testing.T) {
	dir := t.TempDir()
	srcA := filepath.Join(dir, "a.docx")
	srcB := filepath.Join(dir, "b.docx")
	outDir := filepath.Join(dir, "out")

	if err := os.Mkdir(outDir, 0o700); err != nil {
		t.Fatalf("mkdir out: %v", err)
	}

	t.Run("all succeed", func(t *testing.T) {
		withMockConverter(t, &fakeConverterClient{})

		code := cmdBatch(t.Context(), []string{"--format", "pdf", "--outdir", outDir, srcA, srcB}, invalidConfig)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d", code, exitOK)
		}
	})

	t.Run("forwards filter-data, load-options and store-options", func(t *testing.T) {
		var gotReqs []*loconvert.Request

		withMockConverter(t, &fakeConverterClient{
			convertStreamFn: func(_ context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					for req := range in {
						gotReqs = append(gotReqs, req)
						out <- &loconvert.Result{
							InputPath:  req.InputPath,
							OutputPath: req.OutputPath,
							FilterName: "writer_pdf_Export",
							Status:     loconvert.TaskSucceeded,
						}
					}
				}()
				return out
			},
		})

		code := cmdBatch(t.Context(), []string{
			"--format", "pdf",
			"--outdir", outDir,
			"--filter-data", `{"Quality":85}`,
			"--load-options", `{"Zoom":100}`,
			"--store-options", `{"FilterOptions":"UTF8,LF","NoThumbnail":true}`,
			srcA, srcB,
		}, invalidConfig)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d", code, exitOK)
		}

		if len(gotReqs) != 2 {
			t.Fatalf("captured %d requests, want 2", len(gotReqs))
		}

		for i, req := range gotReqs {
			if req.FilterData["Quality"] != int32(85) ||
				req.LoadOptions["Zoom"] != int32(100) ||
				req.StoreOptions["FilterOptions"] != "UTF8,LF" ||
				req.StoreOptions["NoThumbnail"] != true {
				t.Fatalf("request[%d] = %+v", i, req)
			}
		}
	})

	t.Run("partial failure returns exitPartial", func(t *testing.T) {
		withMockConverter(t, &fakeConverterClient{
			convertStreamFn: func(_ context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					idx := 0

					for req := range in {
						var err error

						status := loconvert.TaskSucceeded

						if idx == 1 {
							err = &loconvert.Error{Code: loconvert.ErrWrongPassword, Op: "load", Message: "bad pw"}
							status = loconvert.TaskFailed
						}

						out <- &loconvert.Result{
							InputPath:  req.InputPath,
							OutputPath: req.OutputPath,
							FilterName: "writer_pdf_Export",
							Status:     status,
							Err:        err,
						}

						idx++
					}
				}()
				return out
			},
		})

		code := cmdBatch(t.Context(), []string{"--format", "pdf", "--outdir", outDir, srcA, srcB}, invalidConfig)
		if code != exitPartial {
			t.Fatalf("exit = %d, want %d", code, exitPartial)
		}
	})

	t.Run("all fail returns exitFailed", func(t *testing.T) {
		withMockConverter(t, &fakeConverterClient{
			convertStreamFn: func(_ context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					for req := range in {
						out <- &loconvert.Result{
							InputPath:  req.InputPath,
							OutputPath: req.OutputPath,
							Status:     loconvert.TaskFailed,
							Err:        errors.New("boom"),
						}
					}
				}()
				return out
			},
		})

		code := cmdBatch(t.Context(), []string{"--format", "pdf", "--outdir", outDir, srcA, srcB}, invalidConfig)
		if code != exitFailed {
			t.Fatalf("exit = %d, want %d", code, exitFailed)
		}
	})

	t.Run("interaction log home expansion and failure upgrades exitOK", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)

		withMockConverter(t, &fakeConverterClient{
			convertStreamFn: func(ctx context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					for req := range in {
						req.InteractionHandler.Handle(ctx, loconvert.InteractionEvent{
							Type:     "com.sun.star.task.DocumentPasswordRequest2",
							Document: req.InputPath,
							Mode:     "PASSWORD_ENTER",
						})

						out <- &loconvert.Result{
							InputPath:  req.InputPath,
							OutputPath: req.OutputPath,
							FilterName: "writer_pdf_Export",
							Status:     loconvert.TaskSucceeded,
						}
					}
				}()
				return out
			},
		})

		if code := cmdBatch(
			t.Context(),
			[]string{"--format", "pdf", "--outdir", outDir, "--interaction-policy", "observe", "--interaction-log", "~/batch.log", srcA, srcB},
			invalidConfig,
		); code != exitOK {
			t.Fatalf("exit = %d, want %d", code, exitOK)
		}

		data, err := os.ReadFile(filepath.Join(home, "batch.log"))
		if err != nil || !strings.Contains(string(data), "PASSWORD_ENTER") {
			t.Fatalf("interaction log = %q, err = %v", string(data), err)
		}

		badLog := t.TempDir()
		if code := cmdBatch(
			t.Context(),
			[]string{"--format", "pdf", "--outdir", outDir, "--interaction-policy", "observe", "--interaction-log", badLog, srcA, srcB},
			invalidConfig,
		); code != exitFailed {
			t.Fatalf("exit with unwritable log = %d, want %d", code, exitFailed)
		}
	})

	t.Run("interrupted stream returns exitFailed", func(t *testing.T) {
		withMockConverter(t, &fakeConverterClient{
			convertStreamFn: func(_ context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
				out := make(chan *loconvert.Result)
				go func() {
					defer close(out)

					for range in {
						break
					}

					for range in {
					}
				}()
				return out
			},
		})

		if code := cmdBatch(t.Context(), []string{"--format", "pdf", "--outdir", outDir, srcA, srcB}, invalidConfig); code != exitFailed {
			t.Fatalf("exit = %d, want %d", code, exitFailed)
		}
	})
}

func batchTestCaps() *loconvert.Capabilities {
	return &loconvert.Capabilities{
		Filters: []loconvert.FilterView{
			{Name: "writer_pdf_Export", Type: "pdf_Portable_Document_Format", Export: true, Extensions: []string{"pdf"}},
			{Name: "writer_png_Export", Type: "png_Portable_Network_Graphics", Export: true, Extensions: []string{"png"}},
			{Name: "writer_jpg_Export", Type: "jpeg_Portable_Network_Graphics", Export: true, Extensions: []string{".jpg", "jpeg"}},
			{Name: "writer8", Type: "writer8", Export: true, Extensions: []string{"odt"}},
			{Name: "import_only_filter", Type: "import_only", Export: false, Extensions: []string{"xyz"}},
			{Name: "no_ext_filter", Type: "custom_Media_Type", Export: true},
		},
	}
}
