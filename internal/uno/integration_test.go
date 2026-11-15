// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// endpointEnv names the environment variable that enables the M0 integration
// test. It accepts a full UNO URL or a bare host:port.
const endpointEnv = "LO_TEST_ENDPOINT"

// TestM0RealLibreOffice is the automatable part of AC-001 (milestone M0): the
// full FR-01 session bootstrap against a real LibreOffice, one no-argument UNO
// call, and a clean close.
//
// It is skipped unless LO_TEST_ENDPOINT is set. The SDK never starts LibreOffice
// (AGENTS.md H3); a human or test script must launch it first, for example:
//
//	soffice --headless --norestore --nodefault --nofirststartwizard \
//	  '-env:UserInstallation=file:///tmp/lo-go-sdk-m0-profile' \
//	  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
//
// Passing this test is NOT sufficient to pass M0. AC-001 also requires the
// returned value to match the official SDK client on the same runtime, and the
// conclusion to be written into the M0 report. The call result is logged here so
// that comparison can be made and recorded.
func TestM0RealLibreOffice(t *testing.T) {
	raw := os.Getenv(endpointEnv)
	if raw == "" {
		t.Skipf("%s not set; M0 needs a real LibreOffice runtime", endpointEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := Dial(ctx, unoURL(t, raw), discardLogger())
	if err != nil {
		t.Fatalf("Dial(%q): %v", raw, err)
	}

	t.Cleanup(func() { _ = s.Close() })

	t.Logf("session established: context OID %s", s.Context().OID())

	desktop, err := s.Desktop(ctx)
	if err != nil {
		t.Fatalf("bootstrap to XComponentLoader: %v", err)
	}

	t.Logf("desktop OID %s as %s", desktop.OID(), desktop.Interface().Name)

	sm, err := s.ServiceManager(ctx)
	if err != nil {
		t.Fatalf("getServiceManager: %v", err)
	}

	// A no-argument call with a directly comparable return value.
	ret, out, err := sm.Call(ctx, GetAvailableServiceNames)
	if err != nil {
		t.Fatalf("getAvailableServiceNames: %v", err)
	}

	if len(out) != 0 {
		t.Fatalf("getAvailableServiceNames returned %d out parameters, want 0", len(out))
	}

	names, ok := ret.([]any)
	if !ok {
		t.Fatalf("getAvailableServiceNames returned %T, want a sequence of string", ret)
	}

	if len(names) == 0 {
		t.Fatal("getAvailableServiceNames returned an empty sequence")
	}

	list := make([]string, 0, len(names))

	for _, n := range names {
		str, ok := n.(string)
		if !ok {
			t.Fatalf("service name is %T, want string", n)
		}

		list = append(list, str)
	}

	if !slices.Contains(list, DesktopService) {
		t.Fatalf("service list of %d entries does not contain %s", len(list), DesktopService)
	}

	// AC-001 requires this return value to match the official SDK client on the
	// same runtime. The digest makes the comparison exact and order-independent.
	sort.Strings(list)
	digest := sha256.Sum256([]byte(strings.Join(list, "\n")))

	t.Logf("getAvailableServiceNames: %d services, sha256(sorted, newline-joined)=%x", len(list), digest)

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, _, err := s.Context().Call(ctx, GetServiceManager); !errors.Is(err, urp.ErrClosed) {
		t.Fatalf("call after Close = %v, want urp.ErrClosed", err)
	}
}

// unoURL accepts either a full UNO URL or a bare host:port.
func unoURL(t *testing.T, endpoint string) string {
	t.Helper()

	if strings.HasPrefix(strings.ToLower(endpoint), "uno:") {
		return endpoint
	}

	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatalf("%s = %q: want a UNO URL or host:port: %v", endpointEnv, endpoint, err)
	}

	return "uno:socket,host=" + host + ",port=" + port + ";urp;" + initialObjectName
}
