// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// incomingRequest is a call received from the peer.
type incomingRequest struct {
	TID              string
	OID              string
	Iface            *unotype.Type
	Method           *unotype.Method // resolved from (Iface, FunctionID) during arg decode
	FunctionID       uint16
	ForceSynchronous bool
	Args             []any
}

// incomingReply is a response to one of our outgoing requests.
type incomingReply struct {
	TID       string
	Exception bool
	Return    any
	OutArgs   []any
}

// reader decodes incoming messages and tracks the last type/OID/TID
// (binaryurp/source/reader.cxx). Its caches span blocks, so one reader serves
// the whole connection.
type reader struct {
	reg      *unotype.Registry
	state    *readerState
	dec      *decoder
	lastType *unotype.Type
	lastOID  string
	lastTID  string
}

func newReader(reg *unotype.Registry) *reader {
	return &reader{reg: reg, state: &readerState{}}
}

// startBlock points the reader at the next block body.
func (r *reader) startBlock(buf []byte) {
	r.dec = newDecoder(buf, r.reg, r.state)
}

// readMessage decodes one message. pending maps thread IDs to the requests we
// are still waiting for; a reply consumes its entry.
func (r *reader) readMessage(pending map[string]*Request, currentContextOn bool) (any, error) {
	flags, err := r.dec.read8()
	if err != nil {
		return nil, MarkProtocol(err)
	}

	var msg any
	if flags&flagLongHeader != 0 && flags&flagRequest == 0 {
		msg, err = r.readReply(flags, pending)
	} else {
		msg, err = r.readRequest(flags, currentContextOn)
	}

	if err != nil {
		// All failures in this path decode an in-memory block, so they are
		// wire-contract violations (bad flags, cache indices, unknown types,
		// malformed requests/replies), never connection I/O errors. Marking here
		// keeps the original error text and cause chain intact.
		return nil, MarkProtocol(err)
	}
	return msg, nil
}

func (r *reader) readRequest(flags uint8, currentContextOn bool) (*incomingRequest, error) {
	req := &incomingRequest{}

	var newType, newOID, newTID bool
	if flags&flagLongHeader != 0 {
		newType = flags&flagNewType != 0
		newOID = flags&flagNewOID != 0

		newTID = flags&flagNewTID != 0
		if flags&flagMoreFlags != 0 {
			flags2, err := r.dec.read8()
			if err != nil {
				return nil, err
			}

			req.ForceSynchronous = flags2&flagMustReply != 0
			if (flags2&flagSynchronous != 0) != req.ForceSynchronous {
				return nil, errors.New("urp: request with MUSTREPLY != SYNCHRONOUS")
			}
		}

		if flags&flagFunctionID16 != 0 {
			fid, err := r.dec.read16()
			if err != nil {
				return nil, err
			}

			req.FunctionID = fid
		} else {
			fid, err := r.dec.read8()
			if err != nil {
				return nil, err
			}

			req.FunctionID = uint16(fid)
		}
	} else {
		if flags&flagRequest != 0 {
			lo, err := r.dec.read8()
			if err != nil {
				return nil, err
			}

			req.FunctionID = uint16(flags&0x3F)<<8 | uint16(lo)
		} else {
			req.FunctionID = uint16(flags & 0x3F)
		}
	}

	if newType {
		t, err := r.dec.readType()
		if err != nil {
			return nil, err
		}

		r.lastType = t
	}

	if r.lastType == nil {
		return nil, errors.New("urp: request without a preceding interface type")
	}

	req.Iface = r.lastType
	if req.Iface.Class != unotype.ClassInterface {
		return nil, fmt.Errorf("urp: request interface type %s is not an interface", req.Iface.Name)
	}

	if newOID {
		oid, err := r.dec.readOid()
		if err != nil {
			return nil, err
		}

		if oid == "" {
			return nil, errors.New("urp: empty OID in request")
		}

		r.lastOID = oid
	}

	if r.lastOID == "" {
		return nil, errors.New("urp: request without a preceding OID")
	}

	req.OID = r.lastOID

	tid, err := r.readTID(newTID)
	if err != nil {
		return nil, err
	}

	req.TID = tid

	if currentContextOn && req.OID != ProtocolPropertiesOID && req.FunctionID != unotype.FuncRelease {
		if _, err = r.dec.readValue(TypeXCurrentContext); err != nil {
			return nil, err
		}
	}

	args, err := r.readRequestArgs(req)
	if err != nil {
		return nil, err
	}

	req.Args = args
	return req, nil
}

