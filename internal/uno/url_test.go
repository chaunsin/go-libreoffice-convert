// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import "testing"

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

func TestParseURLValuesAreNotCharsetValidated(t *testing.T) {
	// STATE_VALUE (cppuhelper/source/unourl.cxx:108-121) stops only at ',' or
	// end of descriptor, so these values are legal despite not being RFC 2396
	// characters. Rejecting them would refuse URLs LibreOffice accepts.
	for _, value := range []string{"bad host", "a#b", "[::1]", "<x>", `a\b`, "a|b", "a%b"} {
		raw := "uno:socket,host=" + value + ",port=2002;urp;StarOffice.ComponentContext"

		u, err := ParseURL(raw)
		if err != nil {
			t.Fatalf("ParseURL(%q): %v", raw, err)
		}

		if got := u.Connection.Param("host"); got != value {
			t.Errorf("ParseURL(%q) host = %q, want %q", raw, got, value)
		}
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
