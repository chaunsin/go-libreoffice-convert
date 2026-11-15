// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TestM2ConfigAccess verifies the XMultiServiceFactory.createInstanceWithArguments
// and NamedValue encoding against the real configuration provider, and records the
// runtime source of ProductName/Version for FR-04/FR-14 (H8: measured, not assumed).
func TestM2ConfigAccess(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	node, err := ConfigNode(ctx, s, productNode)
	if err != nil {
		t.Fatalf("ConfigNode(%s): %v", productNode, err)
	}

	names := stringSequence(t, call(t, ctx, node, GetElementNames))

	product, ok := configString(t, call(t, ctx, node, GetByName, "ooName"))
	if !ok || product == "" {
		t.Fatalf("ooName = %q, want a non-empty product name", product)
	}

	version, ok := configString(t, call(t, ctx, node, GetByName, "ooSetupVersionAboutBox"))
	if !ok || !regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`).MatchString(version) {
		t.Fatalf("ooSetupVersionAboutBox = %q, want a four-part version", version)
	}

	t.Logf("runtime product=%q version=%q (%d config properties)", product, version, len(names))

	// Measured on 26.8.3.1: this node carries no build id. FR-04 asks for one, so
	// the gap is recorded as an open question rather than filled with a guess.
	for _, n := range names {
		if n == "ooSetupBuildId" || n == "BuildID" {
			t.Logf("build id property %q is present; re-check the FR-04 open question", n)
		}
	}
}

func configString(t *testing.T, v any) (string, bool) {
	t.Helper()

	a, ok := v.(urp.Any)
	if !ok {
		t.Fatalf("config value is %T, want urp.Any", v)
	}

	s, ok := a.Value.(string)

	return s, ok
}
