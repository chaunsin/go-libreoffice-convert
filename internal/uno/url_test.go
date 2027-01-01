// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestParseURL(t *testing.T) {
	u, err := ParseURL("uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext")
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	if u.Connection.Name != "socket" || u.Protocol.Name != "urp" {
		t.Fatalf("descriptors = %+v / %+v", u.Connection, u.Protocol)
	}

	if u.Object != "StarOffice.ComponentContext" {
		t.Fatalf("object = %q", u.Object)
	}

	addr, err := u.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	if addr != "127.0.0.1:2002" {
		t.Fatalf("addr = %q", addr)
	}
}

func TestParseURLCaseInsensitiveNamesAndKeys(t *testing.T) {
	u, err := ParseURL("UNO:SOCKET,HOST=localhost,PORT=2002;URP;StarOffice.ComponentContext")
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	if u.Connection.Name != "socket" || u.Protocol.Name != "urp" {
		t.Fatalf("names = %q / %q", u.Connection.Name, u.Protocol.Name)
	}

	if u.Connection.Param("host") != "localhost" || u.Connection.Param("PORT") != "2002" {
		t.Fatalf("params = %v", u.Connection.Params)
	}

	if val, ok := u.Connection.LookupParam("host"); !ok || val != "localhost" {
		t.Fatalf("LookupParam(host) = %q, %v", val, ok)
	}

	if _, ok := u.Connection.LookupParam("absent"); ok {
		t.Fatal("LookupParam(absent) returned ok = true")
	}
	// The object name stays case sensitive.
	if u.Object != "StarOffice.ComponentContext" {
		t.Fatalf("object = %q", u.Object)
	}
}

func TestParseURLIPv6Host(t *testing.T) {
	u, err := ParseURL("uno:socket,host=::1,port=2002;urp;StarOffice.ComponentContext")
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	addr, err := u.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	if addr != "[::1]:2002" {
		t.Fatalf("addr = %q", addr)
	}
}

func TestParseURLEscapes(t *testing.T) {
	u, err := ParseURL("uno:socket,host=%31%32%37.0.0.1,port=2002;urp;StarOffice.ComponentContext")
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	if got := u.Connection.Param("host"); got != "127.0.0.1" {
		t.Fatalf("host = %q, want 127.0.0.1", got)
	}
	// UnoUrlDescriptor copies broken escapes verbatim instead of failing.
	u, err = ParseURL("uno:socket,host=%zz,port=2002;urp;StarOffice.ComponentContext")
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	if got := u.Connection.Param("host"); got != "%zz" {
		t.Fatalf("host = %q, want %%zz", got)
	}
}

