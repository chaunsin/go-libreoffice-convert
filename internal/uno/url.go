// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package uno implements the minimal UNO client needed to reach a LibreOffice
// component context over URP: UNO URL parsing, interface descriptions with their
// function ID tables, remote object references and session bootstrap.
//
// Protocol encoding lives in urp; this package owns object semantics.
package uno

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Descriptor is one component of a UNO URL, such as "socket,host=127.0.0.1,port=2002".
// Names and keys are case insensitive; values are case sensitive.
type Descriptor struct {
	Name   string
	Params map[string]string
}

// Param returns the value for a case-insensitive key, or "" when absent.
func (d Descriptor) Param(key string) string { return d.Params[strings.ToLower(key)] }

// LookupParam returns the value for a case-insensitive key and whether it was present.
func (d Descriptor) LookupParam(key string) (string, bool) {
	v, ok := d.Params[strings.ToLower(key)]
	return v, ok
}

// URL is a parsed UNO URL (include/cppuhelper/unourl.hxx ABNF and
// cppuhelper/source/unourl.cxx, core commit 34554daa75201720d66f503661ab6a6ea558eb73):
//
//	uno-url    = "UNO:" connection ";" protocol ";" object-name
//	descriptor = name *("," parameter)
//	parameter  = key "=" value
type URL struct {
	Connection Descriptor
	Protocol   Descriptor
	Object     string
}

// ParseURL parses a UNO URL. Only the syntax is validated here; whether the
// transport and protocol are supported is decided by the caller.
func ParseURL(raw string) (*URL, error) {
	if len(raw) < 4 || !strings.EqualFold(raw[:4], "uno:") {
		return nil, fmt.Errorf("uno: URL %q does not start with the uno: prefix", raw)
	}

	parts := strings.Split(raw[4:], ";")
	if len(parts) != 3 {
		return nil, fmt.Errorf("uno: URL %q must have connection;protocol;object-name", raw)
	}

	conn, err := parseDescriptor(parts[0])
	if err != nil {
		return nil, fmt.Errorf("uno: connection: %w", err)
	}

	proto, err := parseDescriptor(parts[1])
	if err != nil {
		return nil, fmt.Errorf("uno: protocol: %w", err)
	}

	if parts[2] == "" || !allChars(parts[2], isObjectChar) {
		return nil, fmt.Errorf("uno: invalid object name %q", parts[2])
	}
	return &URL{Connection: conn, Protocol: proto, Object: parts[2]}, nil
}

// FileURL converts a local filesystem path into the file:// URL form UNO
// expects (FR-03). Relative paths are resolved against the working directory and
// cleaned; spaces, non-ASCII and reserved characters are percent-encoded.
func FileURL(path string) (string, error) {
	if path == "" {
		return "", errors.New("uno: empty file path")
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("uno: resolve %q: %w", path, err)
	}
	return fileURLFromSlashAbs(filepath.ToSlash(abs)), nil
}

// AbsoluteFileURL encodes an already absolute slash-separated path on the
// LibreOffice host, whose path syntax may differ from the Go client's OS.
func AbsoluteFileURL(path string) (string, error) {
	drive := len(path) >= 3 && path[1:3] == ":/" && strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rune(path[0]))
	if !strings.HasPrefix(path, "/") && !drive {
		return "", errors.New("uno: expected an absolute slash-separated file path")
	}
	return fileURLFromSlashAbs(path), nil
}

// SocketAddr returns host:port for a socket connection URL. An absent host
// defaults to localhost, as the official connector does
// (io/source/connector/connector.cxx:100-103).
func (u *URL) SocketAddr() (string, error) {
	if u == nil {
		return "", errors.New("uno: nil URL")
	}

	if u.Connection.Name != "socket" {
		return "", fmt.Errorf("uno: connection %q is not socket", u.Connection.Name)
	}

	if u.Protocol.Name != "urp" {
		return "", fmt.Errorf("uno: protocol %q is not urp", u.Protocol.Name)
	}

	host, ok := u.Connection.LookupParam("host")
	if !ok {
		host = "localhost"
	}

	port := u.Connection.Param("port")

	// The connector truncates the port to sal_uInt16 instead of validating it
	// (connector.cxx:104-106); rejecting out-of-range values fails faster and
	// avoids silently connecting to a different port.
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("uno: invalid port %q", port)
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

func parseDescriptor(s string) (Descriptor, error) {
	fields := strings.Split(s, ",")
	if !isName(fields[0]) {
		return Descriptor{}, fmt.Errorf("invalid descriptor name %q", fields[0])
	}

	d := Descriptor{Name: strings.ToLower(fields[0]), Params: make(map[string]string)}
	for _, field := range fields[1:] {
		key, value, ok := strings.Cut(field, "=")
		if !ok || !isName(key) {
			return Descriptor{}, fmt.Errorf("invalid parameter %q", field)
		}

		// UnoUrlDescriptor's STATE_VALUE accepts any character until ',' or end
		// (cppuhelper/source/unourl.cxx:108-121); it does not validate the value
		// charset. Validating here would reject URLs LibreOffice itself accepts.
		key = strings.ToLower(key)
		if _, dup := d.Params[key]; dup {
			return Descriptor{}, fmt.Errorf("duplicate parameter %q", key)
		}

		d.Params[key] = unescape(value)
	}
	return d, nil
}

func isName(s string) bool {
	if s == "" {
		return false
	}

	for i := range len(s) {
		if !isAlphanum(s[i]) {
			return false
		}
	}
	return true
}

func isAlphanum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// isUnreserved covers the RFC 2396 unreserved set that object-name characters
// build on.
func isUnreserved(c byte) bool {
	if isAlphanum(c) {
		return true
	}
	return strings.IndexByte("-_.!~*'()", c) >= 0
}

func isObjectChar(c byte) bool {
	return isUnreserved(c) || strings.IndexByte("$&+,/:=?@", c) >= 0
}

func allChars(s string, ok func(byte) bool) bool {
	for i := range len(s) {
		if !ok(s[i]) {
			return false
		}
	}
	return true
}

const hexUpper = "0123456789ABCDEF"

func hexWeight(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	default:
		return -1
	}
}

