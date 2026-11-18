// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// closeRetryAttempts and closeRetryInterval implement the FR-05 veto rule:
// close(false) keeps ownership with the caller, so a CloseVetoException is
// retried a bounded number of times before the worker is reported in an
// uncertain state (AC-024).
const (
	closeRetryAttempts = 3
	closeRetryInterval = 200 * time.Millisecond
	// cleanupTimeout bounds every cleanup step; cleanups run even after the
	// task deadline expired and must not hang on a dead connection.
	cleanupTimeout = 10 * time.Second
)

// convert runs one task on the worker worker. Every failure path releases the
// worker (drained — v1.0 arbitration lets the health checker decide reuse,
// spec §2.5) and removes all temporary files it created.
func (c *Converter) convert(ctx context.Context, req Request) Result {
	start := time.Now()
	res := Result{
		Source:      req.Source,
		Destination: req.Destination,
		Format:      uno.NormalizeFormat(req.Format),
	}

	// drained marks whether the deferred worker release must hand the worker
	// back. fail consults the FR-08 failure-closure table: request-level
	// failures (invalid input, format/filter, password, IO, output check)
	// keep the worker reusable immediately, while protocol/connection/
	// timeout/cleanup failures drain it for health-check arbitration.
	drained := false
	// exportDispatched flips right before storeToURL is sent; failures from
	// that point on may have taken effect remotely (StatusUnknown).
	exportDispatched := false

	fail := func(op string, err error) Result {
		res.Duration = time.Since(start)

		classified := classify(op, req.Source, err)
		res.Err = classified
		res.Status = taskStatus(op, exportDispatched, classified)
		drained = !reusableFailure(classified)

		c.logResult(res)
		return res
	}

	// 1. Request validation happens before any URP traffic (AC-018).
	if err := c.validateRequest(req); err != nil {
		return fail(OpValidate, err)
	}

	// 2. Byte-stream inputs are staged into the private directory (FR-20).
	var staged *stagedFile

	if req.SourceReader != nil {
		sf, err := c.stage(ctx, req.SourceReader)
		if err != nil {
			return fail(OpStage, err)
		}

		staged = sf
	}

	defer func() {
		if err := staged.cleanup(); err != nil {
			c.log.WarnContext(context.Background(), "converter: staged input cleanup failed", "error", err)
		}
	}()

	tempFiles := make([]string, 0, 1)
	// exportHeld is the staging quota charged to the export temp file by the
	// export watchdog; it returns to the quota when the temp file is removed
	// or renamed away below.
	var exportHeld int64

	defer func() {
		cleanupTemp(tempFiles, c.log)
		c.temp.release(exportHeld)
	}()

	srcPath, err := c.sourcePath(req, staged)
	if err != nil {
		return fail(OpValidate, err)
	}

	// 3. Worker lease.
	worker, err := c.p.Acquire(ctx)
	if err != nil {
		return fail(OpAcquire, err)
	}

	res.Worker = worker.Endpoint()

	defer func() {
		if drained {
			c.p.Drain(worker)
		} else {
			c.p.Release(worker)
		}
	}()

	session, ok := worker.UnoSession()
	if !ok {
		return fail(OpAcquire, errors.New("converter: worker session is not backed by uno"))
	}

	// 4. The task binds the capability snapshot taken at acquisition (FR-04).
	caps := worker.Conn().Capabilities()
	if caps == nil {
		return fail(OpAcquire, errors.New("converter: worker has no capability snapshot"))
	}

	// 5. Temporary output beside the destination (same filesystem) or in the
	// private directory for writer-mode tasks.
	tmpOut, err := c.exportTemp(req)
	if err != nil {
		return fail(OpExport, err)
	}

	tempFiles = append(tempFiles, tmpOut)

	// 6. Load.
	srcURL, err := uno.FileURL(srcPath)
	if err != nil {
		return fail(OpLoad, err)
	}

	lprops, err := loadProps(req)
	if err != nil {
		return fail(OpLoad, err)
	}

	loadStart := time.Now()
	doc, err := session.LoadComponent(ctx, srcURL, lprops)
	res.LoadDuration = time.Since(loadStart)

	if err != nil {
		// A failed load of a container with structural encryption evidence
		// means the password is missing or wrong. ODF aborts with a null
		// reference; encrypted OOXML raises IllegalArgumentException
		// ("type detection aborted") — both must map to ENCRYPTED_DOCUMENT,
		// not IO/PROTOCOL (verified against 26.8.3.1). Without evidence the
		// office refused unrecognizable content, which is an IO failure.
		if sniffEncryptedEvidence(srcPath) {
			err = chainedError{sentinel: errEncryptedEvidence, cause: err}
		}

		c.m.loadFailed()
		return fail(OpLoad, err)
	}

	// The loaded document is released on every path from here on. Registered
	// before the close defer so LIFO order closes the document first, then
	// drops its remote reference (M1: task-local refs must not accumulate on a
	// long-lived worker session).
	defer func() { _ = doc.Release() }()

	// The loaded document is closed on every path from here on; close errors
	// never mask the original failure (AC-004).
	closed := false
	defer func() {
		if !closed {
			if cerr := closeDocument(doc, c.log); cerr != nil {
				c.log.WarnContext(context.Background(), "converter: document close failed during error path", "error", cerr)
			}
		}
	}()

	// 7. Filter resolution against the loaded document's services (FR-04:
	// load first, resolve second, so Writer/Calc/Impress PDF targets split
	// correctly).
	services, err := documentServices(ctx, doc)
	if err != nil {
		return fail(OpFilter, err)
	}

	filter, err := caps.ResolveFilter(services, res.Format, req.FilterName, req.AutoDetectFilter)
	if err != nil {
		return fail(OpFilter, err)
	}

	res.FilterName = filter.Name

	// 8. Export to the temporary output.
	dstURL, err := uno.FileURL(tmpOut)
	if err != nil {
		return fail(OpExport, err)
	}

	sprops, err := storeProps(filter.Name, req.FilterData)
	if err != nil {
		return fail(OpExport, err)
	}

	exportDispatched = true

	// LibreOffice writes the export remotely; the watchdog polls the temp file
	// and cancels exportCtx when it breaches MaxOutputSize or the staging quota,
	// so an amplified export aborts before filling the disk.
	exportCtx, cancelExport := context.WithCancel(ctx)
	watch := c.watchExport(exportCtx, cancelExport, tmpOut)

	exportStart := time.Now()
	err = storeToURL(exportCtx, doc, dstURL, sprops)
	res.ExportDuration = time.Since(exportStart)

	cancelExport()

	watched := <-watch
	exportHeld = watched.held

	if watched.err != nil {
		// The watchdog's breach is the real cause, not the ctx cancellation
		// storeToURL observed.
		err = watched.err
	}

	if err != nil {
		return fail(OpExport, err)
	}

	// 9. Close the document; a veto is retried a bounded number of times.
	if cerr := closeDocument(doc, c.log); cerr != nil {
		return fail(OpClose, cerr)
	}

	closed = true

	// 10. Output validation (FR-06).
	size, validated, err := c.validateOutput(tmpOut, formatKey(res.Format, filter))
	if err != nil {
		return fail(OpValidate, err)
	}

	res.Size = size
	res.OutputValidated = validated

	// 11. Finalize: atomic replace or stream out.
	if err := c.finalizeOutput(ctx, tmpOut, req.Destination, req.DestinationWriter); err != nil {
		return fail(OpFinalize, err)
	}

	// 12. Success. Staged input and (already renamed or copied) export temp
	// file disappear via the defers above.
	res.Duration = time.Since(start)
	res.Status = StatusSucceeded
	c.logResult(res)
	return res
}

