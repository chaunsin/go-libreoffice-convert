// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestRequestHeaderLongThenShort(t *testing.T) {
	w := newWriter()

	first := writeRequestBytes(t, w, queryRequest("tid-1"))
	if first[0] != flagLongHeader|flagRequest|flagNewType|flagNewOID|flagNewTID {
		t.Fatalf("first header = %#x, want all-new long header", first[0])
	}

	second := writeRequestBytes(t, w, queryRequest("tid-1"))
	// Header byte 0 plus the cached interface type argument.
	want := []byte{0, byte(unotype.ClassInterface), 0, 0}
	if !bytes.Equal(second, want) {
		t.Fatalf("repeated request = %v, want %v", second, want)
	}
}

func TestRequestHeaderNewTIDOnly(t *testing.T) {
	w := newWriter()
	writeRequestBytes(t, w, queryRequest("tid-1"))

	buf := writeRequestBytes(t, w, queryRequest("tid-2"))
	if buf[0] != flagLongHeader|flagRequest|flagNewTID {
		t.Fatalf("header = %#x, want NEWTID only", buf[0])
	}
}

func TestRequestHeader14BitFunctionID(t *testing.T) {
	w := newWriter()
	writeRequestBytes(t, w, queryRequest("tid-1"))

	m := &unotype.Method{Name: "m", FunctionID: 0x1234, Return: unotype.TypeVoid}

	buf := writeRequestBytes(t, w, &Request{TID: "tid-1", OID: "oid-1", Iface: unotype.TypeXInterface, Method: m})
	if buf[0] != flagRequest|0x12 || buf[1] != 0x34 {
		t.Fatalf("14-bit header = %v, want [0x52 0x34]", buf[:2])
	}
}

func TestRequestHeader16BitFunctionID(t *testing.T) {
	w := newWriter()
	writeRequestBytes(t, w, queryRequest("tid-1"))

	m := &unotype.Method{Name: "m", FunctionID: 0x4000, Return: unotype.TypeVoid}

	buf := writeRequestBytes(t, w, &Request{TID: "tid-1", OID: "oid-1", Iface: unotype.TypeXInterface, Method: m})
	if buf[0] != flagLongHeader|flagRequest|flagFunctionID16 {
		t.Fatalf("header = %#x, want FUNCTIONID16", buf[0])
	}

	if got := binary.BigEndian.Uint16(buf[1:3]); got != 0x4000 {
		t.Fatalf("function ID = %#x, want 0x4000", got)
	}
}

func TestOneWayForcesSynchronousExceptRelease(t *testing.T) {
	w := newWriter()
	writeRequestBytes(t, w, queryRequest("tid-1"))

	oneway := &unotype.Method{Name: "notify", FunctionID: 3, Return: unotype.TypeVoid, OneWay: true}

	buf := writeRequestBytes(t, w, &Request{TID: "tid-1", OID: "oid-1", Iface: unotype.TypeXInterface, Method: oneway})
	if buf[0]&flagMoreFlags == 0 {
		t.Fatalf("oneway header = %#x, want MOREFLAGSS", buf[0])
	}

	if buf[1] != flagMustReply|flagSynchronous {
		t.Fatalf("second header byte = %#x, want MUSTREPLY|SYNCHRONOUS", buf[1])
	}

	buf = writeRequestBytes(t, w, &Request{TID: "tid-1", OID: "oid-1", Iface: unotype.TypeXInterface, Method: unotype.MethodRelease})
	if buf[0]&flagMoreFlags != 0 {
		t.Fatalf("release header = %#x, want no MOREFLAGSS", buf[0])
	}
}

