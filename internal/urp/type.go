// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "github.com/chaunsin/go-libreoffice-convert/internal/unotype"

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

// NewRegistry returns a registry preloaded with the built-in and UNO core types
// (unotype.NewRegistry) plus the types the URP handshake itself needs.
func NewRegistry() *unotype.Registry {
	r := unotype.NewRegistry()

	for _, t := range protocolTypes() {
		r.Register(t)
	}
	return r
}

func protocolTypes() []*unotype.Type {
	return []*unotype.Type{
		TypeProtocolProperty,
		TypeProtocolPropertySeq,
		TypeInvalidProtocolChange,
		TypeXProtocolProps,
		TypeXCurrentContext,
	}
}
