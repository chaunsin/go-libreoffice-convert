// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// scenePasswords demonstrates a batch where every encrypted file has its own
// password. Arguments are pairs: FILE PASSWORD [FILE PASSWORD ...]; use ""
// as the password for an unencrypted file. Each Request carries the secret in
// Request.Password; LibreOffice decrypts the document from its
// MediaDescriptor.Password property — the SDK never sees plaintext documents
// or key material, and passwords never appear in logs or error messages.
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

	requests := make([]*loconvert.Request, 0, len(args)/2)
	for i := 0; i < len(args); i += 2 {
		src, password := args[i], args[i+1]
		requests = append(requests, &loconvert.Request{
			InputPath: src, OutputPath: filepath.Join(dir, fmt.Sprintf("password-%d.pdf", i/2)),
			OutputFormat: "pdf",
			Password:     password,
			ReadOnly:     new(true),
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

// sceneInteraction answers the first password prompt with a request-level
// policy. A repeated prompt means LibreOffice rejected the supplied password.
func sceneInteraction(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: go run ./examples interaction FILE (set LO_PASSWORD)")
	}

	password := os.Getenv("LO_PASSWORD")
	if password == "" {
		return errors.New("set LO_PASSWORD to the test document password")
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	dir, err := outputDir()
	if err != nil {
		return err
	}

	req := baseRequest(args[0], filepath.Join(dir, "interaction.pdf"))
	req.InteractionHandler = loconvert.InteractionHandlerFunc(func(ctx context.Context, event loconvert.InteractionEvent) loconvert.InteractionResponse {
		_, _ = fmt.Fprintf(os.Stdout, "interaction: type=%s mode=%s\n", event.Type, event.Mode)
		if ctx.Err() == nil && event.Mode == "PASSWORD_ENTER" {
			return loconvert.InteractionResponse{Choice: loconvert.InteractionPassword, Password: password}
		}
		return loconvert.InteractionResponse{Choice: loconvert.InteractionAbort}
	})

	result, err := c.Convert(ctx, req)
	if err != nil {
		return fmt.Errorf("convert encrypted document: %w", err)
	}

	printResult("interaction", result)
	_, _ = fmt.Fprintf(os.Stdout, "interaction: PDF saved to %s\n", result.OutputPath)
	return nil
}