func TestCurrentContextWrittenOnlyWhenNegotiated(t *testing.T) {
	req := queryRequest("tid-1")
	off := writeRequestBytes(t, newWriter(), req)

	w := newWriter()
	w.currentContextOn = true
	on := writeRequestBytes(t, w, req)
	// A null interface is three bytes: empty string plus the ignore index.
	if len(on) != len(off)+3 {
		t.Fatalf("current context added %d bytes, want 3", len(on)-len(off))
	}

	w = newWriter()
	w.currentContextOn = true
	buf := writeRequestBytes(t, w, &Request{
		TID: "tid-1", OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
		Method: MethodRequestChange, Args: []any{int32(1)},
	})
	plain := newWriter()

	want := writeRequestBytes(t, plain, &Request{
		TID: "tid-1", OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
		Method: MethodRequestChange, Args: []any{int32(1)},
	})
	if !bytes.Equal(buf, want) {
		t.Fatal("current context written for protocol properties request")
	}
}

func TestReplyHeader(t *testing.T) {
	w := newWriter()
	w.lastTID = "tid-1"

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "tid-1", Method: MethodRequestChange, Return: int32(1)}); err != nil {
		t.Fatal(err)
	}

	if w.enc.buf[0] != flagLongHeader {
		t.Fatalf("reply header = %#x, want %#x", w.enc.buf[0], flagLongHeader)
	}

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "tid-2", Method: MethodRequestChange, Return: int32(1)}); err != nil {
		t.Fatal(err)
	}

	if w.enc.buf[0] != flagLongHeader|flagNewTID {
		t.Fatalf("reply header = %#x, want NEWTID", w.enc.buf[0])
	}

	w.enc.buf = w.enc.buf[:0]

	exc := unotype.Any{Type: unotype.TypeRuntimeException, Value: &unotype.Struct{Type: unotype.TypeRuntimeException, Values: []any{"boom", unotype.Interface{}}}}
	if err := w.writeReply(&Reply{TID: "tid-2", Exception: true, Return: exc}); err != nil {
		t.Fatal(err)
	}

	if w.enc.buf[0] != flagLongHeader|flagException {
		t.Fatalf("exception reply header = %#x, want EXCEPTION", w.enc.buf[0])
	}
}

func TestFrameHeader(t *testing.T) {
	body := []byte{1, 2, 3}

	out, err := frame(body)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	defer releaseFrame(out)

	if len(out.data) != 11 {
		t.Fatalf("frame length = %d, want 11", len(out.data))
	}

	if got := binary.BigEndian.Uint32(out.data[0:4]); got != 3 {
		t.Fatalf("block size = %d, want 3", got)
	}

	if got := binary.BigEndian.Uint32(out.data[4:8]); got != 1 {
		t.Fatalf("message count = %d, want 1", got)
	}

	if !bytes.Equal(out.data[8:], body) {
		t.Fatalf("body = %v, want %v", out.data[8:], body)
	}
}

func TestRequestRoundTrip(t *testing.T) {
	w := newWriter()
	buf := writeRequestBytes(t, w, queryRequest("tid-1"))
	r := newReader(testRegistry())
	r.startBlock(buf)

	msg, err := r.readMessage(nil, false)
	if err != nil {
		t.Fatalf("readMessage: %v", err)
	}

	req, ok := msg.(*incomingRequest)
	if !ok {
		t.Fatalf("message = %T, want *incomingRequest", msg)
	}

	if req.TID != "tid-1" || req.OID != "oid-1" || req.FunctionID != unotype.FuncQueryInterface {
		t.Fatalf("request = %+v", req)
	}

	if req.Iface != unotype.TypeXInterface {
		t.Fatalf("interface = %v, want XInterface", req.Iface)
	}

	if len(req.Args) != 1 || req.Args[0] != unotype.TypeXInterface {
		t.Fatalf("args = %#v", req.Args)
	}
}

func TestReplyRoundTrip(t *testing.T) {
	w := newWriter()

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "tid-1", Method: MethodRequestChange, Return: int32(-1)}); err != nil {
		t.Fatal(err)
	}

	r := newReader(testRegistry())
	r.startBlock(w.enc.buf)

	pending := map[string]*Request{
		"tid-1": {TID: "tid-1", OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps, Method: MethodRequestChange},
	}

	msg, err := r.readMessage(pending, false)
	if err != nil {
		t.Fatalf("readMessage: %v", err)
	}

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("message = %T, want *incomingReply", msg)
	}

	if reply.Exception || reply.Return != int32(-1) {
		t.Fatalf("reply = %+v", reply)
	}

	if len(pending) != 0 {
		t.Fatal("reply did not consume its pending request")
	}
}

