// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TextSection is one Writer body paragraph, spreadsheet, or presentation slide.
type TextSection struct {
	Name string
	Text string
}

const (
	maxTextItems = 100_000
	maxTextDepth = 64
)

// ErrTextLimit reports a document whose text or used area exceeds the bound.
var ErrTextLimit = errors.New("uno: document text exceeds extraction limits")

// The method IDs follow the respective offapi and udkapi IDL declarations
// at core 34554daa, including inherited XModel, XCellRange and XElementAccess
// slots for getText, createCursor and the two index-access methods.
var (
	xTextDocument        = interfaceType("text.XTextDocument")
	xText                = interfaceType("text.XText")
	xTextRange           = interfaceType("text.XTextRange")
	xTextContent         = interfaceType("text.XTextContent")
	xTextTablesSupplier  = interfaceType("text.XTextTablesSupplier")
	xTextTable           = interfaceType("text.XTextTable")
	xCell                = interfaceType("table.XCell")
	xSearchable          = interfaceType("util.XSearchable")
	xSearchDescriptor    = interfaceType("util.XSearchDescriptor")
	xSpreadsheetDocument = interfaceType("sheet.XSpreadsheetDocument")
	xSpreadsheets        = interfaceType("sheet.XSpreadsheets")
	xSpreadsheet         = interfaceType("sheet.XSpreadsheet")
	xSheetCellCursor     = interfaceType("sheet.XSheetCellCursor")
	xUsedAreaCursor      = interfaceType("sheet.XUsedAreaCursor")
	xRangeAddressable    = interfaceType("sheet.XCellRangeAddressable")
	xRangeData           = interfaceType("sheet.XCellRangeData")
	xDrawPagesSupplier   = interfaceType("drawing.XDrawPagesSupplier")
	xDrawPages           = interfaceType("drawing.XDrawPages")
	xDrawPage            = interfaceType("drawing.XDrawPage")
	xShape               = interfaceType("drawing.XShape")
	xShapes              = interfaceType("drawing.XShapes")
	xIndexAccess         = interfaceType("container.XIndexAccess")
	xNamed               = interfaceType("container.XNamed")

	rangeAddress = &unotype.Type{Class: unotype.ClassStruct, Name: "com.sun.star.table.CellRangeAddress", Fields: []unotype.Field{
		{Name: "Sheet", Type: unotype.TypeShort},
		{Name: "StartColumn", Type: unotype.TypeLong},
		{Name: "StartRow", Type: unotype.TypeLong},
		{Name: "EndColumn", Type: unotype.TypeLong},
		{Name: "EndRow", Type: unotype.TypeLong},
	}}

	getText   = &unotype.Method{Name: "getText", FunctionID: 17, Return: xText}
	getString = &unotype.Method{Name: "getString", FunctionID: 6, Return: unotype.TypeString}
	// getTextTables returns XNameAccess, which inherits hasElements from XElementAccess.
	getTextTables = &unotype.Method{Name: "getTextTables", FunctionID: 3, Return: XNameAccess}
	hasElements   = &unotype.Method{Name: "hasElements", FunctionID: 4, Return: unotype.TypeBoolean}
	// getCellByName follows the inherited XComponent and XTextContent slots in XTextTable.idl.
	getCellByName = &unotype.Method{
		Name: "getCellByName", FunctionID: 11, Return: xCell, In: []*unotype.Type{unotype.TypeString},
	}
	getCellNames           = &unotype.Method{Name: "getCellNames", FunctionID: 12, Return: unotype.SequenceOf(unotype.TypeString)}
	createSearchDescriptor = &unotype.Method{Name: "createSearchDescriptor", FunctionID: 3, Return: xSearchDescriptor}
	setSearchString        = &unotype.Method{
		Name: "setSearchString", FunctionID: 11, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.TypeString},
	}
	findFirst           = &unotype.Method{Name: "findFirst", FunctionID: 5, Return: XInterface, In: []*unotype.Type{xSearchDescriptor}}
	getSheets           = &unotype.Method{Name: "getSheets", FunctionID: 3, Return: xSpreadsheets}
	createCursor        = &unotype.Method{Name: "createCursor", FunctionID: 7, Return: xSheetCellCursor}
	gotoStartOfUsedArea = &unotype.Method{
		Name: "gotoStartOfUsedArea", FunctionID: 3, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.TypeBoolean},
	}
	gotoEndOfUsedArea = &unotype.Method{
		Name: "gotoEndOfUsedArea", FunctionID: 4, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.TypeBoolean},
	}
	getRangeAddress = &unotype.Method{Name: "getRangeAddress", FunctionID: 3, Return: rangeAddress}
	getDataArray    = &unotype.Method{
		Name: "getDataArray", FunctionID: 3, Return: unotype.SequenceOf(unotype.SequenceOf(unotype.TypeAny)),
	}
	getDrawPages = &unotype.Method{Name: "getDrawPages", FunctionID: 3, Return: xDrawPages}
	getCount     = &unotype.Method{Name: "getCount", FunctionID: 5, Return: unotype.TypeLong}
	getByIndex   = &unotype.Method{Name: "getByIndex", FunctionID: 6, Return: unotype.TypeAny, In: []*unotype.Type{unotype.TypeLong}}
	getName      = &unotype.Method{Name: "getName", FunctionID: 3, Return: unotype.TypeString}
)

