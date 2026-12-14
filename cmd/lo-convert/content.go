// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

type contentConverter interface {
	Preview(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error)
	ExtractText(ctx context.Context, req *loconvert.Request) ([]loconvert.TextSection, error)
}

func contentUsage(command string) {
	if command == "preview" {
		fmt.Fprintln(os.Stderr, "Usage: lo-convert preview SOURCE PREVIEW.pdf")
	} else {
		fmt.Fprintln(os.Stderr, "Usage: lo-convert extract SOURCE")
	}
}

func cmdContent(ctx context.Context, command string, args []string, options func() []loconvert.Option) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		contentUsage(command)
		return exitOK
	}

	argc := 1
	if command == "preview" {
		argc = 2
	}

	if len(args) != argc {
		contentUsage(command)
		return exitUsage
	}

	client, err := newConverter(ctx, options()...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailed
	}

	defer func() { _ = client.Close() }()

	converter, ok := client.(contentConverter)
	if !ok {
		fmt.Fprintln(os.Stderr, "lo-convert: converter does not support content operations")
		return exitFailed
	}

	req := &loconvert.Request{InputPath: args[0]}
	if command == "preview" {
		req.OutputPath = args[1]
		_, err = converter.Preview(ctx, req)
	} else {
		var sections []loconvert.TextSection

		sections, err = converter.ExtractText(ctx, req)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(sections)
		}
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailed
	}
	return exitOK
}
