// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// TestResolveConvertPasswordSources covers the flag / file / environment
// precedence and the mutual-exclusion rule (C-M5: keep secrets out of the
// process list and shell history).
func TestResolveConvertPasswordSources(t *testing.T) {
	t.Setenv("LO_PASSWORD", "from-env")

	if got, err := resolveConvertPassword("from-flag", ""); err != nil || got != "from-flag" {
		t.Fatalf("flag source = %q / %v", got, err)
	}

	if got, err := resolveConvertPassword("", ""); err != nil || got != "from-env" {
		t.Fatalf("env source = %q / %v", got, err)
	}

	path := filepath.Join(t.TempDir(), "pw.txt")
	if err := os.WriteFile(path, []byte("from-file\r\nsecond line ignored\n"), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	if got, err := resolveConvertPassword("", path); err != nil || got != "from-file" {
		t.Fatalf("file source = %q / %v", got, err)
	}

	if _, err := resolveConvertPassword("from-flag", path); err == nil {
		t.Fatal("--password with --password-file must be rejected")
	}
}

// TestResolveConvertPasswordStdin checks the '-' form reads the first line
// from stdin. The stand-in is deliberately world-readable: the '-' form must
// bypass the password-file permission check entirely, so a 0600 file would
// hide a regression that applies that check to stdin.
func TestResolveConvertPasswordStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdin.txt")
	if err := os.WriteFile(path, []byte("from-stdin\n"), 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("write stdin stand-in: %v", err)
	}

	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // deliberately world-readable stdin stand-in to prove '-' bypasses permission checks.
		t.Fatalf("chmod stdin stand-in: %v", err)
	}

	f, err := os.Open(path) //nolint:gosec // test-controlled path.
	if err != nil {
		t.Fatalf("open stdin stand-in: %v", err)
	}

	orig := os.Stdin
	os.Stdin = f

	t.Cleanup(func() {
		os.Stdin = orig
		_ = f.Close()
	})

	if got, err := resolveConvertPassword("", "-"); err != nil || got != "from-stdin" {
		t.Fatalf("stdin source = %q / %v", got, err)
	}
}

// TestResolveConvertPasswordNoLeak checks error messages never echo the
// password value itself.
func TestResolveConvertPasswordNoLeak(t *testing.T) {
	secret := "do-not-echo-me"

	_, err := resolveConvertPassword(secret, "/nonexistent/password-file")
	if err == nil {
		t.Fatal("mutually exclusive sources must fail")
	}

	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the password: %v", err)
	}

	_, err = resolveConvertPassword("", "/nonexistent/password-file")
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("missing-file error = %v", err)
	}
}

