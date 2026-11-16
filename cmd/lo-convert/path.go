// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrUserExpansionForbidden indicates that an arbitrary username home expansion
// (e.g. ~root or ~username/...) was attempted and rejected for security.
var ErrUserExpansionForbidden = errors.New("expanding ~<user> paths is not allowed for security reasons")

// expandPath resolves a user-provided filesystem path.
// It supports:
//  1. Home directory shortcut: "~" expands to the current user's home directory;
//     "~/..." and "~\..." expand to filepath.Join(homeDir, rest).
//  2. Absolute paths (e.g. "/path/to/file", "C:\path\to\file"): returned cleaned.
//  3. Relative paths (e.g. "file.docx", "./file.docx", "../file.docx"): returned cleaned.
//
// Security Protection:
// Paths referencing arbitrary user accounts via tilde-prefix (e.g. "~user",
// "~user/docs", "~root") are strictly forbidden to prevent user enumeration,
// privilege escalation, and unauthorized access to other users' directories.
// Any attempt to expand paths with "~<username>" returns ErrUserExpansionForbidden.
// To refer to a literal file starting with '~' in the current working directory,
// use "./~name".
func expandPath(path string) (string, error) {
	return expandPathWithHome(path, os.UserHomeDir)
}

// expandPathWithHome allows injecting a custom home directory resolver for testing.
func expandPathWithHome(path string, userHomeDir func() (string, error)) (string, error) {
	if path == "" {
		return "", nil
	}

	if !strings.HasPrefix(path, "~") {
		return filepath.Clean(path), nil
	}

	// Exact "~" refers to the current user's home directory.
	if path == "~" {
		home, err := userHomeDir()
		if err != nil {
			return "", fmt.Errorf("get user home directory: %w", err)
		}
		return filepath.Clean(home), nil
	}

	// Paths starting with "~/" or "~\" refer to subpaths inside current user's home.
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := userHomeDir()
		if err != nil {
			return "", fmt.Errorf("get user home directory: %w", err)
		}
		// Strip leading ~ and separator, and normalize slashes for cross-platform compatibility.
		sub := strings.ReplaceAll(path[2:], "\\", "/")
		return filepath.Join(home, filepath.FromSlash(sub)), nil
	}

	// Any other path starting with "~" represents an arbitrary user name (e.g. ~root, ~alice/docs, ~other).
	// To guard against user enumeration, arbitrary directory access, and username injection,
	// expanding other user accounts is strictly prohibited.
	return "", fmt.Errorf("%w: %q (use ./%s for a relative path)", ErrUserExpansionForbidden, path, path)
}
