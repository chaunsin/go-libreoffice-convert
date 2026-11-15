// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"errors"
	"fmt"
)

// incomingRequest is a call received from the peer.
type incomingRequest struct {
	TID              string
	OID              string
	Iface            *Type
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
	reg      *Registry
	state    *readerState
	dec      *decoder
	lastType *Type
	lastOID  string
	lastTID  string
}

func newReader(reg *Registry) *reader {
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
		return nil, err
	}

	if flags&flagLongHeader != 0 {
		if flags&flagRequest == 0 {
			return r.readReply(flags, pending)
		}
		return r.readRequest(flags, currentContextOn)
	}
	return r.readRequest(flags, currentContextOn)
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
	if req.Iface.Class != ClassInterface {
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

	if currentContextOn && req.OID != ProtocolPropertiesOID && req.FunctionID != FuncRelease {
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

// readRequestArgs decodes the in arguments of an incoming request.
//
// The Go client exports no UNO service object, so the only requests it can
// legitimately receive are the protocol property negotiation and the XInterface
// special functions. Anything else is a protocol error rather than a guess
// about an interface we have no description for.
func (r *reader) readRequestArgs(req *incomingRequest) ([]any, error) {
	var types []*Type

	switch {
	case req.OID == ProtocolPropertiesOID && req.Iface.Name == TypeXProtocolProps.Name:
		switch req.FunctionID {
		case FuncRequestChange:
			types = MethodRequestChange.In
		case FuncCommitChange:
			types = MethodCommitChange.In
		default:
			return nil, fmt.Errorf("urp: unknown protocol property function ID %d", req.FunctionID)
		}
	case req.FunctionID == FuncQueryInterface:
		types = MethodQueryInterface.In
	case req.FunctionID == FuncRelease:
		types = nil
	case req.FunctionID == funcReserved:
		return nil, errors.New("urp: reserved function ID 1 received")
	default:
		return nil, fmt.Errorf("urp: unexpected incoming call %s on OID %q (function ID %d)", req.Iface.Name, req.OID, req.FunctionID)
	}

	args := make([]any, 0, len(types))
	for _, t := range types {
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
		v, excErr := r.dec.readValue(TypeAny)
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
