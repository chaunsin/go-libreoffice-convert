// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestFileURLEncodesSpecialCharacters(t *testing.T) {
	cases := []struct {
		abs  string
		want string
	}{
		{"/tmp/plain.docx", "file:///tmp/plain.docx"},
		{"/tmp/中文 报告#1.docx", "file:///tmp/%E4%B8%AD%E6%96%87%20%E6%8A%A5%E5%91%8A%231.docx"},
		{"/tmp/a%b.docx", "file:///tmp/a%25b.docx"},
		{"/tmp/q?.docx", "file:///tmp/q%3F.docx"},
		// Windows drive-absolute paths must keep the empty authority.
		{"C:/Users/测试/x.docx", "file:///C:/Users/%E6%B5%8B%E8%AF%95/x.docx"},
	}
	for _, c := range cases {
		if got := fileURLFromSlashAbs(c.abs); got != c.want {
			t.Errorf("fileURLFromSlashAbs(%q) = %q, want %q", c.abs, got, c.want)
		}
	}
}

func TestFileURLRoundTrips(t *testing.T) {
	cases := []struct {
		abs      string
		wantPath string
	}{
		{"/tmp/中文 报告#1.docx", "/tmp/中文 报告#1.docx"},
		{"/tmp/a%b.docx", "/tmp/a%b.docx"},
		{"/tmp/q?.docx", "/tmp/q?.docx"},
		{"/tmp/plus+comma,semi;colon:at@.docx", "/tmp/plus+comma,semi;colon:at@.docx"},
		// RFC 8089 keeps the leading slash before the drive letter.
		{"C:/Users/测试/x.docx", "/C:/Users/测试/x.docx"},
	}
	for _, c := range cases {
		raw := fileURLFromSlashAbs(c.abs)

		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}

		if u.Scheme != "file" || u.Host != "" {
			t.Errorf("%q: scheme=%q host=%q, want file with empty authority", raw, u.Scheme, u.Host)
		}

		if u.Path != c.wantPath {
			t.Errorf("%q: decoded path = %q, want %q", raw, u.Path, c.wantPath)
		}
	}
}

func TestFileURLResolvesRelative(t *testing.T) {
	got, err := FileURL("testdata/../fileurl.go")
	if err != nil {
		t.Fatalf("FileURL: %v", err)
	}

	want, err := filepath.Abs("fileurl.go")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", got, err)
	}

	if u.Path != filepath.ToSlash(want) {
		t.Fatalf("path = %q, want %q", u.Path, filepath.ToSlash(want))
	}
}

func TestFileURLRejectsEmpty(t *testing.T) {
	if _, err := FileURL(""); err == nil {
		t.Fatal("FileURL(\"\") accepted, want error")
	}
}

func TestFileURLUNCPath(t *testing.T) {
	// UNC paths use the RFC 8089 empty-authority form file:////server/share,
	// keeping the full UNC path in the path component so filepath.FromSlash
	// reconstructs \\server\share on Windows.
	raw := fileURLFromSlashAbs("//server/share/中文 x.docx")

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}

	if u.Scheme != "file" || u.Host != "" {
		t.Errorf("scheme=%q host=%q, want file with empty authority", u.Scheme, u.Host)
	}

	if u.Path != "//server/share/中文 x.docx" {
		t.Errorf("path = %q, want the full UNC path //server/share/中文 x.docx", u.Path)
	}
}

func TestFileURLSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.docx")

	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}

	link := filepath.Join(dir, "link.docx")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	got, err := FileURL(link)
	if err != nil {
		t.Fatalf("FileURL(symlink): %v", err)
	}

	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", got, err)
	}

	if u.Scheme != "file" || u.Host != "" {
		t.Errorf("scheme=%q host=%q, want file with empty authority", u.Scheme, u.Host)
	}

	if u.Path != filepath.ToSlash(link) {
		t.Errorf("path = %q, want the symlink path %q", u.Path, filepath.ToSlash(link))
	}
}
