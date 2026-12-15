// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// errUserExpansionForbidden indicates that an arbitrary username home expansion
// (e.g. ~root or ~username/...) was attempted and rejected for security.
var errUserExpansionForbidden = errors.New("expanding ~<user> paths is not allowed for security reasons")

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
// Any attempt to expand paths with "~<username>" returns errUserExpansionForbidden.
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
	return "", fmt.Errorf("%w: %q (use ./%s for a relative path)", errUserExpansionForbidden, path, path)
}

// conversionPaths checks both convert and preview before starting LibreOffice.
func conversionPaths(input, output string) (string, string, error) {
	if input == "" || output == "" {
		return "", "", errors.New("input and output paths are required")
	}

	src, err := expandPath(input)
	if err != nil {
		return "", "", fmt.Errorf("input path: %w", err)
	}

	dst, err := expandPath(output)
	if err != nil {
		return "", "", fmt.Errorf("output path: %w", err)
	}

	if sameFile(src, dst) {
		return "", "", fmt.Errorf("output path would overwrite source file %q; choose a different destination", src)
	}
	return src, dst, nil
}

// sameFile reports whether src and dst refer to the same file (or would once dst
// is created), so the CLI can reject a self-overwriting conversion before
// starting LibreOffice. The engine enforces the same rule authoritatively; this
// is the fail-fast UX guard. Existing files are compared with os.SameFile (hard
// links and symlinks to one inode); a not-yet-existing dst is compared by its
// canonical location.
func sameFile(src, dst string) bool {
	// Canonical-location equality catches identical paths and symlinked
	// directories even when the files do not exist yet.
	if resolveLocation(src) == resolveLocation(dst) {
		return true
	}

	// os.SameFile catches hard links and symlinks to one inode when both exist.
	si, err := os.Stat(src)
	if err != nil {
		return false
	}

	di, err := os.Stat(dst)
	if err != nil {
		return false
	}

	return os.SameFile(si, di)
}

// resolveLocation resolves the symlinks of a path's deepest existing ancestor so
// a missing path still compares by the canonical directory it would land in.
func resolveLocation(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}

	dir := abs
	suffix := ""

	for {
		if _, statErr := os.Stat(dir); statErr == nil {
			break
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}

		suffix = filepath.Join(filepath.Base(dir), suffix)
		dir = parent
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return abs
	}
	return filepath.Join(resolved, suffix)
}

// openPasswordFile expands path, rejects files that group or other users can
// read or write, and returns the opened file. Callers must close it. The "-"
// (stdin) form is handled by callers because it has no filesystem permissions.
func openPasswordFile(path string) (*os.File, error) {
	expanded, err := expandPath(path)
	if err != nil {
		return nil, fmt.Errorf("password file: %w", err)
	}

	info, err := os.Stat(expanded)
	// A stat failure (for example a missing file) is deliberately left to
	// os.Open below so callers keep the existing "open password file" error.
	if err == nil && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("password file %q has permissions %04o; run 'chmod 600 %q' to protect the password",
			expanded, info.Mode().Perm(), expanded)
	}

	f, err := os.Open(expanded) //nolint:gosec // path is the operator-provided password file.
	if err != nil {
		return nil, fmt.Errorf("open password file: %w", err)
	}

	return f, nil
}

// openPasswordSource opens a password input stream from either "-" (stdin) or
// a 0600-protected file path, returning a closer for the opened resource.
func openPasswordSource(path string) (io.Reader, func(), error) {
	if path == "-" {
		return os.Stdin, func() {}, nil
	}

	f, err := openPasswordFile(path)
	if err != nil {
		return nil, func() {}, err
	}

	return f, func() { _ = f.Close() }, nil
}
