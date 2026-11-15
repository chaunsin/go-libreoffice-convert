// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"strconv"
	"strings"
)

// VersionInfo is the parsed LibreOffice version (docs/design.md §15.1). Raw
// keeps the original string; BuildID is empty until a stable remote source is
// confirmed. Capability detection, not the version number, decides whether a
// feature exists (§15.2).
type VersionInfo struct {
	Major   int
	Minor   int
	Patch   int
	BuildID string
	Raw     string
}

// parseVersion reads the leading Major.Minor.Patch numeric components of a
// LibreOffice version string such as "26.8.3.1" or "26.8.3.1 (Build ID: ...)".
// A non-numeric component stops parsing; the rest stays in Raw.
func parseVersion(raw, buildID string) VersionInfo {
	v := VersionInfo{BuildID: buildID, Raw: raw}

	s := raw
	if i := strings.IndexAny(s, " ("); i >= 0 {
		s = s[:i]
	}

	targets := []*int{&v.Major, &v.Minor, &v.Patch}
	for i, part := range strings.Split(s, ".") {
		if i >= len(targets) {
			break
		}

		n, err := strconv.Atoi(part)
		if err != nil {
			break
		}

		*targets[i] = n
	}
	return v
}
