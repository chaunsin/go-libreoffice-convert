// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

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

	ref, ok := ret.(urp.Interface)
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
			NamedValueOf("nodepath", urp.Any{Type: urp.TypeString, Value: path}),
		}

		ret2 := call(t, ctx, msf, CreateInstanceWithArguments, "com.sun.star.configuration.ConfigurationAccess", args)

		ref2, ok := ret2.(urp.Interface)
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
			if a, ok := v.(urp.Any); ok {
				t.Logf("  %s [%s] = %#v", n, a.Type.Name, a.Value)
			}
		}
	}
}
