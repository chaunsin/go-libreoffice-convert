// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
)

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
