// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "github.com/chaunsin/go-libreoffice-convert/internal/unotype"

// Protocol property negotiation constants (bridge.cxx:179-187, 947-953).
const (
	ProtocolPropertiesOID  = "UrpProtocolProperties"
	ProtocolPropertiesTID  = ".UrpProtocolPropertiesTid"
	CurrentContextProperty = "CurrentContext"
)

// Types used by the URP protocol property negotiation itself, so a bridge can
// handshake before any application type is registered. The UNO core types
// (XInterface, Exception, RuntimeException) are preloaded by unotype.NewRegistry.
var (
	TypeXCurrentContext = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.uno.XCurrentContext"}
	TypeXProtocolProps  = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.bridge.XProtocolProperties"}

	TypeProtocolProperty = &unotype.Type{
		Class: unotype.ClassStruct,
		Name:  "com.sun.star.bridge.ProtocolProperty",
		Fields: []unotype.Field{
			{Name: "Name", Type: unotype.TypeString},
			{Name: "Value", Type: unotype.TypeAny},
		},
	}
	TypeProtocolPropertySeq   = unotype.SequenceOf(TypeProtocolProperty)
	TypeInvalidProtocolChange = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.bridge.InvalidProtocolChangeException",
		Base:  unotype.TypeException,
		Fields: []unotype.Field{
			{Name: "invalidProperty", Type: TypeProtocolProperty},
			{Name: "reason", Type: unotype.TypeLong},
		},
	}
)

// Method tables for XProtocolProperties. Function IDs follow the typelib member
// ordering rule (see unotype.Method). The XInterface methods
// queryInterface/release live in unotype.
var (
	MethodGetProperties = &unotype.Method{
		Name:       "getProperties",
		FunctionID: 3,
		Return:     TypeProtocolPropertySeq,
	}
	MethodRequestChange = &unotype.Method{
		Name:       "requestChange",
		FunctionID: FuncRequestChange,
		In:         []*unotype.Type{unotype.TypeLong},
		Return:     unotype.TypeLong,
	}
	MethodCommitChange = &unotype.Method{
		Name:       "commitChange",
		FunctionID: FuncCommitChange,
		In:         []*unotype.Type{TypeProtocolPropertySeq},
		Return:     unotype.TypeVoid,
		Exceptions: []*unotype.Type{TypeInvalidProtocolChange},
	}
)

// NewRegistry returns a registry preloaded with the built-in and UNO core types
// (unotype.NewRegistry) plus the types the URP handshake itself needs.
func NewRegistry() *unotype.Registry {
	r := unotype.NewRegistry()

	for _, t := range protocolTypes {
		r.Register(t)
	}
	return r
}

var protocolTypes = []*unotype.Type{
	TypeProtocolProperty,
	TypeProtocolPropertySeq,
	TypeInvalidProtocolChange,
	TypeXProtocolProps,
	TypeXCurrentContext,
}