func TestMustReplyMustEqualSynchronous(t *testing.T) {
	w := newWriter()
	oneway := &unotype.Method{Name: "notify", FunctionID: 3, Return: unotype.TypeVoid, OneWay: true}
	buf := writeRequestBytes(t, w, &Request{TID: "t", OID: "o", Iface: unotype.TypeXInterface, Method: oneway})
	buf[1] = flagMustReply // SYNCHRONOUS cleared
	r := newReader(testRegistry())
	r.startBlock(buf)

	if _, err := r.readMessage(nil, false); err == nil {
		t.Fatal("MUSTREPLY != SYNCHRONOUS accepted, want error")
	}
}

func TestReplyForUnknownTIDRejected(t *testing.T) {
	w := newWriter()

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "nope", Method: MethodRequestChange, Return: int32(0)}); err != nil {
		t.Fatal(err)
	}

	r := newReader(testRegistry())
	r.startBlock(w.enc.buf)

	if _, err := r.readMessage(map[string]*Request{}, false); err == nil {
		t.Fatal("reply for unknown TID accepted, want error")
	}
}

// The vectors below are reference byte streams produced by LibreOffice itself,
// not by this package. They were captured from a headless LibreOffice 26.8.3.1
// (build 861effc5289d539f15c4c18d1ba8579ffd78728b) on 2026-11-15 by
// uno.TestCaptureRealWire, which tees the socket of a real FR-01
// bootstrap. See docs/decisions-and-open-questions.md, M0 report / risk R1.
//
// FR-01 forbids proving compatibility with self-encoded round trips alone, so
// these tests decode official bytes and assert values that are independently
// readable in the capture (interface names, OIDs, the negotiation integer).
const (
	// Server's requestChange opening the protocol-property negotiation:
	// flag 0xF8, functionId 4, interface type, OID, TID, one int32 argument.
	realRequestChange = "f80496000027636f6d2e73756e2e737461722e6272696467652e5850726f746f" +
		"636f6c50726f706572746965731555727050726f746f636f6c50726f706572746965730000192e55727050726f746f" +
		"636f6c50726f706572746965735469640000e8ed621e"

	// Reply to queryInterface(XInterface) on StarOffice.ComponentContext.
	// Writes TID, type and OID out in full, storing each at cache index 1.
	realQueryInterfaceReply = "881a554f4f335542444b434a504c34434a595933464d4433324b4b5000019600011b" +
		"636f6d2e73756e2e737461722e756e6f2e58496e74657266616365313130376231363838303b676363335b305d3b" +
		"336235626335393864663337343335356236623064393664623364333539310001"

	// Reply to queryInterface(XComponentContext) on the same object. The OID is
	// NOT written again: it is a read-side cache reference to index 1, which the
	// previous reply populated. Decoding this proves cache reuse against real bytes.
	realCachedOIDReply = "881a58494248324f42434654584f4341434653594f5a414953423637000296000222636f6d2e73756e2e" +
		"737461722e756e6f2e58436f6d706f6e656e74436f6e74657874000001"
)

const realContextOID = "107b16880;gcc3[0];3b5bc598df374355b6b0d96db3d3591"