// taskStatus maps a classified failure to the terminal Status. Unknown wins
// over Canceled/Failed from the storeToURL dispatch point on: even a ctx cancel may
// have left the remote export in effect. Deterministic failures (output
// invalid, IO, request-level codes) stay Failed at every stage.
func taskStatus(op string, exportDispatched bool, err *Error) Status {
	if err == nil {
		return StatusSucceeded
	}

	if exportDispatched && uncertainStage(op) && uncertainCode(err.Code) {
		return StatusUnknown
	}

	if errors.Is(err, context.Canceled) {
		return StatusCanceled
	}
	return StatusFailed
}

// uncertainStage lists the stages at or after the dispatched export where a
// transport-level failure leaves the remote outcome unknown.
func uncertainStage(op string) bool {
	switch op {
	case OpExport, OpClose, OpFinalize:
		return true
	default:
		return false
	}
}

// uncertainCode lists the categories that say nothing about whether the
// remote side completed its work. CodeIO and CodeOutputInvalid are excluded:
// they are deterministic failures.
func uncertainCode(code Code) bool {
	switch code {
	case CodeTimeout, CodeConnection, CodeProtocol, CodeCleanupFailed:
		return true
	default:
		return false
	}
}

// reusableFailure implements the FR-08 failure-closure table: a failure that
// says nothing about the worker's state returns it to idle immediately.
func reusableFailure(err *Error) bool {
	if err == nil {
		return false
	}

	switch err.Code {
	case CodeInvalidRequest, CodeUnsupportedFormat, CodeFilterNotFound,
		CodeAmbiguousFilter, CodeEncryptedDocument, CodeIO, CodeOutputInvalid:
		return true
	default:
		return false
	}
}

