// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func TestExtractDocumentFamilies(t *testing.T) {
	for _, sample := range []struct {
		name  string
		kind  *unotype.Type
		want  []TextSection
		calls int
	}{
		{"writer", xTextDocument, []TextSection{{Name: "Body", Text: "sample text"}}, 6},
		{"calc", xSpreadsheetDocument, []TextSection{{Name: "sheet", Text: "cell\t12.5\n\tlast"}}, 16},
		{"impress", xDrawPagesSupplier, []TextSection{{Name: "page", Text: "sample text"}}, 12},
	} {
		t.Run(sample.name, func(t *testing.T) {
			fake := &fakeTransport{handle: textPeer(t, sample.kind)}
			s := &Session{conn: fake}
			doc := &Object{session: s, oid: "doc", iface: XComponent}

			limit := int64(len(sample.want[0].Name) + len(sample.want[0].Text))

			sections, err := doc.ExtractText(t.Context(), limit)
			if err != nil || !slices.Equal(sections, sample.want) {
				t.Fatalf("sections = %+v, %v, want %+v", sections, err, sample.want)
			}

			if n := len(s.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked", n)
			}

			if got := len(fake.recorded()); got != sample.calls {
				t.Fatalf("made %d UNO calls, want %d", got, sample.calls)
			}

			if _, err := doc.ExtractText(t.Context(), limit-1); !errors.Is(err, ErrTextLimit) {
				t.Fatalf("text limit = %v, want ErrTextLimit", err)
			}

			if n := len(s.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked after reaching limit", n)
			}
		})
	}
}

func TestExtractWriterParagraphs(t *testing.T) {
	largeBody := strings.Repeat("a\n", 999) + "a"

	for _, sample := range []struct {
		name       string
		body       string
		paragraphs []string
		manual     bool
		table      bool
	}{
		{name: "empty", paragraphs: []string{""}},
		{name: "line endings", body: "first\r\n\r\nlast\r", paragraphs: []string{"first", "", "last", ""}},
		{name: "large", body: largeBody, paragraphs: strings.Split(largeBody, "\n")},
		{name: "manual breaks", body: "first\ncontinued\nlast", paragraphs: []string{"first\ncontinued", "last"}, manual: true},
		{name: "leading table", body: "last", paragraphs: []string{"cell\ncontinued", "", "last"}, table: true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			base := textPeer(t, xTextDocument)

			children := map[string][]string{"body": {"first", "last"}, "A1": {"cell", "empty"}}
			if sample.table {
				children["body"][0] = "table"
			}

			text := map[string]string{"first": "first\ncontinued", "cell": "cell\ncontinued", "empty": "", "last": "last"}
			position := make(map[string]int)
			fake := &fakeTransport{handle: func(c fakeCall) (any, []any, error) {
				switch c.method {
				case unotype.MethodQueryInterface:
					if c.args[0] == xSearchable {
						return anyOf(xSearchable, "doc"), nil, nil
					}

					if c.oid == "table" && c.args[0] == xTextRange {
						return unotype.Any{Type: unotype.TypeVoid}, nil, nil
					}
				case getString:
					if c.iface == xText {
						return sample.body, nil, nil
					}
					return text[c.oid], nil, nil
				case hasElements:
					return sample.table, nil, nil
				case createSearchDescriptor:
					return unotype.Interface{Type: xSearchDescriptor, OID: "search"}, nil, nil
				case setSearchString:
					if c.args[0] != "\n" {
						t.Fatalf("unexpected search string: %q", c.args[0])
					}
					return nil, nil, nil
				case findFirst:
					match := unotype.Interface{Type: XInterface}
					if sample.manual {
						match.OID = "match"
					}
					return match, nil, nil
				case CreateEnumeration:
					position[c.oid] = 0
					return unotype.Interface{Type: XEnumeration, OID: c.oid}, nil, nil
				case HasMoreElements:
					return position[c.oid] < len(children[c.oid]), nil, nil
				case NextElement:
					oid := children[c.oid][position[c.oid]]
					position[c.oid]++
					return anyOf(xTextContent, oid), nil, nil
				case getCellNames:
					return []any{"A1"}, nil, nil
				case getCellByName:
					if c.args[0] != "A1" {
						t.Fatalf("unexpected Writer cell: %v", c.args[0])
					}
					return unotype.Interface{Type: xCell, OID: "A1"}, nil, nil
				}
				return base(c)
			}}
			doc := &Object{session: &Session{conn: fake}, oid: "doc", iface: XComponent}

			var (
				want  []TextSection
				limit int64
			)

			for _, text := range sample.paragraphs {
				want = append(want, TextSection{"Body", text})
				limit += int64(len("Body") + len(text))
			}

			got, err := doc.ExtractText(t.Context(), limit)
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("sections = %#v, %v, want %#v", got, err, want)
			}

			if !sample.manual && !sample.table && len(fake.recorded()) > 10 {
				t.Fatalf("%d UNO calls for plain paragraphs, want at most 10", len(fake.recorded()))
			}

			if sample.manual && !slices.ContainsFunc(fake.released, func(c fakeCall) bool {
				return c.oid == "match" && c.iface == XInterface
			}) {
				t.Fatal("Writer search result was not released")
			}

			if n := len(doc.session.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked", n)
			}

			if _, err := doc.ExtractText(t.Context(), limit-1); !errors.Is(err, ErrTextLimit) {
				t.Fatalf("paragraph limit = %v, want ErrTextLimit", err)
			}

			if n := len(doc.session.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked after reaching limit", n)
			}
		})
	}
}

