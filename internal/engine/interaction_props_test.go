// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func TestWithInteractionHandler(t *testing.T) {
	props := []any{"existing"}

	if got := withInteractionHandler(props, ""); len(got) != 1 || got[0] != "existing" {
		t.Fatalf("empty oid changed props: %+v", got)
	}

	got := withInteractionHandler(props, "handler-1")
	if len(got) != 2 {
		t.Fatalf("props = %+v, want 2 entries", got)
	}

	value, ok := got[1].(*urp.Struct)
	if !ok {
		t.Fatalf("interaction property is %T, want *urp.Struct", got[1])
	}

	if len(value.Values) < 4 {
		t.Fatalf("property values = %+v", value.Values)
	}

	name, ok := value.Values[0].(string)
	if !ok || name != "InteractionHandler" {
		t.Fatalf("property name = %v", value.Values[0])
	}

	anyValue, ok := value.Values[2].(urp.Any)
	if !ok || anyValue.Type != uno.XInteractionHandler {
		t.Fatalf("property value = %+v", value.Values[2])
	}

	ref, ok := anyValue.Value.(urp.Interface)
	if !ok || ref.OID != "handler-1" || ref.Type != uno.XInteractionHandler {
		t.Fatalf("handler reference = %+v", anyValue.Value)
	}
}
