package converter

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

// checkWhitelist enforces the optional directory whitelist (FR-12 / A11).
// An empty whitelist means the feature is off and everything is allowed.
func (c *Converter) checkWhitelist(path string) error {
	dirs := c.opts.Limits.AllowedDirs
	if len(dirs) == 0 {
		return nil
	}

	resolvedPath, err := realPath(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}

	for _, dir := range dirs {
		base, err := realPath(dir)
		if err != nil {
			continue
		}

		if resolvedPath == base || strings.HasPrefix(resolvedPath, base+string(os.PathSeparator)) {
			return nil
		}
	}

	return fmt.Errorf("%w: path %q is outside the allowed directories", ErrInvalidRequest, resolvedPath)
}

// checkSourcePath validates a path-mode input before any URP call (FR-03 /
// FR-12): it must exist, be a regular file and fit the optional size cap.
func (c *Converter) checkSourcePath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: source %q does not exist", ErrInvalidRequest, path)
		}
		return fmt.Errorf("converter: stat source %q: %w", path, err)
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: source %q is not a regular file", ErrInvalidRequest, path)
	}

	if c.opts.Limits.MaxInputSize > 0 && info.Size() > c.opts.Limits.MaxInputSize {
		return fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidRequest, c.opts.Limits.MaxInputSize)
	}
	return nil
}

// baseName / dirName split a path the way exportTemp needs them.
func baseName(path string) string { return filepath.Base(filepath.Clean(path)) }
func dirName(path string) string  { return filepath.Dir(filepath.Clean(path)) }