func TestRealRequestChange(t *testing.T) {
	r := newReader(NewRegistry())
	r.startBlock(mustHex(t, realRequestChange))

	msg, err := r.readMessage(nil, false)
	if err != nil {
		t.Fatalf("readMessage on real LibreOffice bytes: %v", err)
	}

	req, ok := msg.(*incomingRequest)
	if !ok {
		t.Fatalf("decoded %T, want *incomingRequest", msg)
	}

	if req.FunctionID != FuncRequestChange {
		t.Errorf("FunctionID = %d, want %d", req.FunctionID, FuncRequestChange)
	}

	if req.OID != "UrpProtocolProperties" {
		t.Errorf("OID = %q, want UrpProtocolProperties", req.OID)
	}

	if req.Iface.Name != "com.sun.star.bridge.XProtocolProperties" {
		t.Errorf("interface = %q, want com.sun.star.bridge.XProtocolProperties", req.Iface.Name)
	}

	if req.TID != ".UrpProtocolPropertiesTid" {
		t.Errorf("TID = %q, want .UrpProtocolPropertiesTid", req.TID)
	}

	if len(req.Args) != 1 {
		t.Fatalf("got %d arguments, want 1", len(req.Args))
	}

	// 0xE8ED621e, the random int32 LibreOffice drew for this negotiation.
	if n, ok := req.Args[0].(int32); !ok || n != -387096034 {
		t.Errorf("argument = %#v, want int32(-387096034)", req.Args[0])
	}
}

func TestRealQueryInterfaceRepliesReuseOIDCache(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&unotype.Type{Name: "com.sun.star.uno.XComponentContext", Class: unotype.ClassInterface})

	r := newReader(reg)

	pending := map[string]*Request{
		"UOO3UBDKCJPL4CJYY3FMD32KKP": {Iface: unotype.TypeXInterface, Method: unotype.MethodQueryInterface},
		"XIBH2OBCFTXOCACFSYOZAISB67": {Iface: unotype.TypeXInterface, Method: unotype.MethodQueryInterface},
	}

	first := decodeRealReply(t, r, pending, realQueryInterfaceReply)

	iface := realInterface(t, first)
	if iface.OID != realContextOID {
		t.Errorf("OID = %q, want %q", iface.OID, realContextOID)
	}

	if iface.Type.Name != "com.sun.star.uno.XInterface" {
		t.Errorf("type = %q, want com.sun.star.uno.XInterface", iface.Type.Name)
	}

	second := decodeRealReply(t, r, pending, realCachedOIDReply)

	cached := realInterface(t, second)
	if cached.OID != realContextOID {
		t.Errorf("cached OID = %q, want %q", cached.OID, realContextOID)
	}

	if cached.Type.Name != "com.sun.star.uno.XComponentContext" {
		t.Errorf("type = %q, want com.sun.star.uno.XComponentContext", cached.Type.Name)
	}
}

// queryInterface returns any, so the interface value arrives wrapped.
func realInterface(t *testing.T, r *incomingReply) unotype.Interface {
	t.Helper()

	a, ok := r.Return.(unotype.Any)
	if !ok {
		t.Fatalf("return is %T, want unotype.Any", r.Return)
	}

	iface, ok := a.Value.(unotype.Interface)
	if !ok {
		t.Fatalf("any holds %T, want unotype.Interface", a.Value)
	}

	return iface
}

func decodeRealReply(t *testing.T, r *reader, pending map[string]*Request, vector string) *incomingReply {
	t.Helper()

	r.startBlock(mustHex(t, vector))

	msg, err := r.readMessage(pending, false)
	if err != nil {
		t.Fatalf("readMessage on real LibreOffice bytes: %v", err)
	}

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("decoded %T, want *incomingReply", msg)
	}

	if reply.Exception {
		t.Fatalf("unexpected exception reply: %v", reply.Return)
	}

	return reply
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()

	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad vector hex: %v", err)
	}

	return b
}

func queryRequest(tid string) *Request {
	return &Request{
		TID:    tid,
		OID:    "oid-1",
		Iface:  unotype.TypeXInterface,
		Method: unotype.MethodQueryInterface,
		Args:   []any{unotype.TypeXInterface},
	}
}

func writeRequestBytes(t *testing.T, w *writer, r *Request) []byte {
	t.Helper()

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeRequest(r); err != nil {
		t.Fatalf("writeRequest: %v", err)
	}

	return append([]byte(nil), w.enc.buf...)
}
