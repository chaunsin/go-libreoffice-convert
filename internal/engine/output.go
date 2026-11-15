// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// zipMagic is the leading signature of OOXML and ODF containers.
var zipMagic = []byte("PK\x03\x04")

// magicByFormat is the built-in static signature table (FR-06 / A10). The
// signature data deliberately does not come from the capability table, which
// carries no signature fields (H8). Formats not listed here degrade to
// "exists + non-empty" and are flagged in Result.OutputValidated.
var magicByFormat = map[string][]byte{
	"pdf":  []byte("%PDF-"),
	"docx": zipMagic,
	"xlsx": zipMagic,
	"pptx": zipMagic,
	"odt":  zipMagic,
	"ods":  zipMagic,
	"odp":  zipMagic,
	"odg":  zipMagic,
}

// validateOutput checks the exported temporary file: it exists, is non-empty,
// fits the optional output cap and starts with the expected signature. It
// reports whether a signature check actually ran (A10 degrade flag).
func (c *Converter) validateOutput(path, format string) (int64, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, fmt.Errorf("%w: export produced no file", ErrOutputInvalid)
		}
		return 0, false, fmt.Errorf("converter: stat export %q: %w", path, err)
	}

	if !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("%w: export %q is not a regular file", ErrOutputInvalid, path)
	}

	if info.Size() == 0 {
		return 0, false, fmt.Errorf("%w: export is empty", ErrOutputInvalid)
	}

	if c.opts.Limits.MaxOutputSize > 0 && info.Size() > c.opts.Limits.MaxOutputSize {
		return 0, false, fmt.Errorf("%w: output exceeds %d bytes", ErrOutputInvalid, c.opts.Limits.MaxOutputSize)
	}

	magic, ok := magicByFormat[format]
	if !ok {
		return info.Size(), false, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, false, fmt.Errorf("converter: open export %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	head := make([]byte, len(magic))
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, false, fmt.Errorf("%w: reading %d signature bytes: %v", ErrOutputInvalid, len(magic), err)
	}

	for i, b := range magic {
		if head[i] != b {
			return 0, false, fmt.Errorf("%w: output does not start with the %q signature", ErrOutputInvalid, format)
		}
	}
	return info.Size(), true, nil
}

// finalizeOutput moves the validated export to its final place: an atomic
// rename onto the destination path, or a streamed copy into
// DestinationWriter.
func (c *Converter) finalizeOutput(tmp, destination string, writer io.Writer) error {
	if writer != nil {
		_, err := copyFile(writer, tmp, c.opts.StreamBufferSize)
		return err
	}

	if err := replaceFile(tmp, destination); err != nil {
		return fmt.Errorf("converter: replace %q: %w", destination, err)
	}
	return nil
}

// replaceFile renames tmp onto destination. POSIX rename replaces the target
// atomically; Windows cannot overwrite an existing target with os.Rename, so
// it degrades to remove-then-rename (FR-06 / A4: compile-verified only).
func replaceFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err != nil && runtime.GOOS == "windows" && errors.Is(err, os.ErrExist) {
		if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}

		err = os.Rename(tmp, dst)
	}
	return err
}

// copyFile streams a file into w in StreamBufferSize chunks.
func copyFile(w io.Writer, path string, bufSize int) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("converter: open %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	n, err := io.CopyBuffer(w, f, make([]byte, bufSize))
	if err != nil {
		return n, fmt.Errorf("converter: copy export to writer: %w", err)
	}
	return n, nil
}