// ExtractText reads a loaded Writer, Calc or Impress document in UNO order.
func (o *Object) ExtractText(ctx context.Context, limit int64) ([]TextSection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if limit < 0 {
		return nil, ErrTextLimit
	}

	extract := textCollector{left: limit, objectsLeft: maxTextItems}

	work := []struct {
		iface *unotype.Type
		read  func(context.Context, *Object) error
	}{
		{xTextDocument, extract.writer},
		{xSpreadsheetDocument, extract.calc},
		{xDrawPagesSupplier, extract.slides},
	}
	for _, kind := range work {
		doc, err := o.QueryInterface(ctx, kind.iface)
		if errors.Is(err, ErrUnsupportedInterface) {
			continue
		}

		if err != nil {
			return nil, err
		}

		readErr := kind.read(ctx, doc)
		_ = doc.Release()

		if readErr != nil {
			return nil, readErr
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return extract.sections, nil
	}
	return nil, ErrUnsupportedInterface
}

type textCollector struct {
	sections    []TextSection
	left        int64
	objectsLeft int32
}

func (e *textCollector) append(name, text string) error {
	n := int64(len(text)) + int64(len(name))
	if n > e.left || len(e.sections) >= maxTextItems {
		return ErrTextLimit
	}

	e.left -= n
	e.sections = append(e.sections, TextSection{Name: name, Text: text})
	return nil
}

func (e *textCollector) writer(ctx context.Context, doc *Object) error {
	body, err := callTextObject(ctx, doc, getText)
	if err != nil {
		return err
	}
	defer func() { _ = body.Release() }()

	// Writer's whole-body getString can omit a table at the beginning of
	// the document. Check before reading or splitting the flattened text.
	tables, err := hasWriterTables(ctx, doc)
	if err != nil {
		return err
	}

	if tables {
		return e.writerParagraphs(ctx, body, 0)
	}

	// XText inherits getString through XSimpleText and XTextRange.
	text, err := callString(ctx, body, getString)
	if err != nil {
		return err
	}

	if int64(len(text))+int64(len("Body")) > e.left {
		return ErrTextLimit
	}

	end := strings.IndexAny(text, "\r\n")
	if end < 0 {
		return e.append("Body", text)
	}

	// Writer exports paragraph ends using the host line ending. A literal LF
	// inside a paragraph is indistinguishable on Unix. Search within text
	// nodes once to avoid a round trip per ordinary paragraph.
	// core 34554daa: sw/source/filter/ascii/{ascatr,wrtasc}.cxx and
	// sw/source/uibase/uno/unotxdoc.cxx (SwXTextDocument::FindAny).
	manual, err := hasManualLineBreak(ctx, doc)
	if err != nil {
		return err
	}

	if manual {
		return e.writerParagraphs(ctx, body, 0)
	}

	// CRLF and LF are the native Writer delimiters on supported platforms.
	// Count them before growing the result, especially for many empty lines.
	count := strings.Count(text, "\n") + 1
	if count > maxTextItems || int64(count)*int64(len("Body")) > e.left {
		return ErrTextLimit
	}

	e.sections = make([]TextSection, 0, count)

	for end >= 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := e.append("Body", text[:end]); err != nil {
			return err
		}

		if strings.HasPrefix(text[end:], "\r\n") {
			end++
		}

		text = text[end+1:]
		end = strings.IndexAny(text, "\r\n")
	}
	return e.append("Body", text)
}

func hasWriterTables(ctx context.Context, doc *Object) (bool, error) {
	supplier, err := doc.QueryInterface(ctx, xTextTablesSupplier)
	if err != nil {
		return false, err
	}
	defer func() { _ = supplier.Release() }()

	tables, err := callTextObject(ctx, supplier, getTextTables)
	if err != nil {
		return false, err
	}
	defer func() { _ = tables.Release() }()

	raw, _, err := tables.Call(ctx, hasElements)
	if err != nil {
		return false, err
	}

	has, ok := raw.(bool)
	if !ok {
		return false, urp.MarkProtocol(errors.New("uno: invalid Writer table collection state"))
	}
	return has, nil
}

