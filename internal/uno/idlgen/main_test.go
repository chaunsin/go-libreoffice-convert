// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

func TestGenerateStreamDescriptors(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range []string{"XInputStream", "XOutputStream", "XSeekable"} {
		files["udkapi/com/sun/star/io/"+name+".idl"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(`
			/* unrelated interface XIgnore: Other { }; */
			published interface %s : com::sun::star::uno::XInterface {
				long readBytes( [out] sequence< byte > bytes, [in] long count ) raises ( IOError );
				void close();
			};
		`, name))}
	}

	first, err := generate(files)
	if err != nil {
		t.Fatal(err)
	}

	second, err := generate(files)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("generation must be deterministic: %v", err)
	}

	for _, want := range []string{
		"FunctionID: 3", "FunctionID: 4", "Return: unotype.TypeLong",
		"In: []*unotype.Type{unotype.TypeLong}", "Out: []*unotype.Type{unotype.SequenceOf(unotype.TypeByte)}",
	} {
		if !strings.Contains(string(first), want) {
			t.Errorf("unable to locate %q in generated code", want)
		}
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
