// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

// Special function IDs (binaryurp/source/specialfunctionids.hxx:29-37).
const (
	FuncQueryInterface uint16 = 0
	funcReserved       uint16 = 1
	FuncRelease        uint16 = 2
	FuncRequestChange  uint16 = 4
	FuncCommitChange   uint16 = 5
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
	Iface  *Type
	Method *Method
	Args   []any // in arguments, in declaration order
}

// Reply is an outgoing response to an incoming request.
type Reply struct {
	TID       string
	Method    *Method
	Exception bool
	Return    any
	OutArgs   []any
}

// Method tables for the interfaces the protocol layer itself uses. Function IDs
// follow the typelib member ordering rule (see Method).
var (
	MethodQueryInterface = &Method{
		Name:       "queryInterface",
		FunctionID: FuncQueryInterface,
		In:         []*Type{TypeType},
		Return:     TypeAny,
	}
	MethodRelease = &Method{
		Name:       "release",
		FunctionID: FuncRelease,
		Return:     TypeVoid,
		OneWay:     true,
	}
	MethodGetProperties = &Method{
		Name:       "getProperties",
		FunctionID: 3,
		Return:     TypeProtocolPropertySeq,
	}
	MethodRequestChange = &Method{
		Name:       "requestChange",
		FunctionID: FuncRequestChange,
		In:         []*Type{TypeLong},
		Return:     TypeLong,
	}
	MethodCommitChange = &Method{
		Name:       "commitChange",
		FunctionID: FuncCommitChange,
		In:         []*Type{TypeProtocolPropertySeq},
		Return:     TypeVoid,
		Exceptions: []*Type{TypeInvalidProtocolChange},
	}
)
