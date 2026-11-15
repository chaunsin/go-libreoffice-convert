// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// FileURL converts a local filesystem path into the file:// URL form UNO
// expects (FR-03). Relative paths are resolved against the working directory and
// cleaned; spaces, non-ASCII and reserved characters are percent-encoded.
func FileURL(path string) (string, error) {
	if path == "" {
		return "", errors.New("uno: empty file path")
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("uno: resolve %q: %w", path, err)
	}
	return fileURLFromSlashAbs(filepath.ToSlash(abs)), nil
}

// fileURLFromSlashAbs takes an already-absolute, slash-separated path. Keeping it
// separate lets the Windows drive-letter shape be tested on any host.
func fileURLFromSlashAbs(abs string) string {
	// A Windows path is absolute but starts with a drive letter. Without the
	// leading slash url.URL would emit file://C:/dir, parsing C: as the host.
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs
	}

	u := url.URL{Scheme: "file", Path: abs}
	return u.String()
}
