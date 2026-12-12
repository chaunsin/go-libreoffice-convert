// Copyright (c) 2026 chaunsin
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

// TextSection is one Writer body, spreadsheet, or presentation slide.
type TextSection struct {
	Name string
	Text string
}

// ErrTextLimit reports a document whose text or used area exceeds the bound.
var ErrTextLimit = errors.New("uno: document text exceeds extraction limits")

// The method IDs follow the respective offapi and udkapi IDL declarations
// at core 34554daa, including inherited XModel, XCellRange and XElementAccess
// slots for getText, createCursor and the two index-access methods.
var (
	xTextDocument        = interfaceType("text.XTextDocument")
	xText                = interfaceType("text.XText")
	xTextRange           = interfaceType("text.XTextRange")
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
	xIndexAccess         = interfaceType("container.XIndexAccess")
	xNamed               = interfaceType("container.XNamed")

	rangeAddress = &unotype.Type{Class: unotype.ClassStruct, Name: "com.sun.star.table.CellRangeAddress", Fields: []unotype.Field{
		{Name: "Sheet", Type: unotype.TypeShort},
		{Name: "StartColumn", Type: unotype.TypeLong},
		{Name: "StartRow", Type: unotype.TypeLong},
		{Name: "EndColumn", Type: unotype.TypeLong},
		{Name: "EndRow", Type: unotype.TypeLong},
	}}

	getText             = &unotype.Method{Name: "getText", FunctionID: 17, Return: xText}
	getString           = &unotype.Method{Name: "getString", FunctionID: 6, Return: unotype.TypeString}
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
	extract := textCollector{left: limit}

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
		return extract.sections, nil
	}
	return nil, ErrUnsupportedInterface
}

type textCollector struct {
	sections []TextSection
	left     int64
}

func (e *textCollector) append(name, text string) error {
	if n := int64(len(text)) + int64(len(name)); n > e.left {
		return ErrTextLimit
	} else {
		e.left -= n
	}

	e.sections = append(e.sections, TextSection{Name: name, Text: text})
	return nil
}

func (e *textCollector) writer(ctx context.Context, doc *Object) error {
	body, err := callTextObject(ctx, doc, getText)
	if err != nil {
		return err
	}
	defer func() { _ = body.Release() }()

	text, err := textRangeString(ctx, body)
	if err != nil {
		return err
	}
	return e.append("Body", text)
}

func (e *textCollector) calc(ctx context.Context, doc *Object) error {
	sheets, err := callTextObject(ctx, doc, getSheets)
	if err != nil {
		return err
	}
	defer func() { _ = sheets.Release() }()

	return eachTextObject(ctx, sheets, func(n int32, sheet *Object) error {
		label, err := sectionName(ctx, sheet, "Sheet", n)
		if err != nil {
			return err
		}

		result, err := sheetText(ctx, sheet, e.left)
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

	return eachTextObject(ctx, pages, func(n int32, page *Object) error {
		label, err := sectionName(ctx, page, "Slide", n)
		if err != nil {
			return err
		}

		var text strings.Builder

		err = eachTextObject(ctx, page, func(_ int32, shape *Object) error {
			content, readErr := textRangeString(ctx, shape)
			if errors.Is(readErr, ErrUnsupportedInterface) {
				return nil
			}

			if readErr != nil {
				return readErr
			}

			if int64(text.Len())+int64(len(content))+1 > e.left {
				return ErrTextLimit
			}

			text.WriteString(content)
			text.WriteByte('\n')
			return nil
		})
		if err != nil {
			return err
		}
		return e.append(label, strings.TrimSuffix(text.String(), "\n"))
	})
}

func sheetText(ctx context.Context, sheet *Object, limit int64) (string, error) {
	spreadsheet, err := sheet.QueryInterface(ctx, xSpreadsheet)
	if err != nil {
		return "", err
	}
	defer func() { _ = spreadsheet.Release() }()

	cursor, err := callTextObject(ctx, spreadsheet, createCursor)
	if err != nil {
		return "", err
	}

	defer func() { _ = cursor.Release() }()

	if areaErr := selectUsedArea(ctx, cursor); areaErr != nil {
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
	return tableText(raw, limit)
}

func selectUsedArea(ctx context.Context, cursor *Object) error {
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

	startCol, a := bounds.Values[1].(int32)
	startRow, b := bounds.Values[2].(int32)
	endCol, c := bounds.Values[3].(int32)

	endRow, d := bounds.Values[4].(int32)
	if !a || !b || !c || !d || startCol < 0 || startRow < 0 || endCol < startCol || endRow < startRow {
		return urp.MarkProtocol(errors.New("uno: invalid cell range address"))
	}

	columns := int64(endCol) - int64(startCol) + 1

	rows := int64(endRow) - int64(startRow) + 1
	if rows > 100_000/columns {
		return ErrTextLimit
	}
	return nil
}

func tableText(raw any, limit int64) (string, error) {
	rows, ok := raw.([]any)
	if !ok {
		return "", urp.MarkProtocol(errors.New("uno: unexpected spreadsheet data"))
	}

	var text strings.Builder

	for i, rawRow := range rows {
		if i != 0 {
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

func eachTextObject(ctx context.Context, container *Object, read func(int32, *Object) error) error {
	index, err := container.QueryInterface(ctx, xIndexAccess)
	if err != nil {
		return err
	}
	defer func() { _ = index.Release() }()

	total, _, err := index.Call(ctx, getCount)
	if err != nil {
		return err
	}

	n, ok := total.(int32)
	if !ok || n < 0 {
		return urp.MarkProtocol(errors.New("uno: invalid indexed object count"))
	}

	if n > 100_000 {
		return ErrTextLimit
	}

	for i := range n {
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
		xTextDocument, xText, xTextRange, xSpreadsheetDocument, xSpreadsheets, xSpreadsheet,
		xSheetCellCursor, xUsedAreaCursor, xRangeAddressable, xRangeData, xDrawPagesSupplier,
		xDrawPages, xDrawPage, xShape, xIndexAccess, xNamed, rangeAddress,
	} {
		r.Register(kind)
	}
}
