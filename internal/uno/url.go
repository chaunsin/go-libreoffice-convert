// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package uno implements the minimal UNO client needed to reach a LibreOffice
// component context over URP: UNO URL parsing, interface descriptions with their
// function ID tables, remote object references and session bootstrap.
//
// Protocol encoding lives in urp; this package owns object semantics.
package uno

import (
	"fmt"
	"net"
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

// SocketAddr returns host:port for a socket connection URL. An absent host
// defaults to localhost, as the official connector does
// (io/source/connector/connector.cxx:100-103).
func (u *URL) SocketAddr() (string, error) {
	if u.Connection.Name != "socket" {
		return "", fmt.Errorf("uno: connection %q is not socket", u.Connection.Name)
	}

	if u.Protocol.Name != "urp" {
		return "", fmt.Errorf("uno: protocol %q is not urp", u.Protocol.Name)
	}

	host, ok := u.Connection.Params["host"]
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
	return net.JoinHostPort(host, port), nil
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

// unescape decodes %HH sequences. UnoUrlDescriptor decodes with
// rtl_UriDecodeWithCharset (include/rtl/uri.h:294-297), which translates "if
// possible": a broken escape is copied verbatim rather than rejected.
func unescape(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))

				i += 2
				continue
			}
		}

		b.WriteByte(s[i])
	}
	return b.String()
}