func isUnicodeScalarValue(r uint32) bool {
	return r <= 0x10FFFF && (r < 0xD800 || r > 0xDFFF)
}

func writeEscapeOctet(b *strings.Builder, octet byte) {
	b.WriteByte('%')
	b.WriteByte(hexUpper[octet>>4])
	b.WriteByte(hexUpper[octet&0x0F])
}

// unescape decodes %HH sequences in accordance with LibreOffice's
// rtl_uriDecode(..., rtl_UriDecodeWithCharset, RTL_TEXTENCODING_UTF8)
// (core/sal/rtl/uri.cxx:75-143, 562-615).
//
// Rules from the official implementation:
//  1. Literal characters (including direct non-ASCII UTF-8 sequences) pass through unmodified.
//  2. Incomplete or non-hex escapes (% or %X or %zz) leave the '%' verbatim.
//  3. Single-byte escapes <= 0x7F decode to ASCII.
//  4. Multi-byte UTF-8 sequences represented by consecutive %HH%HH... escapes decode
//     to their Unicode character if valid, well-formed, non-overlong, and non-surrogate.
//  5. Invalid UTF-8 leads or broken multi-byte sequences fall back to EscapeOctet:
//     only the first %HH is consumed and written back as canonical uppercase %HH,
//     allowing subsequent characters/escapes to be processed independently.
func unescape(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}

		if i+2 >= len(s) {
			b.WriteByte('%')

			i++
			continue
		}

		w1 := hexWeight(s[i+1])

		w2 := hexWeight(s[i+2])
		if w1 < 0 || w2 < 0 {
			b.WriteByte('%')

			i++
			continue
		}

		b0 := byte((w1 << 4) | w2)
		if b0 <= 0x7F {
			b.WriteByte(b0)

			i += 3
			continue
		}

		// UTF-8 lead byte checks (uri.cxx:94-141)
		var (
			nShift  int
			minRune uint32
			encoded uint32
		)

		switch {
		case b0 >= 0xC0 && b0 <= 0xDF:
			nShift = 0
			minRune = 0x80
			encoded = uint32(b0&0x1F) << 6
		case b0 >= 0xE0 && b0 <= 0xEF:
			nShift = 6
			minRune = 0x800
			encoded = uint32(b0&0x0F) << 12
		case b0 >= 0xF0 && b0 <= 0xF4:
			nShift = 12
			minRune = 0x10000
			encoded = uint32(b0&0x07) << 18
		default:
			// Invalid UTF-8 lead (e.g. 0x80..0xBF continuation or 0xF5..0xFF) -> EscapeOctet
			writeEscapeOctet(&b, b0)

			i += 3
			continue
		}

		// Inspect subsequent continuation bytes
		valid := true

		p := i + 3
		for shift := nShift; shift >= 0; shift -= 6 {
			if p+2 >= len(s) || s[p] != '%' {
				valid = false
				break
			}

			cw1 := hexWeight(s[p+1])
			cw2 := hexWeight(s[p+2])
			// Continuation byte must have high nibble in 8..11 (0x80..0xBF)
			if cw1 < 8 || cw1 > 11 || cw2 < 0 {
				valid = false
				break
			}

			p += 3
			encoded |= uint32(((cw1&3)<<4)|cw2) << shift
		}

		if valid && isUnicodeScalarValue(encoded) && encoded >= minRune {
			b.WriteRune(rune(encoded))

			i = p
		} else {
			// EscapeOctet: only consume the first %HH and re-encode canonically
			writeEscapeOctet(&b, b0)

			i += 3
		}
	}

	return b.String()
}

// fileURLFromSlashAbs takes an already-absolute, slash-separated path. Keeping it
// separate lets the Windows drive-letter shape be tested on any host.
func fileURLFromSlashAbs(abs string) string {
	// A Windows path is absolute but starts with a drive letter. Without the
	// leading slash url.URL would emit file://C:/dir, parsing C: as the host.
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs
	}

	u := url.URL{Scheme: "file", Path: abs}
	return u.String()
}
