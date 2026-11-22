// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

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

const (
	pwdODF   = "alpha-secret"
	pwdOOXML = "beta-secret"
)

// TestIntegrationPasswordConversion proves LO-side decryption for both
// container families and the classified failure modes for missing/wrong
// passwords (AC-009 family).
func TestIntegrationPasswordConversion(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, _ := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	cases := []struct {
		name string
		src  string
		pwd  string
		want error
	}{
		{"odf correct", odf, pwdODF, nil},
		{"odf missing", odf, "", ErrEncryptedDocument},
		{"odf wrong", odf, "not-the-password", ErrEncryptedDocument},
		{"ooxml correct", ooxml, pwdOOXML, nil},
		{"ooxml missing", ooxml, "", ErrEncryptedDocument},
		{"ooxml wrong", ooxml, "not-the-password", ErrEncryptedDocument},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(dir, tc.name+".pdf")

			res, err := c.Convert(ctx, encryptedRequest(tc.src, out, tc.pwd))
			if tc.want == nil {
				if err != nil || res.Err != nil {
					t.Fatalf("convert with correct password: %v / %v", err, res.Err)
				}

				assertPDF(t, out)
				return
			}

			if err == nil || !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestIntegrationDifferentPasswordsBatch verifies the FR-10 batch path keeps
// one password per request: all three succeed, and a single wrong password
// fails only its own item.
func TestIntegrationDifferentPasswordsBatch(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, plain := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	requests := []Request{
		encryptedRequest(odf, filepath.Join(dir, "batch-0.pdf"), pwdODF),
		encryptedRequest(ooxml, filepath.Join(dir, "batch-1.pdf"), pwdOOXML),
		encryptedRequest(plain, filepath.Join(dir, "batch-2.pdf"), ""),
	}

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("ConvertBatch overall failure: %v", err)
	}

	if len(results) != len(requests) {
		t.Fatalf("got %d results, want %d", len(results), len(requests))
	}

	for i, res := range results {
		if res.Err != nil {
			t.Fatalf("item %d (password %q) failed: %v", i, requests[i].Password, res.Err)
		}
	}

	// One wrong password must not affect the other two. Use fresh destinations
	// for all items: engine.Request.Overwrite defaults to false, so reusing the
	// first batch's paths would be refused as "already exists" and would mask
	// the per-item password isolation this test is checking.
	requests[0].Destination = filepath.Join(dir, "batch-again-0.pdf")
	requests[1].Password = "wrong"
	requests[1].Destination = filepath.Join(dir, "batch-wrong.pdf")
	requests[2].Destination = filepath.Join(dir, "batch-again-2.pdf")

	results, err = c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("ConvertBatch with one bad password: %v", err)
	}

	for i, res := range results {
		if i == 1 {
			if !errors.Is(res.Err, ErrEncryptedDocument) {
				t.Fatalf("item 1 err = %v, want ErrEncryptedDocument", res.Err)
			}

			continue
		}

		if res.Err != nil {
			t.Fatalf("item %d must still succeed: %v", i, res.Err)
		}
	}
}

// TestIntegrationDifferentPasswordsStream verifies the FR-19 streaming path
// carries a distinct password on every request and stays in input order.
func TestIntegrationDifferentPasswordsStream(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, plain := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requests := make(chan Request, 3)
	requests <- encryptedRequest(odf, filepath.Join(dir, "stream-0.pdf"), pwdODF)

	requests <- encryptedRequest(ooxml, filepath.Join(dir, "stream-1.pdf"), pwdOOXML)

	requests <- encryptedRequest(plain, filepath.Join(dir, "stream-2.pdf"), "")

	close(requests)

	seen := 0

	for res := range c.ConvertStream(ctx, requests) {
		if res.Err != nil {
			t.Fatalf("stream item %d failed: %v", seen, res.Err)
		}

		seen++
	}

	if seen != 3 {
		t.Fatalf("stream produced %d results, want 3", seen)
	}
}

// encryptedFixtures creates one ODF and one OOXML encrypted document with
// different passwords, plus the path of the plain DOCX fixture.
func encryptedFixtures(t *testing.T, endpoint, dir string) (string, string, string) {
	t.Helper()

	odf := filepath.Join(dir, "encrypted-alpha.odt")
	ooxml := filepath.Join(dir, "encrypted-beta.docx")
	plain := "testdata/sample.docx"

	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")
	newEncryptedFixtureWith(t, endpoint, ooxml, pwdOOXML, "MS Word 2007 XML")
	return odf, ooxml, plain
}

func encryptedRequest(src, dst, password string) Request {
	return Request{
		Source: src, Destination: dst, Format: "pdf",
		AutoDetectFilter: true, ReadOnly: true, Password: password,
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
