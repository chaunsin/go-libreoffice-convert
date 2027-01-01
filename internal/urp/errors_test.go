// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"errors"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestMarkProtocol(t *testing.T) {
	if got := MarkProtocol(nil); got != nil {
		t.Fatalf("MarkProtocol(nil) = %v", got)
	}

	cause := errors.New("malformed reply")
	marked := MarkProtocol(cause)

	if got := marked.Error(); got != cause.Error() {
		t.Fatalf("Error() = %q, want %q", got, cause.Error())
	}

	if !errors.Is(marked, ErrProtocol) {
		t.Fatal("marked error does not carry ErrProtocol")
	}

	if !errors.Is(marked, cause) {
		t.Fatal("marked error lost its cause")
	}

	if again := MarkProtocol(marked); !errors.Is(again, marked) {
		t.Fatalf("MarkProtocol double-wrapped: %v", again)
	}
}

func TestRemoteErrorNilGuards(t *testing.T) {
	var nilErr *RemoteError
	if got := nilErr.Error(); got != "urp: remote <nil>" {
		t.Fatalf("(*RemoteError)(nil).Error() = %q, want %q", got, "urp: remote <nil>")
	}

	noType := &RemoteError{Message: "missing type"}
	if got := noType.Error(); got != "urp: remote unknown: missing type" {
		t.Fatalf("(&RemoteError{Message: ...}).Error() = %q", got)
	}

	noTypeNoMsg := &RemoteError{}
	if got := noTypeNoMsg.Error(); got != "urp: remote unknown" {
		t.Fatalf("(&RemoteError{}).Error() = %q", got)
	}
}

func TestRemoteExceptionNonAnyMarkedProtocol(t *testing.T) {
	err := remoteException("not-an-any")
	if err == nil || !errors.Is(err, ErrProtocol) {
		t.Fatalf("remoteException(non-any) = %v, want ErrProtocol", err)
	}

	if got, want := err.Error(), "urp: exception reply carries string, want any"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}

	if _, ok := errors.AsType[*RemoteError](err); ok {
		t.Fatalf("non-any exception = %T, must not be *RemoteError", err)
	}
}

func TestRemoteErrorString(t *testing.T) {
	typ := &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.io.IOException"}

	if got := (&RemoteError{Type: typ}).Error(); got != "urp: remote com.sun.star.io.IOException" {
		t.Fatalf("Error() = %q", got)
	}

	if got := (&RemoteError{Type: typ, Message: "disk full"}).Error(); got != "urp: remote com.sun.star.io.IOException: disk full" {
		t.Fatalf("Error() = %q", got)
	}
}
