// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package platform holds the OS-specific helpers the Standalone runtime needs:
// locating an installed LibreOffice and signaling processes the SDK started
// (docs/design.md §6). It contains no conversion or protocol logic.
package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// ErrNotFound reports that no LibreOffice executable could be located. The
// root loconvert package maps it to LO_NOT_FOUND (design.md §13).
var ErrNotFound = errors.New("platform: libreoffice executable not found")

// ErrExecutableNotFound is an alias for ErrNotFound matching common naming conventions.
var ErrExecutableNotFound = ErrNotFound

// FindExecutable is an alias for DiscoverExecutable.
var FindExecutable = DiscoverExecutable

// defaultPathsFunc returns the default candidates for the current OS. It is a
// package variable so unit tests can override it without touching host filesystems.
var defaultPathsFunc = defaultPaths

// DiscoverExecutable resolves the soffice executable following design.md §6.2:
// explicit path → environment → PATH → OS default install locations. It only
// probes existing installations; it never downloads or installs LibreOffice.
func DiscoverExecutable(explicit string) (string, error) {
	if explicit != "" {
		if err := checkExecutable(explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}

	for _, env := range []string{"LO_EXECUTABLE", "SOFFICE"} {
		if v := os.Getenv(env); v != "" {
			if err := checkExecutable(v); err == nil {
				return v, nil
			}
		}
	}

	if p, err := exec.LookPath("soffice"); err == nil {
		return p, nil
	}

	for _, p := range defaultPathsFunc() {
		if err := checkExecutable(p); err == nil {
			return p, nil
		}
	}

	return "", fmt.Errorf("%w (set LO_EXECUTABLE or install soffice on PATH)", ErrNotFound)
}

func checkExecutable(path string) error {
	info, err := os.Stat(path) //nolint:gosec // G703: probing caller-provided install paths is the discovery contract (design.md §6.2).
	if err != nil {
		return fmt.Errorf("platform: %s: %w", path, err)
	}

	if info.IsDir() {
		return fmt.Errorf("platform: %s is a directory", path)
	}

	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return fmt.Errorf("platform: %s is not executable", path)
	}
	return nil
}

func defaultPaths() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/LibreOffice.app/Contents/MacOS/soffice",
		}
	case "windows":
		return []string{
			`C:\Program Files\LibreOffice\program\soffice.com`,
			`C:\Program Files\LibreOffice\program\soffice.exe`,
			`C:\Program Files (x86)\LibreOffice\program\soffice.com`,
		}
	default:
		return []string{
			"/usr/bin/soffice",
			"/usr/local/bin/soffice",
			"/opt/libreoffice/program/soffice",
			"/snap/bin/soffice",
		}
	}
}
