// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestGenerateStreamDescriptors(t *testing.T) {
	// Model just the wire signatures so this test also runs without a core checkout.
	declarations := map[string]string{
		"XInputStream": `
			long readBytes([out] sequence< byte > data, [in] long count) raises (IOError);
			long readSomeBytes([out] sequence<byte> data, [in] long count);
			void skipBytes([in] long count);
			long available();
			void closeInput();`,
		"XOutputStream": `
			void writeBytes([in] sequence<byte> data);
			void flush();
			void closeOutput();`,
		"XSeekable": `
			void seek([in] hyper offset);
			hyper getPosition();
			hyper getLength();`,
	}
	version := libreOfficeCore
	files := fstest.MapFS{}

	for i, input := range version.streams {
		data := []byte(fmt.Sprintf(`
			/* unrelated interface XIgnore: Other { }; */
			published interface %s : com::sun::star::uno::XInterface {
				%s
			};
		`, input.name, declarations[input.name]))
		files["udkapi/com/sun/star/io/"+input.name+".idl"] = &fstest.MapFile{Data: data}
		version.streams[i].digest = fmt.Sprintf("%x", sha256.Sum256(data))
	}

	want, err := os.ReadFile("../stream_idl.go")
	if err != nil {
		t.Fatal(err)
	}

	// Git can convert the checked-in Go file to CRLF on Windows.
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))

	for range 2 {
		got, err := version.generate(files)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("generated descriptors differ from stream_idl.go:\n%s", got)
		}
	}

	for _, input := range version.streams {
		t.Run("modified/"+input.name, func(t *testing.T) {
			path := "udkapi/com/sun/star/io/" + input.name + ".idl"
			changed := maps.Clone(files)
			changed[path] = &fstest.MapFile{Data: append([]byte("// local edit\n"), files[path].Data...)}

			wantError := path + ": SHA-256 mismatch for LibreOffice core " + version.commit

			got, err := version.generate(changed)
			if got != nil || err == nil || !strings.Contains(err.Error(), wantError) {
				t.Fatalf("expected a version mismatch for %s, got %d bytes and error %v", path, len(got), err)
			}
		})
	}
}

func TestIDLRefusesUnsupportedDeclarations(t *testing.T) {
	for _, sample := range []string{
		"interface XSample: Other { void close(); }",
		"interface XSample: com::sun::star::uno::XInterface { void read(wrong arg); }",
		"interface XSample: com::sun::star::uno::XInterface { string custom(); }",
	} {
		if _, err := parseInterface(sample, "XSample"); err == nil {
			t.Errorf("unsupported declaration accepted: %s", sample)
		}
	}
}