func hasManualLineBreak(ctx context.Context, doc *Object) (bool, error) {
	search, err := doc.QueryInterface(ctx, xSearchable)
	if err != nil {
		return false, err
	}
	defer func() { _ = search.Release() }()

	descriptor, err := callTextObject(ctx, search, createSearchDescriptor)
	if err != nil {
		return false, err
	}
	defer func() { _ = descriptor.Release() }()

	if _, _, setErr := descriptor.Call(ctx, setSearchString, "\n"); setErr != nil {
		return false, setErr
	}

	raw, _, err := search.Call(ctx, findFirst, descriptor.asValue())
	if err != nil {
		return false, err
	}

	match, ok := raw.(unotype.Interface)
	if !ok {
		return false, urp.MarkProtocol(errors.New("uno: invalid Writer search result"))
	}

	if match.OID == "" {
		return false, nil
	}

	return true, doc.session.conn.Release(match.OID, XInterface)
}

// writerParagraphs enumerates both paragraphs and tables. A paragraph cursor
// skips tables entirely. See SwXParagraphEnumerationImpl::NextElement_Impl in
// sw/source/core/unocore/unoobj2.cxx (core 34554daa).
func (e *textCollector) writerParagraphs(ctx context.Context, body *Object, depth int) error {
	if depth > maxTextDepth {
		return ErrTextLimit
	}

	access, err := body.QueryInterface(ctx, XEnumerationAccess)
	if err != nil {
		return err
	}
	defer func() { _ = access.Release() }()

	enum, err := callTextObject(ctx, access, CreateEnumeration)
	if err != nil {
		return err
	}
	defer func() { _ = enum.Release() }()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		more, _, err := enum.Call(ctx, HasMoreElements)
		if err != nil {
			return err
		}

		has, ok := more.(bool)
		if !ok {
			return urp.MarkProtocol(errors.New("uno: invalid Writer enumeration state"))
		}

		if !has {
			return nil
		}

		if e.objectsLeft == 0 {
			return ErrTextLimit
		}

		e.objectsLeft--

		element, err := callTextObject(ctx, enum, NextElement)
		if err != nil {
			return err
		}

		text, err := textRangeString(ctx, element)
		switch {
		case errors.Is(err, ErrUnsupportedInterface):
			err = e.writerTable(ctx, element, depth+1)
		case err == nil:
			err = e.append("Body", text)
		}

		_ = element.Release()

		if err != nil {
			return err
		}
	}
}

// writerTable uses Writer's row-major cell order, including split and merged
// cells (sw/source/core/unocore/unotbl.cxx, lcl_InspectLines, core 34554daa).
func (e *textCollector) writerTable(ctx context.Context, element *Object, depth int) error {
	table, err := element.QueryInterface(ctx, xTextTable)
	if err != nil {
		return err
	}
	defer func() { _ = table.Release() }()

	raw, _, err := table.Call(ctx, getCellNames)
	if err != nil {
		return err
	}

	names, err := stringsFromSequence(raw)
	if err != nil {
		return urp.MarkProtocol(err)
	}

	if len(names) > int(e.objectsLeft) {
		return ErrTextLimit
	}

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}

		cell, err := callTextObject(ctx, table, getCellByName, name)
		if err != nil {
			return err
		}

		err = e.writerParagraphs(ctx, cell, depth)
		_ = cell.Release()

		if err != nil {
			return err
		}
	}
	return nil
}

func (e *textCollector) calc(ctx context.Context, doc *Object) error {
	sheets, err := callTextObject(ctx, doc, getSheets)
	if err != nil {
		return err
	}
	defer func() { _ = sheets.Release() }()

	return e.eachTextObject(ctx, sheets, func(n int32, sheet *Object) error {
		label, err := sectionName(ctx, sheet, "Sheet", n)
		if err != nil {
			return err
		}

		limit := e.left - int64(len(label))
		if limit < 0 {
			return ErrTextLimit
		}

		result, err := sheetText(ctx, sheet, limit)
		if err != nil {
			return err
		}
		return e.append(label, result)
	})
}

func (e *textCollector) slides(ctx context.Context, doc *Object) error {
	pages, err := callTextObject(ctx, doc, getDrawPages)
	if err != nil {
		return err
	}
	defer func() { _ = pages.Release() }()

	return e.eachTextObject(ctx, pages, func(n int32, page *Object) error {
		label, err := sectionName(ctx, page, "Slide", n)
		if err != nil {
			return err
		}

		slide := slideText{left: e.left - int64(len(label))}
		if slide.left < 0 {
			return ErrTextLimit
		}

		if err := e.readShapes(ctx, page, &slide, 0); err != nil {
			return err
		}
		return e.append(label, slide.text.String())
	})
}

