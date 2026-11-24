// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "github.com/chaunsin/go-libreoffice-convert/internal/unotype"

// Special function IDs (binaryurp/source/specialfunctionids.hxx:29-37).
// queryInterface (0) and release (2) are XInterface member slots defined in
// unotype (unotype.FuncQueryInterface / unotype.FuncRelease); the IDs here are
// the protocol's own special cases.
const (
	funcReserved      uint16 = 1
	FuncRequestChange uint16 = 4
	FuncCommitChange  uint16 = 5
)

// Header flag bits (writer.cxx:254-285 and reader.cxx:133-168).
const (
	flagLongHeader   uint8 = 0x80
	flagRequest      uint8 = 0x40
	flagNewType      uint8 = 0x20
	flagNewOID       uint8 = 0x10
	flagNewTID       uint8 = 0x08
	flagFunctionID16 uint8 = 0x04
	flagMoreFlags    uint8 = 0x01

	flagException uint8 = 0x20 // reply header only

	flagMustReply   uint8 = 0x80 // second request header byte
	flagSynchronous uint8 = 0x40
)

// Protocol property negotiation constants (bridge.cxx:179-187, 947-953).
const (
	ProtocolPropertiesOID  = "UrpProtocolProperties"
	ProtocolPropertiesTID  = ".UrpProtocolPropertiesTid"
	CurrentContextProperty = "CurrentContext"
)

// Request is an outgoing UNO method call.
type Request struct {
	TID    string
	OID    string
	Iface  *unotype.Type
	Method *unotype.Method
	Args   []any // in arguments, in declaration order
}

// Reply is an outgoing response to an incoming request.
type Reply struct {
	TID       string
	Method    *unotype.Method
	Exception bool
	Return    any
	OutArgs   []any
}

// Method tables for the interfaces the protocol layer itself uses. Function IDs
// follow the typelib member ordering rule (see unotype.Method). The XInterface
// methods queryInterface/release live in unotype.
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
