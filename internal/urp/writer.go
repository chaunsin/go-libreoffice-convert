// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// writer encodes outgoing messages and tracks the last type/OID/TID so they can
// be omitted from subsequent headers (binaryurp/source/writer.cxx).
type writer struct {
	enc              *encoder
	lastType         string
	lastOID          string
	lastTID          string
	currentContextOn bool
}

func newWriter() *writer { return &writer{enc: newEncoder()} }

// writeRequest encodes one request as a transaction: encoding advances the
// writer caches, but a failed message must leave them untouched because the
// peer never sees it and resolves cache indices positionally.
func (w *writer) writeRequest(r *Request) error {
	w.enc.buf = w.enc.buf[:0]
	w.enc.beginTx()

	if err := w.encodeRequest(r); err != nil {
		w.enc.rollback()
		return MarkProtocol(err)
	}

	if len(w.enc.buf) > maxBlockSize {
		w.enc.rollback()
		return MarkProtocol(fmt.Errorf("urp: message size %d exceeds %d", len(w.enc.buf), maxBlockSize))
	}

	w.enc.commit()
	w.lastType = r.Iface.Name
	w.lastOID = r.OID
	w.lastTID = r.TID
	return nil
}

func (w *writer) encodeRequest(r *Request) error {
	if r == nil || r.Method == nil || r.Iface == nil {
		return errors.New("urp: request without interface or method")
	}

	if r.OID == "" {
		return errors.New("urp: request without OID")
	}

	if r.TID == "" {
		return errors.New("urp: request without TID")
	}

	if len(r.Args) != len(r.Method.In) {
		return fmt.Errorf("urp: %s expects %d in arguments, got %d", r.Method.Name, len(r.Method.In), len(r.Args))
	}

	fid := r.Method.FunctionID
	// writer.cxx:235 — oneway methods must still be answered, except release.
	forceSync := r.Method.OneWay && fid != unotype.FuncRelease
	newType := r.Iface.Name != w.lastType
	newOID := r.OID != w.lastOID
	newTID := r.TID != w.lastTID

	switch {
	case newType || newOID || newTID || forceSync || fid > 0x3FFF:
		flags := flagLongHeader | flagRequest
		if newType {
			flags |= flagNewType
		}

		if newOID {
			flags |= flagNewOID
		}

		if newTID {
			flags |= flagNewTID
		}

		if fid > 0xFF {
			flags |= flagFunctionID16
		}

		if forceSync {
			flags |= flagMoreFlags
		}

		w.enc.write8(flags)

		if forceSync {
			w.enc.write8(flagMustReply | flagSynchronous)
		}

		if fid <= 0xFF {
			w.enc.write8(uint8(fid))
		} else {
			w.enc.write16(fid)
		}

		if newType {
			if err := w.enc.writeType(r.Iface); err != nil {
				return err
			}
		}

		if newOID {
			if err := w.enc.writeOid(r.OID); err != nil {
				return err
			}
		}

		if newTID {
			if err := w.enc.writeTid(r.TID); err != nil {
				return err
			}
		}
	case fid <= 0x3F:
		w.enc.write8(uint8(fid))
	default:
		w.enc.write8(flagRequest | uint8(fid>>8))
		w.enc.write8(uint8(fid & 0xFF))
	}

	if w.currentContextOn && r.OID != ProtocolPropertiesOID && fid != unotype.FuncRelease {
		// The Go side exports no UNO service object, so the current context is
		// always null (bridge.cxx:287-300 with an empty UnoInterfaceReference).
		if err := w.enc.writeValue(TypeXCurrentContext, unotype.Interface{}); err != nil {
			return err
		}
	}

	for i, t := range r.Method.In {
		if err := w.enc.writeValue(t, r.Args[i]); err != nil {
			return err
		}
	}
	return nil
}