// readRequestArgs decodes the in arguments of an incoming request by looking
// up its (interface, FunctionID) in the method registry. This replaces the
// original three-case special-casing: a client-exported UNO object can receive
// arbitrary registered methods, and an unregistered method is a protocol error
// rather than a guess about an argument layout (PRD H8 / SPEC M6a W2).
//
// The protocol-property OID keeps its own dispatch because those function IDs
// are shared across interfaces. XInterface's special functions
// (queryInterface/release) are special-cased by FunctionID instead: they may
// arrive on any interface and need no registry entry.
func (r *reader) readRequestArgs(req *incomingRequest) ([]any, error) {
	if req.FunctionID == funcReserved {
		return nil, errors.New("urp: reserved function ID 1 received")
	}

	var m *unotype.Method

	switch req.FunctionID {
	case unotype.FuncQueryInterface:
		// XInterface special functions are global by FunctionID
		// (specialfunctionids.hxx) and may arrive on any interface, not just
		// com.sun.star.uno.XInterface.
		m = unotype.MethodQueryInterface
	case unotype.FuncRelease:
		m = unotype.MethodRelease
	default:
		if req.OID == ProtocolPropertiesOID && req.Iface.Name == TypeXProtocolProps.Name {
			switch req.FunctionID {
			case FuncRequestChange:
				m = MethodRequestChange
			case FuncCommitChange:
				m = MethodCommitChange
			default:
				return nil, fmt.Errorf("urp: unknown protocol property function ID %d", req.FunctionID)
			}
		} else {
			var ok bool

			m, ok = r.reg.LookupMethod(req.Iface.Name, req.FunctionID)
			if !ok {
				return nil, fmt.Errorf(
					"urp: no method registered for %s function ID %d on OID %q",
					req.Iface.Name, req.FunctionID, req.OID,
				)
			}
		}
	}

	req.Method = m

	args := make([]any, 0, len(m.In))
	for _, t := range m.In {
		v, err := r.dec.readValue(t)
		if err != nil {
			return nil, err
		}

		args = append(args, v)
	}
	return args, nil
}

func (r *reader) readReply(flags uint8, pending map[string]*Request) (*incomingReply, error) {
	tid, err := r.readTID(flags&flagNewTID != 0)
	if err != nil {
		return nil, err
	}

	req, ok := pending[tid]
	if !ok {
		return nil, fmt.Errorf("urp: reply for unknown thread ID %q", tid)
	}

	delete(pending, tid)

	reply := &incomingReply{TID: tid, Exception: flags&flagException != 0}
	if reply.Exception {
		v, excErr := r.dec.readValue(unotype.TypeAny)
		if excErr != nil {
			return nil, excErr
		}

		reply.Return = v
		return reply, nil
	}

	if req.Method == nil {
		return nil, fmt.Errorf("urp: pending request for %q has no method", tid)
	}

	ret, err := r.dec.readValue(req.Method.Return)
	if err != nil {
		return nil, err
	}

	reply.Return = ret
	reply.OutArgs = make([]any, 0, len(req.Method.Out))

	for _, t := range req.Method.Out {
		v, err := r.dec.readValue(t)
		if err != nil {
			return nil, err
		}

		reply.OutArgs = append(reply.OutArgs, v)
	}
	return reply, nil
}

func (r *reader) readTID(newTID bool) (string, error) {
	if newTID {
		tid, err := r.dec.readTid()
		if err != nil {
			return "", err
		}

		r.lastTID = tid
		return tid, nil
	}

	if r.lastTID == "" {
		return "", errors.New("urp: message without a preceding TID")
	}
	return r.lastTID, nil
}
