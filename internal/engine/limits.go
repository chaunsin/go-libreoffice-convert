// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// realPath normalizes a path and resolves the symlinks of its deepest
// existing ancestor (FR-12: comparison happens on resolved absolute paths,
// which closes .. traversal and TOCTOU via symlinked directories).
func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("converter: resolve %q: %w", path, err)
	}

	abs = filepath.Clean(abs)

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
		return "", fmt.Errorf("converter: resolve symlinks of %q: %w", path, err)
	}
	return filepath.Join(resolved, suffix), nil
}

// resolveAllowedDirs resolves the configured whitelist bases once, skipping
// directories that cannot be resolved. The result is cached on the Converter so
// per-request checks compare against fixed bases instead of re-resolving every
// time (m15).
func resolveAllowedDirs(dirs []string) []string {
	var bases []string

	for _, dir := range dirs {
		if base, err := realPath(dir); err == nil {
			bases = append(bases, base)
		}
	}
	return bases
}

// checkWhitelist enforces the optional directory whitelist (FR-12 / A11).
// An empty whitelist means the feature is off and everything is allowed. A
// configured whitelist whose bases all failed to resolve still denies every
// path: enabled is decided by the configuration, not by the resolved cache.
func (c *Converter) checkWhitelist(path string) error {
	if len(c.opts.Limits.AllowedDirs) == 0 {
		return nil
	}

	_, err := c.resolveWhitelisted(path)
	return err
}

// resolveWhitelisted resolves path to its canonical form and enforces the
// whitelist on the resolved path, returning it for the caller to operate on.
// Filesystem operations use this resolved path rather than the original so a
// symlink swapped between request validation and the operation cannot redirect
// the write outside the whitelist (C-L5). With the whitelist off it still
// resolves, so operations always target a canonical path.
func (c *Converter) resolveWhitelisted(path string) (string, error) {
	resolved, err := realPath(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}

	if len(c.opts.Limits.AllowedDirs) == 0 {
		return resolved, nil
	}

	for _, base := range c.allowedDirs {
		if resolved == base || strings.HasPrefix(resolved, base+string(os.PathSeparator)) {
			return resolved, nil
		}
	}

	return "", fmt.Errorf("%w: path %q is outside the allowed directories", ErrInvalidRequest, resolved)
}

// checkSourcePath validates a path-mode input before any URP call (FR-03 /
// FR-12): it must exist, be a regular file and fit the optional size cap. It
// returns the os.FileInfo captured by the stat so the caller can pin the
// source's inode identity for the pre-load re-check (B2 read-side TOCTOU).
func (c *Converter) checkSourcePath(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: source %q does not exist", ErrInvalidRequest, path)
		}
		return nil, fmt.Errorf("converter: stat source %q: %w", path, err)
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: source %q is not a regular file", ErrInvalidRequest, path)
	}

	if c.opts.Limits.MaxInputSize > 0 && info.Size() > c.opts.Limits.MaxInputSize {
		return nil, fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidRequest, c.opts.Limits.MaxInputSize)
	}
	return info, nil
}

// sameFileOrPath reports whether two canonical (realPath-resolved) paths refer
// to the same file. When both exist it uses os.SameFile, catching hard links and
// symlinks to one inode; when dst does not exist yet it compares the canonical
// locations, so a destination about to be created at the source's path is still
// rejected. src must exist (checkSourcePath has already validated it).
func sameFileOrPath(src, dst string) (bool, error) {
	si, err := os.Stat(src)
	if err != nil {
		return false, fmt.Errorf("converter: stat source %q: %w", src, err)
	}

	di, err := os.Stat(dst)
	if err == nil {
		return os.SameFile(si, di), nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("converter: stat destination %q: %w", dst, err)
	}

	return src == dst, nil
}

// baseName / dirName split a path the way exportTemp needs them.
func baseName(path string) string { return filepath.Base(filepath.Clean(path)) }
func dirName(path string) string  { return filepath.Dir(filepath.Clean(path)) }
