// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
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

	client.err = errors.New("conversion failed")

	if status := run([]string{"extract", "bad.docx"}); status != exitFailed {
		t.Errorf("failed extract: exit %d", status)
	}

	if status := run([]string{"preview", "bad.docx", "preview.pdf"}); status != exitFailed {
		t.Errorf("failed preview: exit %d", status)
	}
}
