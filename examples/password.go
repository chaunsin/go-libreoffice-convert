// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// scenePasswords demonstrates a batch where every encrypted file has its own
// password. Arguments are pairs: FILE PASSWORD [FILE PASSWORD ...]; use ""
// as the password for an unencrypted file. LibreOffice decrypts each document
// from that request's MediaDescriptor.Password property — the SDK never sees
// plaintext documents or key material.
func scenePasswords(ctx context.Context, args []string) error {
	if len(args) < 2 || len(args)%2 != 0 {
		guide := []string{
			"usage: go run ./examples passwords FILE PASSWORD [FILE PASSWORD ...]",
			"  each file carries its own password; use \"\" for an unencrypted file",
			"  e.g. go run ./examples passwords enc-a.odt alpha enc-b.docx beta plain.docx \"\"",
		}
		_, _ = fmt.Fprintln(os.Stdout, strings.Join(guide, "\n"))
		return nil
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	requests := make([]engine.Request, 0, len(args)/2)
	for i := 0; i < len(args); i += 2 {
		src, password := args[i], args[i+1]
		requests = append(requests, engine.Request{
			Source: src, Destination: filepath.Join(dir, fmt.Sprintf("password-%d.pdf", i/2)),
			Format: "pdf", AutoDetectFilter: true, ReadOnly: true, Password: password,
		})
	}

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		return fmt.Errorf("convert batch: %w", err)
	}

	for i, res := range results {
		if res.Err != nil {
			_, _ = fmt.Fprintf(os.Stdout, "passwords[%d]: FAILED (check the password): %v\n", i, res.Err)
			continue
		}

		printResult(fmt.Sprintf("passwords[%d]", i), res)
	}

	_, _ = fmt.Fprintf(os.Stdout, "passwords: %d files, each with its own password; outputs in %s\n", len(requests), dir)
	return nil
}