func TestExtractImpressGroups(t *testing.T) {
	children := map[string][]string{
		"slides":  {"opening", "closing"},
		"opening": {"before", "group", "picture", "after"},
		"group":   {"inside", "nested"},
		"nested":  {"一", "二"},
		"closing": {"end"},
	}
	want := []TextSection{{"opening", "before\ninside\n一\n二\nafter"}, {"closing", "end"}}

	limit := int64(len(want[0].Name) + len(want[0].Text) + len(want[1].Name) + len(want[1].Text))
	for _, sample := range []struct {
		name    string
		limit   int64
		wantErr error
	}{
		{"ordered", limit, nil},
		{"limit", limit - 1, ErrTextLimit},
		{"cancel", limit, context.Canceled},
		{"malformed", limit, urp.ErrProtocol},
		{"nesting", limit, ErrTextLimit},
		{"count", limit, ErrTextLimit},
	} {
		t.Run(sample.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			base := textPeer(t, xDrawPagesSupplier)
			fake := &fakeTransport{handle: func(c fakeCall) (any, []any, error) {
				members, isContainer := children[c.oid]
				switch c.method {
				case getCount:
					if c.oid == "nested" && sample.name == "count" {
						return int32(maxTextItems), nil, nil
					}
					return int32(len(members)), nil, nil
				case getByIndex:
					index, ok := c.args[0].(int32)
					if !ok {
						t.Fatalf("invalid index %v", c.args[0])
					}

					if c.oid == "slides" {
						return anyOf(xDrawPage, members[index]), nil, nil
					}

					if c.oid == "nested" && sample.name == "nesting" {
						return anyOf(xShape, "nested"), nil, nil
					}
					return anyOf(xShape, members[index]), nil, nil
				case unotype.MethodQueryInterface:
					if c.oid == "picture" || c.args[0] == xTextRange && isContainer {
						return unotype.Any{Type: unotype.TypeVoid}, nil, nil
					}

					if c.args[0] == xShapes && !isContainer {
						t.Fatalf("unnecessary XShapes query on text shape %s", c.oid)
					}
				case getString:
					if c.oid == "一" {
						switch sample.name {
						case "cancel":
							cancel()
						case "malformed":
							return false, nil, nil
						}
					}
					return c.oid, nil, nil
				}
				return base(c)
			}}
			doc := &Object{session: &Session{conn: fake}, oid: "doc", iface: XComponent}

			got, err := doc.ExtractText(ctx, sample.limit)
			if !errors.Is(err, sample.wantErr) {
				t.Fatalf("error = %v, want %v", err, sample.wantErr)
			}

			if err != nil && got != nil || err == nil && !slices.Equal(got, want) {
				t.Fatalf("unexpected sections: %#v, error %v", got, err)
			}

			if n := len(doc.session.refs); n != 0 {
				t.Fatalf("%d UNO objects still tracked", n)
			}
		})
	}
}

