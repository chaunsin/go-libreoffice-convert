// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import "testing"

func TestParseVersion(t *testing.T) {
	cases := []struct {
		raw                 string
		build               string
		major, minor, patch int
	}{
		{"26.8.3.1", "buildid", 26, 8, 3},
		{"26.8.3", "", 26, 8, 3},
		{"26.8.3.1 (Build ID: xyz)", "", 26, 8, 3},
		{"7.6", "", 7, 6, 0},
		{"26", "", 26, 0, 0},
		{"", "", 0, 0, 0},
		{"garbage", "", 0, 0, 0},
		{"26.x.3", "", 26, 0, 0},
	}
	for _, tc := range cases {
		v := parseVersion(tc.raw, tc.build)
		if v.Major != tc.major || v.Minor != tc.minor || v.Patch != tc.patch {
			t.Errorf("parseVersion(%q) = %d.%d.%d, want %d.%d.%d", tc.raw, v.Major, v.Minor, v.Patch, tc.major, tc.minor, tc.patch)
		}

		if v.Raw != tc.raw || v.BuildID != tc.build {
			t.Errorf("parseVersion(%q) Raw/BuildID = %q/%q, want %q/%q", tc.raw, v.Raw, v.BuildID, tc.raw, tc.build)
		}
	}
}
