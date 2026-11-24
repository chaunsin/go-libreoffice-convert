// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"encoding/hex"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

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
