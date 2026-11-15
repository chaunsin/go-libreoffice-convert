// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package urp implements the UNO Remote Protocol (URP) wire format and session
// used to talk to a running LibreOffice instance.
//
// Every encoding rule in this package is derived from the official LibreOffice
// source at references/libreoffice/core, commit
// 34554daa75201720d66f503661ab6a6ea558eb73:
//
//	binaryurp/source/marshal.cxx      value and type encoding
//	binaryurp/source/unmarshal.cxx    value and type decoding
//	binaryurp/source/writer.cxx       request/reply headers, block framing
//	binaryurp/source/reader.cxx       header parsing, message boundaries
//	binaryurp/source/cache.hxx        type/OID/TID cache semantics
//	binaryurp/source/bridge.cxx       protocol property negotiation
//
// The package contains no document conversion logic.
package urp

// TypeClass identifies a UNO type class.
//
// Values are fixed by include/typelib/typeclass.h.
type TypeClass uint8

const (
	ClassVoid            TypeClass = 0
	ClassChar            TypeClass = 1
	ClassBoolean         TypeClass = 2
	ClassByte            TypeClass = 3
	ClassShort           TypeClass = 4
	ClassUnsignedShort   TypeClass = 5
	ClassLong            TypeClass = 6
	ClassUnsignedLong    TypeClass = 7
	ClassHyper           TypeClass = 8
	ClassUnsignedHyper   TypeClass = 9
	ClassFloat           TypeClass = 10
	ClassDouble          TypeClass = 11
	ClassString          TypeClass = 12
	ClassType            TypeClass = 13
	ClassAny             TypeClass = 14
	ClassEnum            TypeClass = 15
	ClassTypedef         TypeClass = 16
	ClassStruct          TypeClass = 17
	ClassUnion           TypeClass = 18
	ClassException       TypeClass = 19
	ClassSequence        TypeClass = 20
	ClassArray           TypeClass = 21
	ClassInterface       TypeClass = 22
	ClassService         TypeClass = 23
	ClassModule          TypeClass = 24
	ClassInterfaceMethod TypeClass = 25
	ClassInterfaceAttr   TypeClass = 26
)

func (c TypeClass) String() string {
	switch c {
	case ClassVoid:
		return "void"
	case ClassChar:
		return "char"
	case ClassBoolean:
		return "boolean"
	case ClassByte:
		return "byte"
	case ClassShort:
		return "short"
	case ClassUnsignedShort:
		return "unsigned short"
	case ClassLong:
		return "long"
	case ClassUnsignedLong:
		return "unsigned long"
	case ClassHyper:
		return "hyper"
	case ClassUnsignedHyper:
		return "unsigned hyper"
	case ClassFloat:
		return "float"
	case ClassDouble:
		return "double"
	case ClassString:
		return "string"
	case ClassType:
		return "type"
	case ClassAny:
		return "any"
	case ClassEnum:
		return "enum"
	case ClassStruct:
		return "struct"
	case ClassException:
		return "exception"
	case ClassSequence:
		return "sequence"
	case ClassInterface:
		return "interface"
	default:
		return "unknown"
	}
}

// simple reports whether the type class is encoded as a bare class byte with no
// cache index (marshal.cxx:132, unmarshal.cxx:128-148).
func (c TypeClass) simple() bool { return c <= ClassAny }

// Built-in types. Names match cppu/source/typelib/static_types.cxx:121-124.
var (
	TypeVoid          = &Type{Class: ClassVoid, Name: "void"}
	TypeChar          = &Type{Class: ClassChar, Name: "char"}
	TypeBoolean       = &Type{Class: ClassBoolean, Name: "boolean"}
	TypeByte          = &Type{Class: ClassByte, Name: "byte"}
	TypeShort         = &Type{Class: ClassShort, Name: "short"}
	TypeUnsignedShort = &Type{Class: ClassUnsignedShort, Name: "unsigned short"}
	TypeLong          = &Type{Class: ClassLong, Name: "long"}
	TypeUnsignedLong  = &Type{Class: ClassUnsignedLong, Name: "unsigned long"}
	TypeHyper         = &Type{Class: ClassHyper, Name: "hyper"}
	TypeUnsignedHyper = &Type{Class: ClassUnsignedHyper, Name: "unsigned hyper"}
	TypeFloat         = &Type{Class: ClassFloat, Name: "float"}
	TypeDouble        = &Type{Class: ClassDouble, Name: "double"}
	TypeString        = &Type{Class: ClassString, Name: "string"}
	TypeType          = &Type{Class: ClassType, Name: "type"}
	TypeAny           = &Type{Class: ClassAny, Name: "any"}
)

var simpleTypes = map[TypeClass]*Type{ //nolint:exhaustive // only simple classes have a built-in wire type
	ClassVoid:          TypeVoid,
	ClassChar:          TypeChar,
	ClassBoolean:       TypeBoolean,
	ClassByte:          TypeByte,
	ClassShort:         TypeShort,
	ClassUnsignedShort: TypeUnsignedShort,
	ClassLong:          TypeLong,
	ClassUnsignedLong:  TypeUnsignedLong,
	ClassHyper:         TypeHyper,
	ClassUnsignedHyper: TypeUnsignedHyper,
	ClassFloat:         TypeFloat,
	ClassDouble:        TypeDouble,
	ClassString:        TypeString,
	ClassType:          TypeType,
	ClassAny:           TypeAny,
}

var simpleTypesByName = map[string]*Type{
	"void":           TypeVoid,
	"char":           TypeChar,
	"boolean":        TypeBoolean,
	"byte":           TypeByte,
	"short":          TypeShort,
	"unsigned short": TypeUnsignedShort,
	"long":           TypeLong,
	"unsigned long":  TypeUnsignedLong,
	"hyper":          TypeHyper,
	"unsigned hyper": TypeUnsignedHyper,
	"float":          TypeFloat,
	"double":         TypeDouble,
	"string":         TypeString,
	"type":           TypeType,
	"any":            TypeAny,
}