// TestResolveConvertPasswordFilePermissions checks the convert-side password
// file consumer accepts owner-only files and rejects group/world-accessible
// ones with actionable guidance that never echoes the secret.
func TestResolveConvertPasswordFilePermissions(t *testing.T) {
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
			pw, err := resolveConvertPassword("", writePasswordFile(t, secret+"\n", tc.mode))
			if tc.allowed {
				if err != nil {
					t.Fatalf("rejected mode %04o: %v", tc.mode, err)
				}

				if pw != secret {
					t.Errorf("password = %q, want %q", pw, secret)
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

// TestConvertPasswordFileMissing checks the CLI rejects an unreadable
// password file before contacting LibreOffice.
func TestConvertPasswordFileMissing(t *testing.T) {
	code := run([]string{"convert", "a.docx", "a.pdf", "--format", "pdf", "--password-file", "/nonexistent/pw"})
	if code != exitUsage {
		t.Fatalf("run(convert with missing password file) = %d, want %d", code, exitUsage)
	}
}

// TestConvertFlagShorthandAndPrecedence tests short flags (-f, -n, -r, -p, -P)
// and precedence/override behavior in the convert subcommand, especially -r=false.
func TestConvertFlagShorthandAndPrecedence(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantFormat   string
		wantFilter   string
		wantReadOnly bool
		wantPassword string
		wantPWFile   string
	}{
		{
			name: "shorthand parsing",
			args: []string{
				"-f", "pdf",
				"-n", "writer_pdf_Export",
				"-r=false",
				"-p", "secret123",
				"-P", "pwfile.txt",
				"src.docx", "dst.pdf",
			},
			wantFormat:   "pdf",
			wantFilter:   "writer_pdf_Export",
			wantReadOnly: false,
			wantPassword: "secret123",
			wantPWFile:   "pwfile.txt",
		},
		{
			name:         "default read-only is true",
			args:         []string{"-f", "pdf", "src.docx", "dst.pdf"},
			wantFormat:   "pdf",
			wantReadOnly: true,
		},
		{
			name: "precedence later flags take effect",
			args: []string{
				"-f", "doc", "--format", "pdf",
				"--filter", "filter1", "-n", "filter2",
				"-r=false", "-r=true",
				"-p", "p1", "--password", "p2",
				"--password-file", "f1", "-P", "-",
				"src.docx", "dst.pdf",
			},
			wantFormat:   "pdf",
			wantFilter:   "filter2",
			wantReadOnly: true,
			wantPassword: "p2",
			wantPWFile:   "-",
		},
		{
			name:         "long read-only overridden by short -r=false",
			args:         []string{"--read-only=true", "-r=false", "-f", "pdf", "src.docx", "dst.pdf"},
			wantFormat:   "pdf",
			wantReadOnly: false,
		},
		{
			name:         "short read-only overridden by long --read-only=false",
			args:         []string{"-r=true", "--read-only=false", "-f", "pdf", "src.docx", "dst.pdf"},
			wantFormat:   "pdf",
			wantReadOnly: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var flags convertFlags

			fs := newConvertFlagSet(&flags)
			if err := fs.Parse(c.args); err != nil {
				t.Fatalf("fs.Parse: %v", err)
			}

			if flags.format != c.wantFormat {
				t.Errorf("format = %q, want %q", flags.format, c.wantFormat)
			}

			if flags.filterName != c.wantFilter {
				t.Errorf("filterName = %q, want %q", flags.filterName, c.wantFilter)
			}

			if flags.readOnly != c.wantReadOnly {
				t.Errorf("readOnly = %v, want %v", flags.readOnly, c.wantReadOnly)
			}

			if flags.password != c.wantPassword {
				t.Errorf("password = %q, want %q", flags.password, c.wantPassword)
			}

			if flags.passwordFile != c.wantPWFile {
				t.Errorf("passwordFile = %q, want %q", flags.passwordFile, c.wantPWFile)
			}
		})
	}
}

func TestConvertUsage(t *testing.T) {
	out := captureStderr(t, convertUsage)
	for _, exp := range []string{
		"Usage:\n  lo-convert convert SRC DST --format F [flags]",
		"-f, --format F",
		"-n, --filter N",
		"-r, --read-only",
		"-p, --password P",
		"-P, --password-file F",
		"'-' for stdin",
		"-r=false",
		"-h, --help",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("convertUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

func TestIsInvalidConfigError(t *testing.T) {
	if !isInvalidConfigError(&loconvert.Error{Code: loconvert.ErrInvalidConfig}) {
		t.Error("isInvalidConfigError(ErrInvalidConfig) must be true")
	}

	if isInvalidConfigError(&loconvert.Error{Code: loconvert.ErrDocumentExport}) {
		t.Error("isInvalidConfigError(ErrDocumentExport) must be false")
	}

	if isInvalidConfigError(errors.New("plain error")) {
		t.Error("isInvalidConfigError(plain error) must be false")
	}
}

// TestConvertFailureLine checks the stderr failure line: only an unknown
// terminal status appends the marker; nil results and Failed/Canceled keep
// the original line (design.md §11.3).
func TestConvertFailureLine(t *testing.T) {
	typed := &loconvert.Error{Code: loconvert.ErrDocumentExport, Op: "export", Message: "export failed"}
	plain := errors.New("boom")

	cases := []struct {
		name string
		res  *loconvert.Result
		err  error
		want string
	}{
		{
			name: "nil result keeps original line",
			res:  nil,
			err:  plain,
			want: "lo-convert: convert in.docx: INTERNAL_ERROR: boom\n",
		},
		{
			name: "failed keeps original line",
			res:  &loconvert.Result{Status: loconvert.TaskFailed},
			err:  typed,
			want: fmt.Sprintf("lo-convert: convert in.docx: %s: %v\n", loconvert.ErrDocumentExport, typed),
		},
		{
			name: "canceled keeps original line",
			res:  &loconvert.Result{Status: loconvert.TaskCanceled},
			err:  typed,
			want: fmt.Sprintf("lo-convert: convert in.docx: %s: %v\n", loconvert.ErrDocumentExport, typed),
		},
		{
			name: "unknown appends status marker",
			res:  &loconvert.Result{Status: loconvert.TaskUnknown},
			err:  typed,
			want: fmt.Sprintf("lo-convert: convert in.docx: %s: %v (status=unknown)\n", loconvert.ErrDocumentExport, typed),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := convertFailureLine("in.docx", c.res, c.err); got != c.want {
				t.Errorf("convertFailureLine() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestConvertFormatPathTraversalRejected(t *testing.T) {
	code := run([]string{"convert", "in.docx", "out.pdf", "--format", "pdf/../../escape"})
	if code != exitUsage {
		t.Errorf("run(convert with traversal format) = %d, want %d", code, exitUsage)
	}
}

func TestConvertUserSecurityProtection(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"source other user", []string{"convert", "--format", "pdf", "~root/test.docx", "out.pdf"}},
		{"dest other user", []string{"convert", "--format", "pdf", "test.docx", "~admin/out.pdf"}},
		{"password file other user", []string{"convert", "--format", "pdf", "-P", "~alice/.pwd", "test.docx", "out.pdf"}},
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

func TestConvertHomePathSupported(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)

	pwFile := filepath.Join(tempHome, ".lo_test_pw_expand")
	if err := os.WriteFile(pwFile, []byte("secret\n"), 0o600); err != nil {
		t.Fatalf("failed to write test pw file: %v", err)
	}

	pw, err := resolveConvertPassword("", "~/.lo_test_pw_expand")
	if err != nil {
		t.Fatalf("resolveConvertPassword(~/.lo_test_pw_expand) err = %v", err)
	}

	if pw != "secret" {
		t.Fatalf("resolveConvertPassword() = %q, want %q", pw, "secret")
	}
}

// TestConvertSelfOverwriteRejected verifies the CLI fails fast (before contacting
// LibreOffice) when SRC and DST resolve to the same file.
func TestConvertSelfOverwriteRejected(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	stderr := captureStderr(t, func() {
		code := run([]string{"convert", "--format", "pdf", src, src})
		if code != exitUsage {
			t.Errorf("run(convert self-overwrite) = %d, want %d", code, exitUsage)
		}
	})

	if !strings.Contains(stderr, "would overwrite source file") {
		t.Errorf("stderr missing overwrite reason, got:\n%s", stderr)
	}
}

func TestConvertRejectsInvalidPolicyBeforeStartup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.pdf")
	dst := filepath.Join(dir, "out.pdf")

	if err := os.WriteFile(src, []byte("%PDF-1.7"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	badConfig := func() []loconvert.Option {
		return []loconvert.Option{loconvert.WithConfig(loconvert.Config{Mode: loconvert.Mode(99)})}
	}

	var code int

	stderr := captureStderr(t, func() {
		code = cmdConvert(
			context.Background(),
			[]string{"--format", "pdf", "--interaction-policy", "bogus", src, dst},
			badConfig)
	})

	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}

	if !strings.Contains(stderr, "unknown interaction policy") {
		t.Fatalf("stderr = %q, want the invalid-policy error before startup", stderr)
	}
}

func TestCmdConvertValidations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()

	src := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	dst := filepath.Join(dir, "output.pdf")

	cases := []struct {
		name string
		args []string
		want int
	}{
		{"help flag", []string{"--help"}, exitOK},
		{"invalid flag", []string{"--invalid-flag"}, exitUsage},
		{"missing args", []string{"--format", "pdf", src}, exitUsage},
		{"too many args", []string{"--format", "pdf", src, dst, "extra"}, exitUsage},
		{"same source and dest", []string{"--format", "pdf", src, src}, exitUsage},
		{"missing format and filter", []string{src, dst}, exitUsage},
		{"negative timeout", []string{"--format", "pdf", "--timeout", "-1s", src, dst}, exitUsage},
		{"missing input file", []string{"--format", "pdf", filepath.Join(dir, "nonexistent.docx"), dst}, exitUsage},
		{"missing password file", []string{"--format", "pdf", "--password-file", filepath.Join(dir, "no-pw"), src, dst}, exitUsage},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cmdConvert(ctx, tc.args, invalidConfig); got != tc.want {
				t.Fatalf("cmdConvert(%v) = %d, want %d", tc.args, got, tc.want)
			}
		})
	}
}

// writePasswordFile creates a password file with exactly the requested mode;
// umask can otherwise narrow the bits passed to os.WriteFile. Shared by the
// convert-side and batch-side permission tests in this package.
func writePasswordFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "pw.txt")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod password file: %v", err)
	}
	return path
}