// validateRequest applies the request-level rules before any URP call
// (FR-03/FR-04/FR-12): format/filter presence, rule 2a, path/stream
// exclusivity, whitelist and input size.
func (c *Converter) validateRequest(req Request) error {
	if err := validatePropertyMaps(req); err != nil {
		return err
	}

	format := uno.NormalizeFormat(req.Format)

	if format == "" && req.FilterName == "" {
		return fmt.Errorf("%w: Format and FilterName are both empty", ErrInvalidRequest)
	}

	if !req.AutoDetectFilter && req.FilterName == "" {
		return fmt.Errorf(
			"%w: AutoDetectFilter is disabled without FilterName (set AutoDetectFilter: true or choose a FilterName)",
			ErrInvalidRequest,
		)
	}

	if (req.Source == "") == (req.SourceReader == nil) {
		return fmt.Errorf("%w: exactly one of Source or SourceReader is required", ErrInvalidRequest)
	}

	if (req.Destination == "") == (req.DestinationWriter == nil) {
		return fmt.Errorf("%w: exactly one of Destination or DestinationWriter is required", ErrInvalidRequest)
	}

	if req.Source != "" {
		if err := c.checkWhitelist(req.Source); err != nil {
			return err
		}

		if err := c.checkSourcePath(req.Source); err != nil {
			return err
		}
	}

	if req.Destination != "" {
		if err := c.checkWhitelist(req.Destination); err != nil {
			return err
		}
	}
	return nil
}

// formatKey picks the signature-table key: the normalized Format when given,
// otherwise the filter's only extension.
func formatKey(format string, filter uno.Filter) string {
	if format != "" {
		return format
	}

	if len(filter.Extensions) == 1 {
		return uno.NormalizeFormat(filter.Extensions[0])
	}
	return ""
}

// documentServices reads XServiceInfo.getSupportedServiceNames.
func documentServices(ctx context.Context, doc *uno.Object) ([]string, error) {
	si, err := doc.QueryInterface(ctx, uno.XServiceInfo)
	if err != nil {
		return nil, fmt.Errorf("uno: query XServiceInfo: %w", err)
	}

	defer func() { _ = si.Release() }()

	ret, _, err := si.Call(ctx, uno.GetSupportedServiceNames)
	if err != nil {
		return nil, fmt.Errorf("uno: getSupportedServiceNames: %w", err)
	}

	seq, ok := ret.([]any)
	if !ok {
		return nil, fmt.Errorf("uno: getSupportedServiceNames returned %T, want a sequence", ret)
	}

	services := make([]string, 0, len(seq))
	for _, v := range seq {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("uno: service names contain %T, want string", v)
		}

		services = append(services, s)
	}
	return services, nil
}

// storeToURL exports through XStorable.
func storeToURL(ctx context.Context, doc *uno.Object, url string, props []any) error {
	storable, err := doc.QueryInterface(ctx, uno.XStorable)
	if err != nil {
		return fmt.Errorf("uno: query XStorable: %w", err)
	}

	defer func() { _ = storable.Release() }()

	if _, _, err := storable.Call(ctx, uno.StoreToURL, url, props); err != nil {
		return fmt.Errorf("uno: storeToURL %s: %w", url, err)
	}
	return nil
}

// closeDocument closes through XCloseable with bounded veto retries (FR-05 /
// AC-024). It uses a fresh deadline so cleanups still run after the task
// deadline expired.
func closeDocument(doc *uno.Object, log *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	closeable, err := doc.QueryInterface(ctx, uno.XCloseable)
	if err != nil {
		return fmt.Errorf("uno: query XCloseable: %w", err)
	}

	defer func() { _ = closeable.Release() }()

	for attempt := 0; ; attempt++ {
		_, _, err := closeable.Call(ctx, uno.Close, false)
		if err == nil {
			return nil
		}

		if !isRemoteException(err, "com.sun.star.util.CloseVetoException") || attempt == closeRetryAttempts-1 {
			return fmt.Errorf("uno: close: %w", err)
		}

		log.WarnContext(ctx, "converter: close vetoed, retrying",
			"attempt", attempt+1, "error", err)

		select {
		case <-ctx.Done():
			return fmt.Errorf("uno: close: %w", ctx.Err())
		case <-time.After(closeRetryInterval):
		}
	}
}

// cleanupTemp removes the listed files and logs failures; cleanup errors must
// never mask the task result (FR-05).
func cleanupTemp(paths []string, log *slog.Logger) {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.WarnContext(context.Background(), "converter: temp file cleanup failed",
				"path", path, "error", err)
		}
	}
}

// logResult emits the FR-15 observable fields.
func (c *Converter) logResult(res Result) {
	if res.Err == nil {
		c.log.InfoContext(context.Background(), "converter: converted",
			"op", "convert",
			"source", res.Source,
			"destination", res.Destination,
			"filter", res.FilterName,
			"duration", res.Duration,
			"error_code", "",
			"task_status", res.Status.String(),
		)
		return
	}

	var cerr *Error
	if !errors.As(res.Err, &cerr) {
		cerr = &Error{Op: OpCleanup, Code: CodeInternal, Err: res.Err}
	}

	c.log.InfoContext(context.Background(), "converter: conversion failed",
		"op", cerr.Op,
		"source", res.Source,
		"destination", res.Destination,
		"filter", res.FilterName,
		"duration", res.Duration,
		"error_code", cerr.Code,
		"error", res.Err,
		"task_status", res.Status.String(),
	)
}