type slideText struct {
	text      strings.Builder
	left      int64
	separator string
}

// readShapes visits GroupShape children via XShapes in the same order as a
// draw page. Query groups only for shapes that lack XTextRange. See core
// 34554daa, svx/source/unodraw/unoshap2.cxx (SvxShapeGroup::queryAggregation).
func (e *textCollector) readShapes(ctx context.Context, shapes *Object, slide *slideText, depth int) error {
	if depth > maxTextDepth {
		return ErrTextLimit
	}

	return e.eachTextObject(ctx, shapes, func(_ int32, shape *Object) error {
		content, err := textRangeString(ctx, shape)
		if errors.Is(err, ErrUnsupportedInterface) {
			group, groupErr := shape.QueryInterface(ctx, xShapes)
			if errors.Is(groupErr, ErrUnsupportedInterface) {
				return nil
			}

			if groupErr != nil {
				return groupErr
			}

			defer func() { _ = group.Release() }()

			return e.readShapes(ctx, group, slide, depth+1)
		}

		if err != nil {
			return err
		}

		slide.left -= int64(len(content)) + int64(len(slide.separator))
		if slide.left < 0 {
			return ErrTextLimit
		}

		slide.text.WriteString(slide.separator)
		slide.text.WriteString(content)
		slide.separator = "\n"
		return nil
	})
}

func sheetText(ctx context.Context, sheet *Object, limit int64) (string, error) {
	if sheet.iface != xSpreadsheet {
		spreadsheet, err := sheet.QueryInterface(ctx, xSpreadsheet)
		if err != nil {
			return "", err
		}
		defer func() { _ = spreadsheet.Release() }()

		sheet = spreadsheet
	}

	cursor, err := callTextObject(ctx, sheet, createCursor)
	if err != nil {
		return "", err
	}

	defer func() { _ = cursor.Release() }()

	if areaErr := selectUsedArea(ctx, cursor, limit); areaErr != nil {
		return "", areaErr
	}

	data, err := cursor.QueryInterface(ctx, xRangeData)
	if err != nil {
		return "", err
	}

	defer func() { _ = data.Release() }()

	raw, _, err := data.Call(ctx, getDataArray)
	if err != nil {
		return "", err
	}
	return tableText(ctx, raw, limit)
}

func selectUsedArea(ctx context.Context, cursor *Object, limit int64) error {
	area, err := cursor.QueryInterface(ctx, xUsedAreaCursor)
	if err != nil {
		return err
	}
	defer func() { _ = area.Release() }()

	if _, _, callErr := area.Call(ctx, gotoStartOfUsedArea, false); callErr != nil {
		return callErr
	}

	if _, _, callErr := area.Call(ctx, gotoEndOfUsedArea, true); callErr != nil {
		return callErr
	}

	address, err := cursor.QueryInterface(ctx, xRangeAddressable)
	if err != nil {
		return err
	}

	defer func() { _ = address.Release() }()

	raw, _, err := address.Call(ctx, getRangeAddress)
	if err != nil {
		return err
	}

	bounds, ok := raw.(*unotype.Struct)
	if !ok || bounds.Type != rangeAddress || len(bounds.Values) != 5 {
		return urp.MarkProtocol(errors.New("uno: unexpected cell range address"))
	}

	startCol, okStartCol := bounds.Values[1].(int32)
	startRow, okStartRow := bounds.Values[2].(int32)
	endCol, okEndCol := bounds.Values[3].(int32)

	endRow, okEndRow := bounds.Values[4].(int32)
	if !okStartCol || !okStartRow || !okEndCol || !okEndRow || startCol < 0 || startRow < 0 || endCol < startCol || endRow < startRow {
		return urp.MarkProtocol(errors.New("uno: invalid cell range address"))
	}

	columns := int64(endCol) - int64(startCol) + 1
	rows := int64(endRow) - int64(startRow) + 1
	// Even an empty rectangular range needs one separator between cells.
	cells := rows * columns
	if cells > maxTextItems || cells-1 > limit {
		return ErrTextLimit
	}
	return nil
}

