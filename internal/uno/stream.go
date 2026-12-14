// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"bytes"
	"errors"
	"math"
	"sync"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

//go:generate go run ./idlgen

var xStream = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.io.XStream"}

// InputStream serves bounded, seekable input from immutable bytes.
type InputStream struct {
	data     []byte
	position int64
	closed   bool
}

// NewInputStream takes read-only ownership of data until the object is unexported.
func NewInputStream(data []byte) *InputStream { return &InputStream{data: data} }

func (*InputStream) SupportsInterface(t *unotype.Type) bool {
	return t != nil && (t.Name == XInputStream.Name || t.Name == XSeekable.Name || t.Name == unotype.TypeXInterface.Name)
}

// Handle runs on the bridge's single callback dispatcher.
func (s *InputStream) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	limit := int64(len(s.data))
	if call.Method == closeInputXInputStream {
		s.closed = true
		return &urp.Reply{}, nil
	}

	if s.closed {
		return streamException("input stream is closed"), nil
	}

	switch call.Method {
	case readBytesXInputStream, readSomeBytesXInputStream:
		requested, ok := streamArg[int32](call)

		count := int64(requested)
		if !ok || count < 0 || count > 32<<20 {
			return streamException("invalid stream read size"), nil
		}

		end := min(s.position+count, limit)
		data := s.data[s.position:end]
		s.position = end
		return &urp.Reply{Return: int32(len(data)), OutArgs: []any{data}}, nil //nolint:gosec // Bounded by the checked 32 MiB count.
	case skipBytesXInputStream:
		requested, ok := streamArg[int32](call)

		count := int64(requested)
		if !ok || count < 0 || count > limit-s.position {
			return streamException("invalid stream skip size"), nil
		}

		s.position += count
	case availableXInputStream:
		return &urp.Reply{Return: int32(min(limit-s.position, math.MaxInt32))}, nil //nolint:gosec // Bounded by MaxInt32.
	case seekXSeekable:
		position, ok := streamArg[int64](call)
		if !ok || position < 0 || position > limit {
			return streamException("invalid stream position"), nil
		}

		s.position = position
	case getPositionXSeekable:
		return &urp.Reply{Return: s.position}, nil
	case getLengthXSeekable:
		return &urp.Reply{Return: limit}, nil
	default:
		return streamException("unsupported input method"), nil
	}
	return &urp.Reply{}, nil
}

// OutputStream collects bounded output until the caller can validate it.
type OutputStream struct {
	limit  int64
	mu     sync.Mutex
	data   bytes.Buffer
	err    error
	closed bool
}

// NewOutputStream limits stored output to limit bytes.
func NewOutputStream(limit int64) *OutputStream { return &OutputStream{limit: limit} }

func (*OutputStream) SupportsInterface(t *unotype.Type) bool {
	return t != nil && (t.Name == XOutputStream.Name || t.Name == unotype.TypeXInterface.Name)
}

func (s *OutputStream) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch call.Method {
	case writeBytesXOutputStream:
		data, ok := streamArg[[]byte](call)
		switch {
		case !ok:
			s.err = errors.New("invalid output stream byte sequence")
		case len(data) == 0:
			// PDF closes its stream before SfxMedium::Transfer_Impl writes
			// the empty remainder of the medium (core 34554daa, docfile.cxx).
			return &urp.Reply{}, nil
		case s.closed:
			s.err = errors.New("write after output stream closed")
		case int64(len(data)) > s.limit-int64(s.data.Len()):
			s.err = errors.New("output exceeds stream capacity")
		}

		if s.err != nil {
			return streamException(s.err.Error()), nil
		}

		_, _ = s.data.Write(data)
	case closeOutputXOutputStream:
		s.closed = true
	case flushXOutputStream:
	default:
		return streamException("unsupported output method"), nil
	}
	return &urp.Reply{}, nil
}

// Result seals the stream and returns the payload. Sealing prevents a late
// callback from mutating bytes the conversion is about to validate and publish.
func (s *OutputStream) Result() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true
	return s.data.Bytes(), s.err
}

func streamArg[T any](call *urp.IncomingCall) (T, bool) {
	if len(call.Args) == 1 {
		value, ok := call.Args[0].(T)
		return value, ok
	}

	var zero T
	return zero, false
}

func streamException(message string) *urp.Reply {
	return &urp.Reply{Exception: true, Return: unotype.Any{Type: IOException, Value: &unotype.Struct{
		Type: IOException, Values: []any{message, unotype.Interface{Type: unotype.TypeXInterface}},
	}}}
}

func registerStreamTypes(r *unotype.Registry) {
	r.Register(xStream)

	for iface, methods := range map[*unotype.Type][]*unotype.Method{
		XInputStream:  {readBytesXInputStream, readSomeBytesXInputStream, skipBytesXInputStream, availableXInputStream, closeInputXInputStream},
		XOutputStream: {writeBytesXOutputStream, flushXOutputStream, closeOutputXOutputStream},
		XSeekable:     {seekXSeekable, getPositionXSeekable, getLengthXSeekable},
	} {
		r.Register(iface)

		for _, method := range methods {
			r.RegisterMethod(iface, method)
		}
	}
}
