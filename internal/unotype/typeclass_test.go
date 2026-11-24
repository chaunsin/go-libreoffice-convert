// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package unotype

import "testing"

func TestTypeClassString(t *testing.T) {
	cases := map[TypeClass]string{
		ClassVoid:          "void",
		ClassChar:          "char",
		ClassBoolean:       "boolean",
		ClassByte:          "byte",
		ClassShort:         "short",
		ClassUnsignedShort: "unsigned short",
		ClassLong:          "long",
		ClassUnsignedLong:  "unsigned long",
		ClassHyper:         "hyper",
		ClassUnsignedHyper: "unsigned hyper",
		ClassFloat:         "float",
		ClassDouble:        "double",
		ClassString:        "string",
		ClassType:          "type",
		ClassAny:           "any",
		ClassEnum:          "enum",
		ClassStruct:        "struct",
		ClassException:     "exception",
		ClassSequence:      "sequence",
		ClassInterface:     "interface",
		// Classes with no String() case report unknown.
		ClassTypedef:         "unknown",
		ClassUnion:           "unknown",
		ClassArray:           "unknown",
		ClassService:         "unknown",
		ClassModule:          "unknown",
		ClassInterfaceMethod: "unknown",
		ClassInterfaceAttr:   "unknown",
		TypeClass(99):        "unknown",
	}
	for class, want := range cases {
		if got := class.String(); got != want {
			t.Fatalf("TypeClass(%d).String() = %q, want %q", class, got, want)
		}
	}
}

func TestSimpleType(t *testing.T) {
	for class := ClassVoid; class <= ClassAny; class++ {
		got := SimpleType(class)
		if got == nil || got.Class != class || got.Name != class.String() {
			t.Fatalf("SimpleType(%d) = %v, want the built-in %s type", class, got, class)
		}

		if gotMethod := class.Type(); gotMethod != got {
			t.Fatalf("class.Type() = %v, want %v", gotMethod, got)
		}
	}

	for _, class := range []TypeClass{ClassEnum, ClassStruct, ClassException, ClassSequence, ClassInterface, TypeClass(99)} {
		if got := SimpleType(class); got != nil {
			t.Fatalf("SimpleType(%d) = %v, want nil", class, got)
		}

		if gotMethod := class.Type(); gotMethod != nil {
			t.Fatalf("class.Type() = %v, want nil", gotMethod)
		}
	}
}
