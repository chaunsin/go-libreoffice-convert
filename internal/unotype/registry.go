// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package unotype

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// Bounds for wire-driven type resolution. The peer controls the names passed
// to Lookup, so derivation must stay bounded in depth, input size and registry
// growth; Register is only called with trusted local types and stays uncapped.
const (
	// maxSequenceDepth bounds derivation because conversion-path UNO types nest
	// at most two or three levels (e.g. sequence<sequence<PropertyValue>>);
	// 8 leaves ample headroom while one hostile name derives only a handful of
	// entries.
	maxSequenceDepth = 8
	// maxTypeNameLen rejects hostile padding: canonical UNO names are
	// dot-separated identifiers a few hundred bytes long at most.
	maxTypeNameLen = 4096
	// maxRegistryEntries caps wire-driven growth; the SDK itself registers well
	// under 100 types.
	maxRegistryEntries = 4096
)

// Registry resolves UNO type names to descriptions. Decoding a compound type
// requires its description; unknown names are an error rather than a guess
// (PRD H8: never invent fields the runtime has not confirmed).
type Registry struct {
	types   map[string]*Type
	methods map[methodKey]*Method
}

// methodKey identifies an incoming method by its interface and FunctionID.
// FunctionIDs are only unique within one interface (they follow IDL member
// order from XInterface), so the interface name is part of the key.
type methodKey struct {
	iface      string
	functionID uint16
}

// NewRegistry returns a registry preloaded with the built-in types and the UNO
// core types (XInterface, Exception, RuntimeException). Protocol-specific types
// are layered on top by the protocol package (urp.NewRegistry).
//
// Incoming-call decoding resolves business methods through this table.
// XInterface special functions (queryInterface/release) are handled by
// FunctionID on the wire (urp.readRequestArgs), so they need no entry here.
// Registration must finish before the registry is handed to a connection
// (urp.NewConn): the read loop's Lookup is lock-free.
func NewRegistry() *Registry {
	r := &Registry{
		types:   make(map[string]*Type),
		methods: make(map[methodKey]*Method),
	}
	maps.Copy(r.types, simpleTypesByName)

	for _, t := range []*Type{TypeXInterface, TypeException, TypeRuntimeException} {
		r.Register(t)
	}
	return r
}

// RegisterMethod adds a method description for one interface. Like Register,
// it is safe only before the Registry is handed to a connection (urp.NewConn):
// Lookup is called from the read loop without a lock and must not race with
// registration.
func (r *Registry) RegisterMethod(iface *Type, m *Method) {
	if r == nil || iface == nil || m == nil || iface.Name == "" {
		return
	}

	r.methods[methodKey{iface: iface.Name, functionID: m.FunctionID}] = m
}

// LookupMethod resolves the method of an incoming call. It returns ok=false
// for unknown methods so the caller can reject the call instead of guessing
// an argument layout (PRD H8: never invent fields the runtime has not
// confirmed).
func (r *Registry) LookupMethod(ifaceName string, functionID uint16) (*Method, bool) {
	if r == nil {
		return nil, false
	}

	m, ok := r.methods[methodKey{iface: ifaceName, functionID: functionID}]
	return m, ok
}

// Register adds t and, recursively, its base, component and member types.
func (r *Registry) Register(t *Type) {
	if r == nil || t == nil || t.Name == "" {
		return
	}

	if _, ok := r.types[t.Name]; ok {
		return
	}

	r.types[t.Name] = t
	r.Register(t.Base)
	r.Register(t.Elem)

	for _, f := range t.Fields {
		r.Register(f.Type)
	}
}

// Lookup resolves a canonical UNO type name. Sequence names are derived from
// their component type; every other name must have been registered.
//
// Lookup is safe for concurrent use only if all queried types (including derived
// sequences) have already been registered, or when called from a single
// goroutine (such as the connection's read loop). It mutates the internal
// types map when deriving sequence types, so concurrent Lookup calls that
// derive unregistered sequence types are not safe without external synchronization.
func (r *Registry) Lookup(name string) (*Type, error) {
	if r == nil {
		return nil, errors.New("unotype: nil registry")
	}

	if len(name) > maxTypeNameLen {
		return nil, fmt.Errorf("unotype: type name of %d bytes exceeds limit %d", len(name), maxTypeNameLen)
	}

	if t, ok := r.types[name]; ok {
		return t, nil
	}

	if !strings.HasPrefix(name, "[]") {
		return nil, fmt.Errorf("unotype: unknown type %q", name)
	}

	// Strip "[]" prefixes iteratively: recursion would let a hostile name
	// overflow the stack, and deriving each level on the way back up copies
	// the growing name quadratically.
	elemName := name
	depth := 0

	var elem *Type

	for {
		elemName = elemName[2:]
		depth++

		if depth > maxSequenceDepth {
			return nil, fmt.Errorf("unotype: sequence nesting in %q exceeds %d levels", name, maxSequenceDepth)
		}

		if t, ok := r.types[elemName]; ok {
			elem = t
			break
		}

		if !strings.HasPrefix(elemName, "[]") {
			return nil, fmt.Errorf("unotype: unknown type %q", elemName)
		}
	}

	if len(r.types)+depth > maxRegistryEntries {
		return nil, fmt.Errorf("unotype: type registry is full (%d entries)", maxRegistryEntries)
	}

	t := elem
	for range depth {
		// unmarshal.cxx:170-191 rejects sequences of void or exception.
		if t.Class == ClassVoid || t.Class == ClassException {
			return nil, fmt.Errorf("unotype: sequence of %s is not allowed", t.Name)
		}

		t = SequenceOf(t)
		r.types[t.Name] = t
	}
	return t, nil
}