func tableText(ctx context.Context, raw any, limit int64) (string, error) {
	rows, ok := raw.([]any)
	if !ok {
		return "", urp.MarkProtocol(errors.New("uno: unexpected spreadsheet data"))
	}

	var text strings.Builder

	for i, rawRow := range rows {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		if i != 0 {
			if int64(text.Len()) >= limit {
				return "", ErrTextLimit
			}

			text.WriteByte('\n')
		}

		row, ok := rawRow.([]any)
		if !ok {
			return "", urp.MarkProtocol(errors.New("uno: unexpected spreadsheet row"))
		}

		for j, rawCell := range row {
			if j != 0 {
				text.WriteByte('\t')
			}

			cell, ok := rawCell.(unotype.Any)
			if !ok {
				return "", urp.MarkProtocol(errors.New("uno: unexpected spreadsheet cell"))
			}

			var field string

			switch value := cell.Value.(type) {
			case nil:
			case string:
				field = value
			case float64:
				field = strconv.FormatFloat(value, 'g', -1, 64)
			default:
				return "", urp.MarkProtocol(fmt.Errorf("uno: unexpected spreadsheet cell type %T", value))
			}

			if int64(text.Len())+int64(len(field)) > limit {
				return "", ErrTextLimit
			}

			text.WriteString(field)
		}
	}
	return text.String(), nil
}

func sectionName(ctx context.Context, o *Object, prefix string, index int32) (string, error) {
	named, err := o.QueryInterface(ctx, xNamed)
	if errors.Is(err, ErrUnsupportedInterface) {
		return fmt.Sprintf("%s %d", prefix, index+1), nil
	}

	if err != nil {
		return "", err
	}

	defer func() { _ = named.Release() }()

	return callString(ctx, named, getName)
}

func textRangeString(ctx context.Context, object *Object) (string, error) {
	text, err := object.QueryInterface(ctx, xTextRange)
	if err != nil {
		return "", err
	}
	defer func() { _ = text.Release() }()

	return callString(ctx, text, getString)
}

func callString(ctx context.Context, object *Object, method *unotype.Method) (string, error) {
	raw, _, err := object.Call(ctx, method)
	if err != nil {
		return "", err
	}

	value, ok := raw.(string)
	if !ok {
		return "", urp.MarkProtocol(fmt.Errorf("uno: %s returned %T, want string", method.Name, raw))
	}
	return value, nil
}

// eachTextObject bounds total traversal, including nested group members.
// XDrawPages and XDrawPage (via XShapes) already inherit XIndexAccess.
func (e *textCollector) eachTextObject(ctx context.Context, index *Object, read func(int32, *Object) error) error {
	if index.iface != xIndexAccess && index.iface != xDrawPages && index.iface != xDrawPage && index.iface != xShapes {
		access, err := index.QueryInterface(ctx, xIndexAccess)
		if err != nil {
			return err
		}
		defer func() { _ = access.Release() }()

		index = access
	}

	total, _, err := index.Call(ctx, getCount)
	if err != nil {
		return err
	}

	n, ok := total.(int32)
	if !ok || n < 0 {
		return urp.MarkProtocol(errors.New("uno: invalid indexed object count"))
	}

	if n > e.objectsLeft {
		return ErrTextLimit
	}

	e.objectsLeft -= n

	for i := range n {
		if err := ctx.Err(); err != nil {
			return err
		}

		child, err := callTextObject(ctx, index, getByIndex, i)
		if err != nil {
			return err
		}

		err = read(i, child)
		_ = child.Release()

		if err != nil {
			return err
		}
	}
	return nil
}

func callTextObject(ctx context.Context, object *Object, method *unotype.Method, args ...any) (*Object, error) {
	raw, _, err := object.Call(ctx, method, args...)
	if err != nil {
		return nil, err
	}

	if anyValue, ok := raw.(unotype.Any); ok {
		raw = anyValue.Value
	}

	ref, ok := raw.(unotype.Interface)
	if !ok || ref.OID == "" || ref.Type == nil {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: %s returned no interface", method.Name))
	}
	return object.session.track(&Object{session: object.session, oid: ref.OID, iface: ref.Type}), nil
}

func interfaceType(name string) *unotype.Type {
	return &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star." + name}
}

func registerTextTypes(r *unotype.Registry) {
	for _, kind := range []*unotype.Type{
		xTextDocument, xText, xTextRange, xTextContent, xTextTablesSupplier, xTextTable, xCell, xSearchable, xSearchDescriptor,
		xSpreadsheetDocument, xSpreadsheets, xSpreadsheet,
		xSheetCellCursor, xUsedAreaCursor, xRangeAddressable, xRangeData, xDrawPagesSupplier,
		xDrawPages, xDrawPage, xShape, xShapes, xIndexAccess, xNamed, rangeAddress,
	} {
		r.Register(kind)
	}
}
