// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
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

func TestSharedStorageMapsStagedStreams(t *testing.T) {
	root := t.TempDir()

	dir := filepath.Join(root, "staging")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	mappings, err := resolveSharedPaths([]SharedPath{{LocalRoot: root, RemoteRoot: "/srv/documents"}})
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(root)

	for _, path := range []string{"staging", "alias"} {
		t.Run(path, func(t *testing.T) {
			if path == "alias" {
				if err := os.Symlink(dir, path); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("creating symbolic links requires Windows privileges: %v", err)
					}

					t.Fatal(err)
				}
			}

			staging, _, err := setupTempDir(path)
			if err != nil {
				t.Fatal(err)
			}

			c := &Converter{opts: defaultOptions(), temp: newTempSpace(staging, 1<<20)}
			c.opts.SharedPaths = mappings

			input, err := c.stage(t.Context(), strings.NewReader("input"), true)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = input.cleanup() }()

			output, err := c.exportTemp(Request{DestinationWriter: &bytes.Buffer{}})
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = os.Remove(output) }()

			for _, local := range []string{input.path, output} {
				got, err := c.fileURL(local)

				want := "file:///srv/documents/staging/" + filepath.Base(local)
				if err != nil || got != want {
					t.Fatalf("fileURL(%q) = %q, %v, want %q", local, got, err, want)
				}
			}
		})
	}
}

type directInputReaderFunc func([]byte) (int, error)

func (f directInputReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestDirectInputStopsReadingOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Converter{opts: defaultOptions(), temp: newTempSpace("", 1024)}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		reads := 0
		r := directInputReaderFunc(func(p []byte) (int, error) {
			reads++
			p[0] = 1

			cancel()
			return 1, nil
		})

		data, err := c.readDirectInput(ctx, r)

		synctest.Wait()

		if !errors.Is(err, context.Canceled) || len(data) != 0 || reads != 1 {
			t.Fatalf("readDirectInput: got %d bytes, %v, %d reads; want canceled after one read", len(data), err, reads)
		}
	})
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

	c.opts.StreamBufferSize = 3

	var result sliceWriter
	if err := c.publishDirectOutput(t.Context(), &result, pdf); err != nil || !bytes.Equal(result.data, pdf) || result.largest != 3 {
		t.Fatalf("publish direct output: %q, largest chunk %d, %v", result.data, result.largest, err)
	}
}

type directOutputWriterFunc func([]byte) (int, error)

func (f directOutputWriterFunc) Write(p []byte) (int, error) { return f(p) }

func TestDirectStreamIOErrors(t *testing.T) {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace("", 1024)}

	r := &stageFailReader{err: io.ErrUnexpectedEOF}

	_, readErr := c.readDirectInput(t.Context(), r)
	if code, _ := codeOf(OpStage, readErr); code != CodeIO || !errors.Is(readErr, io.ErrUnexpectedEOF) {
		t.Errorf("direct read error = %s, %v, want IO with unexpected EOF", code, readErr)
	}

	short := directOutputWriterFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	if err := c.publishDirectOutput(t.Context(), short, []byte("pdf")); !errors.Is(err, io.ErrShortWrite) || !errors.Is(err, ErrIO) {
		t.Errorf("direct write error = %v, want ErrIO with short write", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	last := directOutputWriterFunc(func(p []byte) (int, error) {
		cancel()
		return len(p), nil
	})
	if err := c.publishDirectOutput(ctx, last, []byte("pdf")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation in final write = %v", err)
	}
}

// AC-029: a transfer is buffered in memory, but publishing to a path still
// needs space for the temporary file alongside the destination.
func TestPublishTransferOutputQuota(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		data := []byte("%PDF-1.7")
		c := &Converter{opts: defaultOptions(), temp: newTempSpace(dir, int64(len(data))+1)}
		c.opts.TransferFiles = true
		req := Request{Destination: filepath.Join(dir, "out.pdf")}

		// Another export leaves one byte too little for this one.
		if err := c.temp.reserve(t.Context(), 2); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		done := make(chan error, 1)
		go func() { done <- c.publishTransferOutput(ctx, req, nil, data) }()

		synctest.Wait()

		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("files while waiting for quota = %v, %v", entries, err)
		}

		cancel()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel while waiting for quota = %v, want context.Canceled", err)
		}

		if got := c.temp.liveBytes(); got != 2 {
			t.Fatalf("quota held after cancellation = %d, want 2", got)
		}

		var buf bytes.Buffer
		if err := c.publishTransferOutput(t.Context(), Request{DestinationWriter: &buf}, nil, data); err != nil || !bytes.Equal(buf.Bytes(), data) {
			t.Fatalf("writer transfer while disk quota is busy = %q, %v", buf.Bytes(), err)
		}

		// Leave exactly enough room. Both success and refusal must return
		// only this transfer's reservation and remove the temporary file.
		c.temp.release(1)

		if err := c.publishTransferOutput(t.Context(), req, nil, data); err != nil {
			t.Fatal(err)
		}

		if err := c.publishTransferOutput(t.Context(), req, nil, data); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("refuse existing destination = %v, want ErrInvalidRequest", err)
		}

		if got := c.temp.liveBytes(); got != 1 {
			t.Fatalf("quota held after transfer = %d, want 1", got)
		}

		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "out.pdf" {
			t.Fatalf("files after transfer = %v, %v", entries, err)
		}

		if got, err := os.ReadFile(req.Destination); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("published output = %q, %v", got, err)
		}
	})
}
