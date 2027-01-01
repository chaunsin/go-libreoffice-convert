// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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
		fmt.Fprintln(os.Stderr, "Usage: loctl preview SOURCE PREVIEW.pdf")
		fmt.Fprintln(os.Stderr, "DST format is fixed to pdf: it must end in .pdf or have no extension (written verbatim to DST).")
	} else {
		fmt.Fprintln(os.Stderr, "Usage: loctl extract SOURCE")
	}

	fmt.Fprintln(os.Stderr, "Paths support ~/ for the current user's home. Use -- before paths starting with '-'.")
	fmt.Fprintln(os.Stderr, "Exit Codes: 0 success, 1 usage or config error, 2 conversion or write failure.")
}

func cmdContent(ctx context.Context, command string, args []string, options func() []loconvert.Option) int {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)

	fs.Usage = func() { contentUsage(command) }
	if status, ok := parseFileArgs(fs, args); !ok {
		return status
	}

	argc := 1
	if command == "preview" {
		argc = 2
	}

	if fs.NArg() != argc || fs.Arg(0) == "" {
		contentUsage(command)
		return exitUsage
	}

	var (
		req loconvert.Request
		err error
	)
	if command == "preview" {
		req.InputPath, req.OutputPath, err = conversionPaths(fs.Arg(0), fs.Arg(1))
	} else {
		req.InputPath, err = expandPath(fs.Arg(0))
	}

	if err != nil {
		return failUsage("%v", err)
	}

	// Preview forces OutputFormat="pdf", so reject a conflicting DST extension
	// before starting LibreOffice.
	if command == "preview" {
		if err = validateTargetFormat("preview", "pdf", "", req.OutputPath); err != nil {
			return failUsage("%v", err)
		}
	}

	cmdCtx, cancel := defaultCtx(ctx)
	defer cancel()

	client, err := newConverter(cmdCtx, options()...)
	if err != nil {
		return contentFailure(err)
	}

	defer closeConverter(client)

	converter, ok := client.(contentConverter)
	if !ok {
		fmt.Fprintln(os.Stderr, "loctl: converter does not support content operations")
		return exitFailed
	}

	if command == "preview" {
		_, err = converter.Preview(cmdCtx, &req)
	} else {
		var sections []loconvert.TextSection

		sections, err = converter.ExtractText(cmdCtx, &req)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(sections)
		}
	}

	if err != nil {
		return contentFailure(err)
	}
	return exitOK
}

func contentFailure(err error) int {
	_, _ = fmt.Fprintf(os.Stderr, "loctl: %v\n", err)

	if errors.Is(err, &loconvert.Error{Code: loconvert.ErrInvalidConfig}) {
		return exitUsage
	}
	return exitFailed
}