func TestExtractCalcRejectsLargeRangeBeforeReading(t *testing.T) {
	base := textPeer(t, xSpreadsheetDocument)
	fake := &fakeTransport{handle: func(c fakeCall) (any, []any, error) {
		if c.method == getDataArray {
			t.Fatal("read cells when even the separators exceed the budget")
		}
		return base(c)
	}}

	doc := &Object{session: &Session{conn: fake}, oid: "doc", iface: XComponent}
	if _, err := doc.ExtractText(t.Context(), int64(len("sheet"))+2); !errors.Is(err, ErrTextLimit) {
		t.Fatalf("range limit = %v, want ErrTextLimit", err)
	}

	if n := len(doc.session.refs); n != 0 {
		t.Fatalf("%d UNO objects still tracked", n)
	}
}

// TestIntegrationExtractTextSections needs LO_TEST_ENDPOINT and a shared
// checkout visible to the LibreOffice process (SPEC-006, item 12).
func TestIntegrationExtractTextSections(t *testing.T) {
	session := dialForTest(t)
	for _, sample := range []struct {
		file string
		want []TextSection
	}{
		{"sample.docx", []TextSection{{"Body", "中文转换测试 Hello DOCX"}, {"Body", "Second paragraph for the PDF export fixture."}}},
		{"paragraphs.fodt", []TextSection{
			{"Body", "Table cell"},
			{"Body", "Second\nline"},
			{"Body", "Another paragraph"},
			{"Body", "Next table"},
			{"Body", "After\ncontinued"},
			{"Body", ""},
			{"Body", "Last"},
		}},
		{"preview.fods", []TextSection{{"First", "First sheet"}, {"Second", "Second sheet"}}},
		{"groups.fodp", []TextSection{{"Opening", "Before\nInside\nNested\nAlso nested\nAfter"}, {"Closing", "End"}}},
	} {
		t.Run(sample.file, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			source, err := FileURL(filepath.Join("..", "..", "testdata", sample.file))
			if err != nil {
				t.Fatal(err)
			}

			doc, err := session.LoadComponent(ctx, source, []any{
				PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
				PropertyValueOf("ReadOnly", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
				PropertyValueOf("MacroExecutionMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
				PropertyValueOf("UpdateDocMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
			})
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = doc.Release() }()

			closeable, err := doc.QueryInterface(ctx, XCloseable)
			if err != nil {
				call(ctx, t, doc, Dispose)
				t.Fatal(err)
			}

			defer func() { _ = closeable.Release() }()
			defer call(ctx, t, closeable, Close, false)

			got, err := doc.ExtractText(ctx, 4096)
			if err != nil || !slices.Equal(got, sample.want) {
				t.Fatalf("extracted %#v, %v, want %#v", got, err, sample.want)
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

			if kind == xTextDocument && iface == xTextTablesSupplier {
				return anyOf(iface, call.oid), nil, nil
			}

			if call.oid == "doc" && iface != kind {
				return unotype.Any{Type: unotype.TypeVoid}, nil, nil
			}
			return unotype.Any{Type: iface, Value: ref(call.oid, iface)}, nil, nil
		case getText:
			return ref("body", xText), nil, nil
		case getTextTables:
			return ref("tables", XNameAccess), nil, nil
		case hasElements:
			return false, nil, nil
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
