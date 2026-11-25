// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TestM2ConfigAccess verifies the XMultiServiceFactory.createInstanceWithArguments
// and NamedValue encoding against the real configuration provider, and records the
// runtime source of ProductName/Version for FR-04/FR-14 (H8: measured, not assumed).
func TestM2ConfigAccess(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	node, err := s.ConfigNode(ctx, productNode)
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

// TestProbeProductConfig exercises the config-probe path: the configuration
// provider is created explicitly and both product nodes are inspected.
func TestProbeProductConfig(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sm, err := s.ServiceManager(ctx)
	if err != nil {
		t.Fatalf("ServiceManager: %v", err)
	}

	ret, _, err := sm.Call(ctx, CreateInstanceWithContext, "com.sun.star.configuration.ConfigurationProvider", s.Context().asValue())
	if err != nil {
		t.Fatalf("create ConfigurationProvider: %v", err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok {
		t.Fatalf("provider returned %T", ret)
	}

	provider := s.track(&Object{session: s, oid: ref.OID, iface: XInterface})

	msf, err := provider.QueryInterface(ctx, XMultiServiceFactory)
	if err != nil {
		t.Fatalf("query XMultiServiceFactory: %v", err)
	}

	for _, path := range []string{"/org.openoffice.Setup", "/org.openoffice.Setup/Office"} {
		args := []any{
			NamedValueOf("nodepath", unotype.Any{Type: unotype.TypeString, Value: path}),
		}

		ret2 := call(t, ctx, msf, CreateInstanceWithArguments, "com.sun.star.configuration.ConfigurationAccess", args)

		ref2, ok := ret2.(unotype.Interface)
		if !ok {
			t.Fatalf("ConfigurationAccess returned %T", ret2)
		}

		node := s.track(&Object{session: s, oid: ref2.OID, iface: XInterface})

		na, err := node.QueryInterface(ctx, XNameAccess)
		if err != nil {
			t.Fatalf("query XNameAccess on config node: %v", err)
		}

		names := stringSequence(t, call(t, ctx, na, GetElementNames))
		t.Logf("%s has %d entries: %v", path, len(names), names)

		for _, n := range names {
			v := call(t, ctx, na, GetByName, n)
			if a, ok := v.(unotype.Any); ok {
				t.Logf("  %s [%s] = %#v", n, a.Type.Name, a.Value)
			}
		}
	}
}

func TestConfigProtocolErrors(t *testing.T) {
	t.Run("ConfigNode non-interface", func(t *testing.T) {
		tr := newFakeTransport()
		tr.handle = func(c fakeCall) (any, []any, error) {
			if c.method == CreateInstanceWithArguments {
				return "not-an-iface", nil, nil
			}
			return discoverHandle(c)
		}

		s := testSession(t, tr)
		defer func() { _ = s.Close() }()

		_, err := s.ConfigNode(context.Background(), productNode)
		if !errors.Is(err, urp.ErrProtocol) {
			t.Fatalf("ConfigNode err = %v, want urp.ErrProtocol", err)
		}
	})

	t.Run("readConfigString non-any and non-string", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			reply any
		}{
			{"non-any", "plain-string"},
			{"non-string value", unotype.Any{Type: unotype.TypeLong, Value: int32(42)}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr := newFakeTransport()
				tr.handle = func(c fakeCall) (any, []any, error) {
					if c.method == GetByName {
						return tc.reply, nil, nil
					}
					return discoverHandle(c)
				}

				s := testSession(t, tr)
				defer func() { _ = s.Close() }()

				node, err := s.ConfigNode(context.Background(), productNode)
				if err != nil {
					t.Fatalf("ConfigNode: %v", err)
				}
				defer func() { _ = node.Release() }()

				if _, err := readConfigString(context.Background(), node, "ooName"); !errors.Is(err, urp.ErrProtocol) {
					t.Fatalf("readConfigString err = %v, want urp.ErrProtocol", err)
				}
			})
		}
	})
}

func configString(t *testing.T, v any) (string, bool) {
	t.Helper()

	a, ok := v.(unotype.Any)
	if !ok {
		t.Fatalf("config value is %T, want unotype.Any", v)
	}

	s, ok := a.Value.(string)

	return s, ok
}
