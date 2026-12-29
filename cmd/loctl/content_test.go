// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

type contentTestConverter struct {
	fakeConverterClient

	source, destination string
	err                 error
}

func (c *contentTestConverter) Preview(_ context.Context, req *loconvert.Request) (*loconvert.Result, error) {
	c.source, c.destination = req.InputPath, req.OutputPath
	return &loconvert.Result{Status: loconvert.TaskSucceeded}, c.err
}

func (c *contentTestConverter) ExtractText(_ context.Context, req *loconvert.Request) ([]loconvert.TextSection, error) {
	c.source = req.InputPath
	return []loconvert.TextSection{{Name: "Body", Text: "fixture"}}, c.err
}

func TestContentCommands(t *testing.T) {
	client := &contentTestConverter{}
	withMockConverter(t, client)

	if status := run([]string{"preview", "source.docx", "preview.pdf"}); status != exitOK ||
		client.source != "source.docx" || client.destination != "preview.pdf" {
		t.Fatalf("preview status %d, source %q, destination %q", status, client.source, client.destination)
	}

	if status := run([]string{"extract", "source.xlsx"}); status != exitOK || client.source != "source.xlsx" {
		t.Fatalf("extract status %d, source %q", status, client.source)
	}

	for _, command := range []string{"preview", "extract", "serve"} {
		if status := run([]string{command, "--help"}); status != exitOK {
			t.Errorf("%s --help: exit %d", command, status)
		}
	}

	client.err = &loconvert.Error{Code: loconvert.ErrInvalidConfig}

	if status := run([]string{"extract", "bad.xlsx"}); status != exitUsage {
		t.Errorf("invalid request: exit %d", status)
	}

	client.err = errors.New("conversion failed")

	if status := run([]string{"extract", "bad.docx"}); status != exitFailed {
		t.Errorf("failed extract: exit %d", status)
	}

	if status := run([]string{"preview", "bad.docx", "preview.pdf"}); status != exitFailed {
		t.Errorf("failed preview: exit %d", status)
	}

	client.destination = ""
	if status := run([]string{"preview", "source.docx", "preview.jpg"}); status != exitUsage || client.destination != "" {
		t.Errorf("preview with non-pdf DST extension: exit %d, called Preview (dst=%q), want usage exit before converter", status, client.destination)
	}
}

func TestContentFailurePrefix(t *testing.T) {
	client := &contentTestConverter{err: errors.New("content failed")}
	withMockConverter(t, client)

	for _, args := range [][]string{
		{"extract", "bad.docx"},
		{"preview", "bad.docx", "preview.pdf"},
	} {
		var code int

		stderr := captureStderr(t, func() { code = run(args) })
		if code != exitFailed {
			t.Errorf("run(%v) = %d, want %d", args, code, exitFailed)
		}

		if stderr != "loctl: content failed\n" {
			t.Errorf("run(%v) stderr = %q, want loctl-prefixed error", args, stderr)
		}
	}

	client.err = &loconvert.Error{Code: loconvert.ErrInvalidConfig}

	var code int

	stderr := captureStderr(t, func() { code = run([]string{"extract", "bad.xlsx"}) })
	if code != exitUsage {
		t.Errorf("invalid config exit = %d, want %d", code, exitUsage)
	}

	if !strings.HasPrefix(stderr, "loctl: ") {
		t.Errorf("invalid config stderr = %q, want loctl prefix", stderr)
	}
}

func TestContentPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	client := &contentTestConverter{}
	withMockConverter(t, client)

	if code := run([]string{"preview", "~/source.docx", "~/out.pdf"}); code != exitOK ||
		client.source != filepath.Join(home, "source.docx") || client.destination != filepath.Join(home, "out.pdf") {
		t.Fatalf("preview exit %d for %q to %q", code, client.source, client.destination)
	}

	if code := run([]string{"extract", "~/data.xlsx"}); code != exitOK || client.source != filepath.Join(home, "data.xlsx") {
		t.Fatalf("extract exit %d, source %q", code, client.source)
	}

	if code := run([]string{"extract", "--", "-file.docx"}); code != exitOK || client.source != "-file.docx" {
		t.Fatalf("literal path exit %d, source %q", code, client.source)
	}
}

func TestContentRejectsInvalidPathsBeforeStartup(t *testing.T) {
	original := newConverter

	t.Cleanup(func() { newConverter = original })

	newConverter = func(context.Context, ...loconvert.Option) (cmdConverter, error) {
		t.Fatal("invalid paths reached runtime startup")
		return nil, errors.New("unexpected startup")
	}

	for _, args := range [][]string{
		{"preview", "source.pdf", "./source.pdf"},
		{"preview", "source.docx", "~other/out.pdf"},
		{"preview", "source.docx", ""},
		{"extract", "~other/file"},
		{"extract", "--unknown"},
		{"extract", ""},
	} {
		if code := run(args); code != exitUsage {
			t.Errorf("run(%v) = %d, want usage error", args, code)
		}
	}
}
