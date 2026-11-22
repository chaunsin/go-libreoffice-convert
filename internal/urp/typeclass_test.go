// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"context"
	"net"
	"testing"
)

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

func TestTypeClassSimple(t *testing.T) {
	for class := ClassVoid; class <= ClassAny; class++ {
		if !class.simple() {
			t.Fatalf("TypeClass(%d) should be simple", class)
		}
	}

	for _, class := range []TypeClass{ClassEnum, ClassStruct, ClassException, ClassSequence, ClassInterface, TypeClass(99)} {
		if class.simple() {
			t.Fatalf("TypeClass(%d) should not be simple", class)
		}
	}
}

func TestRemoteErrorString(t *testing.T) {
	typ := &Type{Class: ClassException, Name: "com.sun.star.io.IOException"}

	if got := (&RemoteError{Type: typ}).Error(); got != "urp: remote com.sun.star.io.IOException" {
		t.Fatalf("Error() = %q", got)
	}

	if got := (&RemoteError{Type: typ, Message: "disk full"}).Error(); got != "urp: remote com.sun.star.io.IOException: disk full" {
		t.Fatalf("Error() = %q", got)
	}
}

func TestReplyFailedCounter(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()

	c := NewConn(client, NewRegistry())
	defer func() { _ = c.Close() }()

	if got := c.ReplyFailed(); got != 0 {
		t.Fatalf("ReplyFailed = %d, want 0", got)
	}

	c.replyFailed.Add(2)

	if got := c.ReplyFailed(); got != 2 {
		t.Fatalf("ReplyFailed = %d, want 2", got)
	}
}

func TestDialConnHandshake(t *testing.T) {
	client, server := net.Pipe()
	p := newFakePeer(server)

	done := make(chan struct{})

	go func() {
		defer close(done)

		req := p.nextRequest(t)
		p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

		commit := p.nextRequest(t)
		p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
	}()

	c, err := DialConn(context.Background(), client, NewRegistry())
	if err != nil {
		t.Fatalf("DialConn: %v", err)
	}
	defer func() { _ = c.Close() }()

	<-done
	p.setCurrentContext()
}

func TestDialConnHandshakeFailure(t *testing.T) {
	client, server := net.Pipe()
	_ = server.Close()

	if _, err := DialConn(context.Background(), client, NewRegistry()); err == nil {
		t.Fatal("DialConn accepted a closed connection")
	}
}
