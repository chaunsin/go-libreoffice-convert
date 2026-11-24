// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// M6c / W8 real-LibreOffice evidence for the bounded container probe and the
// "corrupt legacy .doc must not be reported as encrypted" regression (FR-26.4,
// AC-038/AC-040). Gated by LO_TEST_ENDPOINT.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// storeRealContainer asks a live office to write one document so the probe is
// exercised against genuine containers rather than hand-crafted byte layouts.
func storeRealContainer(t *testing.T, ctx context.Context, s *uno.Session, dir, name, filter, password string) string { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	t.Helper()

	doc, err := s.LoadComponent(ctx, "private:factory/swriter", []any{
		uno.PropertyValueOf("Hidden", unoBool(true)),
	})
	if err != nil {
		t.Fatalf("%s: create writer document: %v", name, err)
	}

	path := filepath.Join(dir, name)

	fileURL, err := uno.FileURL(path)
	if err != nil {
		t.Fatalf("%s: file url: %v", name, err)
	}

	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filter)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
	}
	if password != "" {
		props = append(props, uno.PropertyValueOf("Password", unoString(password)))
	}

	if err := storeToURL(ctx, doc, fileURL, props); err != nil {
		_ = closeDocument(doc, testLogger())

		t.Fatalf("%s: store: %v", name, err)
	}

	if err := closeDocument(doc, testLogger()); err != nil {
		t.Fatalf("%s: close: %v", name, err)
	}
	return path
}

func realOfficeSession(t *testing.T, endpoint string) (*uno.Session, context.Context, context.CancelFunc) { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	url := fmt.Sprintf("uno:socket,host=127.0.0.1,port=%s;urp;StarOffice.ComponentContext", portOf(endpoint))

	s, err := uno.Dial(ctx, url, testLogger())
	if err != nil {
		cancel()
		t.Fatalf("uno.Dial: %v", err)
	}
	return s, ctx, func() { _ = s.Close(); cancel() }
}

// TestIntegrationProbeRealLOContainers records the W8 measured matrix. The
// important negative case is a plain legacy .doc: it is an OLE2 compound file,
// which the old 8-byte magic sniff misclassified as encrypted. An encrypted
// legacy .doc also has no EncryptionInfo stream (Word uses its own encryption),
// so the probe correctly leaves it to the interaction channel — that is why the
// CFB check is only a degradation path, never the primary evidence (SPEC §6.3).
func TestIntegrationProbeRealLOContainers(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	cases := []struct {
		name, file, filter, password string
		want                         bool
	}{
		{"plain-legacy-doc", "plain.doc", "MS Word 97", "", false},
		{"encrypted-legacy-doc", "enc.doc", "MS Word 97", "secret", false},
		{"plain-ooxml", "plain.docx", "Office Open XML Text", "", false},
		{"encrypted-ooxml", "enc.docx", "Office Open XML Text", "secret", true},
		{"plain-odf", "plain.odt", "writer8", "", false},
		{"encrypted-odf", "enc.odt", "writer8", "secret", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := storeRealContainer(t, ctx, s, dir, tc.file, tc.filter, tc.password)

			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}

			start := time.Now()
			got := container.ProbeEncrypted(path)
			elapsed := time.Since(start)

			if got != tc.want {
				t.Fatalf("ProbeEncrypted(%s) = %v, want %v", tc.file, got, tc.want)
			}

			t.Logf("W8 probe: file=%s size=%d elapsed=%v encrypted=%v", tc.file, info.Size(), elapsed, got)
		})
	}
}

// TestIntegrationCorruptLegacyDocIsIO is the AC-038 regression: a truncated
// legacy .doc keeps the OLE2 magic but has no directory chain. The old sniff
// reported ENCRYPTED_DOCUMENT; the bounded CFB directory walk finds no
// EncryptionInfo/EncryptedPackage, so the load failure stays IO.
func TestIntegrationCorruptLegacyDocIsIO(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	path := storeRealContainer(t, ctx, s, dir, "corrupt.doc", "MS Word 97", "")

	done() // close the fixture session before starting the converter pool

	if err := os.Truncate(path, 512); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	if container.ProbeEncrypted(path) {
		t.Fatal("truncated legacy .doc must not be probed as encrypted")
	}

	convCtx, cancel := convertCtx()
	defer cancel()

	res, err := newConverterForTest(t).Convert(convCtx, encryptedRequest(path, filepath.Join(dir, "out.pdf"), ""))
	if err == nil && res.Err == nil {
		t.Fatal("truncated .doc unexpectedly converted")
	}

	// Deterministic request-level failures surface as a call-level error,
	// others through Result.Err; both carry the *Error classification.
	classified := err
	if classified == nil {
		classified = res.Err
	}

	var cerr *Error
	if !errors.As(classified, &cerr) {
		t.Fatalf("err = %v, want *Error", classified)
	}

	if cerr.Code != CodeIO {
		t.Fatalf("code = %s, want IO (not ENCRYPTED_DOCUMENT); err %v", cerr.Code, classified)
	}
}

// TestIntegrationEncryptedLegacyDocViaInteraction covers the CFB probe's blind
// spot: Word-97 encryption is only discoverable through the interaction
// channel. With a policy injected, the password request is observed and the
// conversion succeeds.
func TestIntegrationEncryptedLegacyDocViaInteraction(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	path := storeRealContainer(t, ctx, s, dir, "enc-legacy.doc", "MS Word 97", "secret")
	if container.ProbeEncrypted(path) {
		t.Fatal("encrypted legacy .doc is not expected to carry EncryptionInfo")
	}

	policy := &recordingPolicy{password: "secret"}
	c := newConverterForTestWithPolicy(t, policy)

	convCtx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(path, out, "")
	req.InteractionHandler = policy

	res, err := c.Convert(convCtx, req)
	if err != nil || res.Err != nil {
		t.Fatalf("convert encrypted .doc via interaction: err=%v res.Err=%v", err, res.Err)
	}

	assertPDF(t, out)

	found := false

	for _, ev := range policy.events {
		if interaction.IsPasswordEvent(ev.Type) {
			found = true
		}
	}

	if !found {
		t.Fatalf("no password request observed: %+v", policy.events)
	}
}