func TestUnescapeOfficialRtlUriConformance(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// 1. Plain ASCII & Standard ASCII escapes
		{name: "no escapes", in: "plain_string", want: "plain_string"},
		{name: "ascii escape letters", in: "%41%42%43", want: "ABC"},
		{name: "ascii lowercase hex", in: "%61%62%63", want: "abc"},
		{name: "ascii space and punctuation", in: "hello%20world%21", want: "hello world!"},
		{name: "ascii hyphen", in: "lo%2Dhost", want: "lo-host"},

		// 2. Direct native non-ASCII UTF-8 characters (EscapeNo)
		{name: "native chinese", in: "你好", want: "你好"},
		{name: "native mixed with ascii escape", in: "你好%20世界", want: "你好 世界"},
		{name: "native emoji", in: "🎉🚀", want: "🎉🚀"},

		// 3. Multi-byte UTF-8 sequences (consecutive %HH... -> EscapeChar)
		// 2-byte UTF-8
		{name: "utf8 2-byte e acute", in: "%C3%A9", want: "é"},
		{name: "utf8 2-byte greek alpha", in: "%CE%B1", want: "α"},
		{name: "utf8 2-byte cyrillic", in: "%D0%94", want: "Д"},
		// 3-byte UTF-8
		{name: "utf8 3-byte chinese ni hao", in: "%E4%BD%A0%E5%A5%BD", want: "你好"},
		{name: "utf8 3-byte mixed with native", in: "%E4%BD%A0好", want: "你好"},
		{name: "utf8 3-byte japanese", in: "%E3%81%93%E3%82%93%E3%81%AB%E3%81%A1%E3%81%AF", want: "こんにちは"},
		// 4-byte UTF-8 (Emoji & supplementary plane)
		{name: "utf8 4-byte emoji party", in: "%F0%9F%8E%89", want: "🎉"},
		{name: "utf8 4-byte emoji rocket", in: "%F0%9F%9A%80", want: "🚀"},
		{name: "utf8 4-byte cjk ext b", in: "%F0%A0%8C%B0", want: "𠌰"},

		// 4. Broken escapes & Verbatim '%'
		{name: "trailing percent", in: "foo%", want: "foo%"},
		{name: "trailing percent with one char", in: "foo%1", want: "foo%1"},
		{name: "non-hex escape zz", in: "%zz", want: "%zz"},
		{name: "non-hex escape 1g", in: "%1g", want: "%1g"},
		{name: "non-hex escape g1", in: "%g1", want: "%g1"},

		// 5. Invalid UTF-8 lead or isolated continuation byte (EscapeOctet)
		{name: "isolated continuation 0x80", in: "%80", want: "%80"},
		{name: "isolated continuation lowercase hex", in: "%bf", want: "%BF"},
		{name: "lead out of range 0xF5", in: "%F5", want: "%F5"},
		{name: "lead out of range 0xFF", in: "%ff", want: "%FF"},

		// 6. Truncated / Incomplete multi-byte UTF-8 sequences
		{name: "truncated 2-byte lead", in: "%C3", want: "%C3"},
		{name: "truncated 3-byte sequence", in: "%E4%BD", want: "%E4%BD"},
		{name: "truncated 4-byte sequence", in: "%F0%9F%8E", want: "%F0%9F%8E"},
		{name: "lead followed by non-escape", in: "%E4abc", want: "%E4abc"},
		{name: "lead followed by non-hex escape", in: "%E4%zz%A0", want: "%E4%zz%A0"},

		// 7. Multi-byte sequences where continuation is not 0x80..0xBF
		{name: "2-byte lead followed by ascii escape", in: "%C3%41", want: "%C3A"},
		{name: "3-byte lead with non-continuation 3rd byte", in: "%E4%BD%41", want: "%E4%BDA"},

		// 8. Overlong UTF-8 encodings (rejected to prevent security bypass, kept as EscapeOctet)
		{name: "overlong slash", in: "%C0%AF", want: "%C0%AF"},
		{name: "overlong 2-byte max ascii", in: "%C1%BF", want: "%C1%BF"},
		{name: "overlong 3-byte", in: "%E0%80%AF", want: "%E0%80%AF"},
		{name: "overlong 3-byte max 2-byte range", in: "%E0%9F%BF", want: "%E0%9F%BF"},
		{name: "overlong 4-byte", in: "%F0%80%80%AF", want: "%F0%80%80%AF"},

		// 9. UTF-16 surrogates (not Unicode scalar values, rejected and kept as EscapeOctet)
		{name: "surrogate D800", in: "%ED%A0%80", want: "%ED%A0%80"},
		{name: "surrogate DFFF", in: "%ED%BF%BF", want: "%ED%BF%BF"},

		// 10. Beyond Unicode range (> 0x10FFFF)
		{name: "codepoint 0x110000", in: "%F4%90%80%80", want: "%F4%90%80%80"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := unescape(tt.in)
			if got != tt.want {
				t.Errorf("unescape(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseURLWithNonASCIIAndEscapes(t *testing.T) {
	// 1. Escaped UTF-8 host
	raw1 := "uno:socket,host=%E4%B8%AD%E6%96%87.local,port=2002;urp;StarOffice.ComponentContext"

	u1, err := ParseURL(raw1)
	if err != nil {
		t.Fatalf("ParseURL(%q): %v", raw1, err)
	}

	if host := u1.Connection.Param("host"); host != "中文.local" {
		t.Errorf("host = %q, want %q", host, "中文.local")
	}

	addr1, err := u1.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	if addr1 != "中文.local:2002" {
		t.Errorf("addr = %q, want %q", addr1, "中文.local:2002")
	}

	// 2. Direct native UTF-8 host
	raw2 := "uno:socket,host=中文.local,port=2002;urp;StarOffice.ComponentContext"

	u2, err := ParseURL(raw2)
	if err != nil {
		t.Fatalf("ParseURL(%q): %v", raw2, err)
	}

	if host := u2.Connection.Param("host"); host != "中文.local" {
		t.Errorf("host = %q, want %q", host, "中文.local")
	}

	addr2, err := u2.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	if addr2 != "中文.local:2002" {
		t.Errorf("addr = %q, want %q", addr2, "中文.local:2002")
	}

	// 3. Emoji in extra parameter
	raw3 := "uno:socket,host=127.0.0.1,port=2002,tag=%F0%9F%8E%89;urp;StarOffice.ComponentContext"

	u3, err := ParseURL(raw3)
	if err != nil {
		t.Fatalf("ParseURL(%q): %v", raw3, err)
	}

	if tag := u3.Connection.Param("tag"); tag != "🎉" {
		t.Errorf("tag = %q, want %q", tag, "🎉")
	}

	// 4. Broken escape in host
	raw4 := "uno:socket,host=lo%zzhost,port=2002;urp;StarOffice.ComponentContext"

	u4, err := ParseURL(raw4)
	if err != nil {
		t.Fatalf("ParseURL(%q): %v", raw4, err)
	}

	addr4, err := u4.SocketAddr()
	if err != nil {
		t.Fatalf("SocketAddr: %v", err)
	}

	if addr4 != "lo%zzhost:2002" {
		t.Errorf("addr = %q, want %q", addr4, "lo%zzhost:2002")
	}
}

func TestParseURLValuesAreNotCharsetValidated(t *testing.T) {
	// STATE_VALUE (cppuhelper/source/unourl.cxx:108-121) stops only at ',' or
	// end of descriptor, so these values are legal despite not being RFC 2396
	// characters. Rejecting them would refuse URLs LibreOffice accepts.
	for _, value := range []string{"bad host", "a#b", "[::1]", "<x>", `a\b`, "a|b", "a%b"} {
		t.Run(value, func(t *testing.T) {
			raw := "uno:socket,host=" + value + ",port=2002;urp;StarOffice.ComponentContext"

			u, err := ParseURL(raw)
			if err != nil {
				t.Fatalf("ParseURL(%q): %v", raw, err)
			}

			if got := u.Connection.Param("host"); got != value {
				t.Errorf("ParseURL(%q) host = %q, want %q", raw, got, value)
			}
		})
	}
}

func TestParseURLObjectNameCharset(t *testing.T) {
	// unourl.cxx:218-224 allows alphanumerics plus exactly this punctuation.
	const object = "Az09!$&'()*+,-./:=?@_~"

	u, err := ParseURL("uno:socket,host=127.0.0.1,port=2002;urp;" + object)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	if u.Object != object {
		t.Fatalf("object = %q, want %q", u.Object, object)
	}
}

func TestParseURLRejects(t *testing.T) {
	cases := []string{
		"socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext",
		"uno:socket,host=127.0.0.1,port=2002;urp",
		"uno:socket,host=127.0.0.1,port=2002;urp;Obj;extra",
		"uno:;urp;Obj",
		"uno:socket,host=127.0.0.1,host=localhost,port=2002;urp;Obj",
		"uno:socket,host;urp;Obj",
		"uno:socket,host=127.0.0.1,port=2002;urp;",
		"uno:socket,host=127.0.0.1,port=2002;urp;bad object",
		"uno:sock-et,host=127.0.0.1,port=2002;urp;Obj",
	}
	for _, raw := range cases {
		if _, err := ParseURL(raw); err == nil {
			t.Errorf("ParseURL(%q) accepted, want error", raw)
		}
	}
}

func TestSocketAddrHostDefault(t *testing.T) {
	// connector.cxx:100-103 tests hasParameter, so an absent host means
	// localhost while an explicitly empty one is kept as written.
	cases := []struct {
		raw  string
		want string
	}{
		{"uno:socket,port=2002;urp;Obj", "localhost:2002"},
		{"uno:socket,host=,port=2002;urp;Obj", ":2002"},
		{"uno:socket,host=example.com,port=2002;urp;Obj", "example.com:2002"},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			u, err := ParseURL(c.raw)
			if err != nil {
				t.Fatalf("ParseURL(%q): %v", c.raw, err)
			}

			addr, err := u.SocketAddr()
			if err != nil {
				t.Fatalf("SocketAddr(%q): %v", c.raw, err)
			}

			if addr != c.want {
				t.Errorf("SocketAddr(%q) = %q, want %q", c.raw, addr, c.want)
			}
		})
	}
}

func TestSocketAddrCanonicalPort(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"uno:socket,host=127.0.0.1,port=2002;urp;Obj", "127.0.0.1:2002"},
		{"uno:socket,host=127.0.0.1,port=+80;urp;Obj", "127.0.0.1:80"},
		{"uno:socket,host=127.0.0.1,port=080;urp;Obj", "127.0.0.1:80"},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			u, err := ParseURL(c.raw)
			if err != nil {
				t.Fatalf("ParseURL(%q): %v", c.raw, err)
			}

			addr, err := u.SocketAddr()
			if err != nil {
				t.Fatalf("SocketAddr(%q): %v", c.raw, err)
			}

			if addr != c.want {
				t.Errorf("SocketAddr(%q) = %q, want %q", c.raw, addr, c.want)
			}
		})
	}
}

func TestSocketAddrRejects(t *testing.T) {
	cases := []string{
		"uno:pipe,name=lo;urp;Obj",
		"uno:socket,host=127.0.0.1,port=2002;iiop;Obj",
		"uno:socket,host=127.0.0.1;urp;Obj",
		"uno:socket,host=127.0.0.1,port=0;urp;Obj",
		"uno:socket,host=127.0.0.1,port=65536;urp;Obj",
		"uno:socket,host=127.0.0.1,port=abc;urp;Obj",
	}
	for _, raw := range cases {
		u, err := ParseURL(raw)
		if err != nil {
			t.Fatalf("ParseURL(%q): %v", raw, err)
		}

		if _, err := u.SocketAddr(); err == nil {
			t.Errorf("SocketAddr(%q) accepted, want error", raw)
		}
	}
}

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
	got, err := FileURL("testdata/../url.go")
	if err != nil {
		t.Fatalf("FileURL: %v", err)
	}

	want, err := filepath.Abs("url.go")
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

func TestURLSocketAddrNilReceiver(t *testing.T) {
	var u *URL
	if _, err := u.SocketAddr(); err == nil {
		t.Fatal("(*URL)(nil).SocketAddr() succeeded, want error")
	}
}