// writeReply encodes one reply as a transaction, for the same reason as
// writeRequest.
func (w *writer) writeReply(r *Reply) error {
	w.enc.buf = w.enc.buf[:0]
	w.enc.beginTx()

	if err := w.encodeReply(r); err != nil {
		w.enc.rollback()
		return MarkProtocol(err)
	}

	if len(w.enc.buf) > maxBlockSize {
		w.enc.rollback()
		return MarkProtocol(fmt.Errorf("urp: message size %d exceeds %d", len(w.enc.buf), maxBlockSize))
	}

	w.enc.commit()
	w.lastTID = r.TID
	return nil
}

func (w *writer) encodeReply(r *Reply) error {
	if r == nil {
		return errors.New("urp: nil reply")
	}

	if r.TID == "" {
		return errors.New("urp: reply without TID")
	}

	newTID := r.TID != w.lastTID

	flags := flagLongHeader
	if r.Exception {
		flags |= flagException
	}

	if newTID {
		flags |= flagNewTID
	}

	w.enc.write8(flags)

	if newTID {
		if err := w.enc.writeTid(r.TID); err != nil {
			return err
		}
	}

	if r.Exception {
		if err := w.enc.writeValue(unotype.TypeAny, r.Return); err != nil {
			return err
		}
	} else {
		if r.Method == nil {
			return errors.New("urp: reply without method")
		}

		if err := w.enc.writeValue(r.Method.Return, r.Return); err != nil {
			return err
		}

		if len(r.OutArgs) != len(r.Method.Out) {
			return fmt.Errorf("urp: %s expects %d out arguments, got %d", r.Method.Name, len(r.Method.Out), len(r.OutArgs))
		}

		for i, t := range r.Method.Out {
			if err := w.enc.writeValue(t, r.OutArgs[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// frameHeaderSize is the URP block header prepended by frame (writer.cxx:409).
const frameHeaderSize = 8

// maxPooledFrameCap caps recycled frame buffers so a single large message
// never pins an oversized slice in sync.Pool indefinitely.
const maxPooledFrameCap = 64 << 10

// frameBuf is one framed outgoing message. It is held behind a pointer so the
// pool stores a pointer-like value and recycling costs no interface boxing.
type frameBuf struct {
	data []byte
}

// frameBufPool recycles framed message buffers. Each frame is queued, written
// once by writeLoop, then has no owner; returning it here reuses the buffer
// instead of reallocating it per message. sync.Pool is safe for concurrent use
// and may drop entries at GC, so reuse is an optimization, never a correctness
// requirement.
var frameBufPool = sync.Pool{
	New: func() any { return &frameBuf{data: make([]byte, 0, 256)} },
}

// frame wraps a message body in the 8-byte block header: big-endian body size
// followed by message count (writer.cxx:409-416). The returned buffer is owned
// by the caller and must be released with b.release() after its bytes are
// written; it must not be retained past that point.
func frame(body []byte) (*frameBuf, error) {
	if len(body) > maxBlockSize {
		return nil, MarkProtocol(fmt.Errorf("urp: message size %d exceeds %d", len(body), maxBlockSize))
	}

	b, ok := frameBufPool.Get().(*frameBuf)
	if !ok {
		// Defensive only: this pool is populated exclusively by this file.
		b = &frameBuf{data: make([]byte, 0, 256)}
	}

	need := frameHeaderSize + len(body)
	if cap(b.data) < need {
		b.data = make([]byte, need)
	} else {
		b.data = b.data[:need]
	}

	binary.BigEndian.PutUint32(b.data[0:4], uint32(len(body)))
	binary.BigEndian.PutUint32(b.data[4:8], 1)
	copy(b.data[frameHeaderSize:], body)
	return b, nil
}

// release returns a framed buffer to the pool. It is nil-safe and must be
// called exactly once for every frame() result after its bytes are consumed.
func (b *frameBuf) release() {
	if b == nil || cap(b.data) > maxPooledFrameCap {
		return
	}

	frameBufPool.Put(b)
}
