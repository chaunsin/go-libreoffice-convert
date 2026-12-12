// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"errors"
	"reflect"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestExtractDocumentFamilies(t *testing.T) {
	for _, sample := range []struct {
		name string
		kind *unotype.Type
		want []TextSection
	}{
		{"writer", xTextDocument, []TextSection{{Name: "Body", Text: "sample text"}}},
		{"calc", xSpreadsheetDocument, []TextSection{{Name: "sheet", Text: "cell\t12.5\n\tlast"}}},
		{"impress", xDrawPagesSupplier, []TextSection{{Name: "page", Text: "sample text"}}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			fake := &fakeTransport{handle: textPeer(t, sample.kind)}
			s := &Session{conn: fake}
			doc := &Object{session: s, oid: "doc", iface: XComponent}

			sections, err := doc.ExtractText(t.Context(), 128)
			if err != nil || !reflect.DeepEqual(sections, sample.want) {
				t.Fatalf("sections = %+v, %v, want %+v", sections, err, sample.want)
			}

			if n := len(s.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked", n)
			}

			if _, err := doc.ExtractText(t.Context(), 1); !errors.Is(err, ErrTextLimit) {
				t.Fatalf("text limit = %v, want ErrTextLimit", err)
			}
		})
	}
}

func textPeer(t *testing.T, kind *unotype.Type) func(fakeCall) (any, []any, error) {
	t.Helper()
	return func(call fakeCall) (any, []any, error) {
		ref := func(oid string, iface *unotype.Type) unotype.Interface {
			return unotype.Interface{Type: iface, OID: oid}
		}

		switch call.method {
		case unotype.MethodQueryInterface:
			iface, ok := call.args[0].(*unotype.Type)
			if !ok {
				t.Fatalf("invalid query: %+v", call)
			}

			if call.oid == "doc" && iface != kind {
				return unotype.Any{Type: unotype.TypeVoid}, nil, nil
			}
			return unotype.Any{Type: iface, Value: ref(call.oid, iface)}, nil, nil
		case getText:
			return ref("body", xText), nil, nil
		case getString:
			return "sample text", nil, nil
		case getSheets:
			return ref("sheets", xSpreadsheets), nil, nil
		case getDrawPages:
			return ref("slides", xDrawPages), nil, nil
		case getCount:
			return int32(1), nil, nil
		case getByIndex:
			switch call.oid {
			case "sheets":
				return unotype.Any{Type: xSpreadsheet, Value: ref("sheet", xSpreadsheet)}, nil, nil
			case "slides":
				return unotype.Any{Type: xDrawPage, Value: ref("page", xDrawPage)}, nil, nil
			case "page":
				return unotype.Any{Type: xShape, Value: ref("shape", xShape)}, nil, nil
			}
		case getName:
			return call.oid, nil, nil
		case createCursor:
			return ref("cursor", xSheetCellCursor), nil, nil
		case gotoStartOfUsedArea, gotoEndOfUsedArea:
			return nil, nil, nil
		case getRangeAddress:
			return &unotype.Struct{Type: rangeAddress, Values: []any{int16(0), int32(0), int32(0), int32(1), int32(1)}}, nil, nil
		case getDataArray:
			return []any{
				[]any{unotype.Any{Type: unotype.TypeString, Value: "cell"}, unotype.Any{Type: unotype.TypeDouble, Value: 12.5}},
				[]any{unotype.Any{Type: unotype.TypeVoid}, unotype.Any{Type: unotype.TypeString, Value: "last"}},
			}, nil, nil
		}

		t.Fatalf("unexpected UNO call %s %s", call.oid, call.method.Name)
		return nil, nil, nil
	}
}
