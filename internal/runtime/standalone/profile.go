// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"fmt"
	"os"
	"path/filepath"
)

// workerDirs holds the per-worker private directories (design.md §6.3): an
// independent profile, temp space and log directory.
type workerDirs struct {
	profile string
	tmp     string
	logs    string
}

func makeWorkerDirs(sessionDir, id string) (workerDirs, error) {
	base := filepath.Join(sessionDir, id)

	d := workerDirs{
		profile: filepath.Join(base, "profile"),
		tmp:     filepath.Join(base, "tmp"),
		logs:    filepath.Join(base, "logs"),
	}
	for _, p := range []string{d.profile, d.tmp, d.logs} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return workerDirs{}, fmt.Errorf("standalone: create %s: %w", p, err)
		}
	}
	return d, nil
}
