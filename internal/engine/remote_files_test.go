// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedStorageMapsCanonicalPaths(t *testing.T) {
	root := t.TempDir()

	inner := filepath.Join(root, "nested")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveSharedPaths([]SharedPath{
		{LocalRoot: root, RemoteRoot: "/srv/documents"},
		{LocalRoot: inner, RemoteRoot: "D:/Shared Files"},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := &Converter{opts: Options{SharedPaths: resolved}}

	url, err := c.fileURL(filepath.Join(resolved[1].LocalRoot, "report #1.pdf"))
	if err != nil || url != "file:///D:/Shared%20Files/report%20%231.pdf" {
		t.Fatalf("mapped URL = %q, %v", url, err)
	}

	if _, err := c.fileURL(filepath.Join(t.TempDir(), "report.pdf")); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("outside shared paths: %v", err)
	}
}

func TestDirectOutputLimitAndValidation(t *testing.T) {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 8)}
	if _, err := c.readDirectInput(t.Context(), bytes.NewReader([]byte("123456789"))); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("accepted oversized input: %v", err)
	}

	if _, _, err := validateDirectOutput([]byte("wrong"), "pdf"); !errors.Is(err, ErrOutputInvalid) {
		t.Fatalf("accepted invalid PDF: %v", err)
	}

	pdf := []byte("%PDF-1.7")

	size, valid, err := validateDirectOutput(pdf, "pdf")
	if err != nil || size != int64(len(pdf)) || !valid {
		t.Fatalf("validate direct output: %d, %v, %v", size, valid, err)
	}

	var result bytes.Buffer
	if err := c.publishDirectOutput(t.Context(), &result, pdf); err != nil || !bytes.Equal(result.Bytes(), pdf) {
		t.Fatalf("publish direct output: %q, %v", result.Bytes(), err)
	}
}
