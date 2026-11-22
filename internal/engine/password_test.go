// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TestLoadPropsPassword verifies that the password is a per-request load
// property and never leaks into requests without one.
func TestLoadPropsPassword(t *testing.T) {
	plain, err := loadProps(Request{ReadOnly: true})
	if err != nil {
		t.Fatalf("loadProps: %v", err)
	}

	if len(plain) != 4 {
		t.Fatalf("plain loadProps has %d properties, want 4", len(plain))
	}

	for _, p := range plain {
		if propName(t, p) == "Password" {
			t.Fatal("plain request must not carry a Password property")
		}
	}

	withPwd, err := loadProps(Request{ReadOnly: true, Password: "secret"})
	if err != nil {
		t.Fatalf("loadProps with password: %v", err)
	}

	if len(withPwd) != 5 {
		t.Fatalf("password loadProps has %d properties, want 5", len(withPwd))
	}

	last := withPwd[len(withPwd)-1]
	if propName(t, last) != "Password" {
		t.Fatalf("last property = %q, want Password", propName(t, last))
	}

	st, ok := last.(*urp.Struct)
	if !ok {
		t.Fatalf("last property is %T, want *urp.Struct", last)
	}

	value, ok := st.Values[2].(urp.Any)
	if !ok || value.Value != "secret" {
		t.Fatalf("Password value = %#v, want urp.Any{string, secret}", st.Values[2])
	}

	if value.Type != urp.TypeString {
		t.Fatalf("Password type = %v, want string", value.Type)
	}
}

// TestEncryptedEvidenceClassification covers both observed failure shapes:
// ODF returns a null reference, encrypted OOXML raises an URP exception.
func TestEncryptedEvidenceClassification(t *testing.T) {
	causes := []error{
		uno.ErrLoadAborted,
		errors.New("urp: remote com.sun.star.lang.IllegalArgumentException: type detection aborted"),
	}

	for _, cause := range causes {
		marked := chainedError{sentinel: errEncryptedEvidence, cause: cause}

		code, sentinel := codeOf(OpLoad, marked)
		if code != CodeEncryptedDocument || !errors.Is(sentinel, ErrEncryptedDocument) {
			t.Fatalf("cause %v classified as %s / %v", cause, code, sentinel)
		}

		if !errors.Is(marked, cause) {
			t.Fatalf("cause chain lost: %v", marked)
		}
	}
}

// TestReusableFailureTable locks the FR-08 failure-closure classification:
// request-level failures keep the worker idle; state-uncertain ones drain it.
func TestReusableFailureTable(t *testing.T) {
	reusable := []Code{
		CodeInvalidRequest, CodeUnsupportedFormat, CodeFilterNotFound,
		CodeAmbiguousFilter, CodeEncryptedDocument, CodeWrongPassword,
		CodeIO, CodeOutputInvalid,
	}
	draining := []Code{
		CodeProtocol, CodeConnection, CodeTimeout, CodeCleanupFailed,
		CodeWorkerUnavailable, CodeClosed, CodeInternal,
	}

	for _, code := range reusable {
		if !reusableFailure(&Error{Code: code}) {
			t.Errorf("%s should keep the worker reusable", code)
		}
	}

	for _, code := range draining {
		if reusableFailure(&Error{Code: code}) {
			t.Errorf("%s should drain the worker", code)
		}
	}

	if reusableFailure(nil) {
		t.Error("nil error must not be reusable")
	}
}

func propName(t *testing.T, p any) string {
	t.Helper()

	st, ok := p.(*urp.Struct)
	if !ok {
		t.Fatalf("property is %T, want *urp.Struct", p)
	}

	name, ok := st.Values[0].(string)
	if !ok {
		t.Fatalf("property name is %T, want string", st.Values[0])
	}
	return name
}
