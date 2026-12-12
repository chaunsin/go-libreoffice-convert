// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	workerpkg "github.com/chaunsin/go-libreoffice-convert/internal/worker"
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

// convert runs one attempt on a worker. Every failure path releases the
// worker (drained — v1.0 arbitration lets the health checker decide reuse,
// spec §2.5) and removes all temporary files it created.
func (c *Converter) convert(ctx context.Context, req Request, worker *workerpkg.Worker) Result {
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

	defer func() {
		if worker == nil {
			return
		}

		if drained {
			c.p.Drain(worker)
		} else {
			c.p.Release(worker)
		}
	}()

	// exportDispatched flips right before storeToURL is sent; failures from
	// that point on may have taken effect remotely (StatusUnknown).
	exportDispatched := false

	fail := func(op string, err error) Result {
		res.Duration = time.Since(start)

		classified := classify(op, req.Source, err)
		res.Err = classified
		res.Status = taskStatus(op, exportDispatched, classified)
		drained = !classified.IsReusable()

		c.logResult(res)
		return res
	}

	// 1. Request validation happens before any URP traffic (AC-018). The source
	// pin is carried through to the pre-load re-check (B2 read-side TOCTOU).
	srcRef, err := c.validateRequestWithSource(req)
	if err != nil {
		return fail(OpValidate, err)
	}

	// 2. Byte-stream inputs are staged into the private directory (FR-20).
	var (
		staged      *stagedFile
		directInput []byte
	)

	direct := req.DirectStream || c.opts.TransferFiles

	if req.SourceReader != nil || direct {
		if stageErr := c.temp.acquireStageTurn(ctx); stageErr != nil {
			return fail(OpStage, stageErr)
		}
		defer func() { <-c.temp.stageTurn }()

		if direct {
			directInput, err = c.readTransferInput(ctx, req.SourceReader, srcRef)
		} else {
			staged, err = c.stage(ctx, req.SourceReader)
		}

		if err != nil {
			return fail(OpStage, err)
		}
	}

	defer func() {
		if cleanupErr := staged.cleanup(); cleanupErr != nil && c.log != nil {
			c.log.WarnContext(context.Background(), "converter: staged input cleanup failed", "error", cleanupErr)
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

	// 3. Worker lease.
	if worker == nil {
		worker, err = c.p.Acquire(ctx)
		if err != nil {
			return fail(OpAcquire, err)
		}
	}

	res.Worker = worker.Endpoint()

	session, ok := worker.UnoSession()
	if !ok {
		return fail(OpAcquire, errors.New("converter: worker session is not backed by uno"))
	}

	if raw := session.RawConn(); raw != nil && c.opts.Retry.MaxAttempts > 0 && !direct &&
		req.SourceReader == nil && req.DestinationWriter == nil {
		if connectionErr := raw.TerminalError(); connectionErr != nil {
			failed := fail(OpAcquire, connectionErr)
			failed.retryBeforeDispatch = errors.Is(failed.Err, ErrConnection)
			return failed
		}
	}

	// 4. The task binds the capability snapshot taken at acquisition (FR-04).
	caps := worker.Conn().Capabilities()
	if caps == nil {
		return fail(OpAcquire, errors.New("converter: worker has no capability snapshot"))
	}

	// 5. Temporary output beside the destination (same filesystem) or in the
	// private directory for writer-mode tasks.
	var (
		tmpOut    string
		streamOut *uno.OutputStream
	)

	switch {
	case req.ExtractText:
		// Text extraction shares the load and cleanup path with conversion.
	case direct:
		limit := c.temp.quota
		if outputCap := c.opts.Limits.MaxOutputSize; outputCap > 0 {
			limit = min(limit, outputCap)
		}

		streamOut = uno.NewOutputStream(limit)
	default:
		tmpOut, err = c.exportTemp(req)
		if err != nil {
			return fail(OpExport, err)
		}

		tempFiles = append(tempFiles, tmpOut)
	}

	// 6. Load. If a policy is injected (request-level overrides config-level),
	// export a fresh XInteractionHandler for this task and pass its OID in the
	// MediaDescriptor. No policy → no export → v1.0 behavior (AC-036).
	policy := req.InteractionHandler
	if policy == nil {
		policy = c.opts.InteractionHandler
	}

	var handler *interaction.Interaction

	handlerOID := ""

	if policy != nil {
		if raw := session.RawConn(); raw != nil {
			handler = interaction.NewInteraction(ctx, raw, interaction.PolicyFunc(func(ctx context.Context, event interaction.Event) interaction.Response {
				if event.Type == uno.NameClashResolveRequest.Name && !req.Overwrite {
					return interaction.Response{Choice: interaction.ChoiceAbort}
				}
				return policy.Handle(ctx, event)
			}), c.log)

			handlerOID, err = session.Export(handler)
			if err != nil {
				return fail(OpLoad, fmt.Errorf("converter: export interaction handler: %w", err))
			}
			// Unexport then stop the worker on every path, before the worker is
			// returned to the pool or reconnected (SPEC §5.3 / R7).
			defer func() {
				session.Unexport(handlerOID)
				handler.Close()
			}()
		}
	}

	lprops, err := loadProps(req)
	if err != nil {
		return fail(OpLoad, err)
	}

	lprops = withInteractionHandler(lprops, handlerOID)

	// Resolve and re-verify the source as the last step before handing the
	// file:// URL to LibreOffice. This minimizes the B2 read-side TOCTOU window:
	// between validateRequest and here the worker was acquired, the export temp
	// created and the interaction handler exported — all potential swap points.
	srcURL := directStreamURL

	var srcPath string

	if direct {
		oid, exportErr := session.Export(uno.NewInputStream(directInput))
		if exportErr != nil {
			return fail(OpLoad, exportErr)
		}
		defer session.Unexport(oid)

		lprops = append(lprops, streamProperty("InputStream", oid, uno.XInputStream))
	} else {
		srcPath, err = c.sourcePath(staged, srcRef)
		if err != nil {
			return fail(OpValidate, err)
		}

		srcURL, err = c.fileURL(srcPath)
		if err != nil {
			return fail(OpLoad, err)
		}
	}

	loadStart := time.Now()
	doc, err := session.LoadComponent(ctx, srcURL, lprops)
	res.LoadDuration = time.Since(loadStart)

	if err != nil {
		// M6c: classify a failed load from the interaction evidence rather than
		// the container's OLE magic. Only a "fuzzy" failure consults evidence;
		// ctx/connection faults keep their own class (SPEC §5.1(2), R2).
		err = c.classifyLoadFailure(err, srcPath, handler)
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
			if cerr := closeDocument(doc, c.log); cerr != nil && c.log != nil {
				c.log.WarnContext(context.Background(), "converter: document close failed during error path", "error", cerr)
			}
		}
	}()

	if req.ExtractText {
		limit := int64(16 << 20)
		if outputCap := c.opts.Limits.MaxOutputSize; outputCap > 0 {
			limit = min(limit, outputCap)
		}

		sections, readErr := doc.ExtractText(ctx, limit)
		if readErr != nil {
			switch {
			case errors.Is(readErr, uno.ErrTextLimit):
				readErr = errors.Join(ErrOutputInvalid, readErr)
			case errors.Is(readErr, uno.ErrUnsupportedInterface):
				readErr = errors.Join(ErrUnsupportedFormat, readErr)
			}
			return fail(OpLoad, readErr)
		}

		if closeErr := closeDocument(doc, c.log); closeErr != nil {
			return fail(OpClose, closeErr)
		}

		closed = true
		res.Text = sections
		res.Duration = time.Since(start)
		res.Status = StatusSucceeded
		c.logResult(res)
		return res
	}

	// 7. Filter resolution (FR-04: load first, resolve second).
	filter, op, err := c.resolveFilter(ctx, doc, caps, session, srcPath, srcRef, req, res.Format)
	if err != nil {
		return fail(op, err)
	}

	res.FilterName = filter.Name

	// 8. Export to the temporary output.
	sprops, err := storeProps(filter.Name, req.FilterData, req.StoreOptions)
	if err != nil {
		return fail(OpExport, err)
	}

	sprops = withInteractionHandler(sprops, handlerOID)

	var directOutput []byte

	if direct {
		oid, exportErr := session.Export(streamOut)
		if exportErr != nil {
			return fail(OpExport, exportErr)
		}
		defer session.Unexport(oid)

		sprops = append(sprops, streamProperty("OutputStream", oid, uno.XOutputStream))
		exportDispatched = true
		exportStart := time.Now()
		err = storeToURL(ctx, doc, directStreamURL, sprops)
		res.ExportDuration = time.Since(exportStart)
		c.m.exported(res.ExportDuration)

		var sinkErr error

		directOutput, sinkErr = streamOut.Result()
		if sinkErr != nil {
			err = errors.Join(ErrOutputInvalid, sinkErr)
		}
	} else {
		dstURL, urlErr := c.fileURL(tmpOut)
		if urlErr != nil {
			return fail(OpExport, urlErr)
		}

		exportDispatched = true
		res.ExportDuration, exportHeld, err = c.exportWithWatchdog(ctx, doc, dstURL, sprops, tmpOut)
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
	format := formatKey(res.Format, filter)
	if direct {
		res.Size, res.OutputValidated, err = validateDirectOutput(directOutput, format)
	} else {
		res.Size, res.OutputValidated, err = c.validateOutput(tmpOut, format)
	}

	if err != nil {
		return fail(OpValidate, err)
	}

	// 11. Finalize: atomic replace or stream out.
	if direct {
		err = c.publishTransferOutput(ctx, req, srcRef, directOutput)
	} else {
		err = c.finalizeOutput(ctx, tmpOut, req.Destination, req.DestinationWriter, req.Overwrite, srcRef)
	}

	if err != nil {
		return fail(OpFinalize, err)
	}

	// 12. Success. Staged input and (already renamed or copied) export temp
	// file disappear via the defers above.
	res.Duration = time.Since(start)
	res.Status = StatusSucceeded
	c.logResult(res)
	return res
}

// resolveFilter resolves the export filter for the loaded document (FR-04).
// A cache hit reuses the class-scoped service-name list; a miss uses the
// authoritative list from the loaded document and drops any entry whose
// document family disagrees with the class hint so a wrong mapping cannot
// poison later tasks (C7).
func (c *Converter) resolveFilter(
	ctx context.Context,
	doc *uno.Object,
	caps *uno.Capabilities,
	session *uno.Session,
	srcPath string,
	srcRef *sourceRef,
	req Request,
	format string,
) (uno.Filter, string, error) {
	// container.Classify reopens srcPath by name, so re-verify the validation
	// pin first: a swap after LoadComponent must not feed a wrong hint into the
	// connection-scoped service cache (B2 read-side TOCTOU).
	if srcRef != nil {
		if verr := c.verifySource(srcRef); verr != nil {
			return uno.Filter{}, OpValidate, verr
		}
	}

	// Any custom LoadOptions can change the document type LibreOffice loads
	// from the same bytes (e.g. LoadOptions.FilterName forces a different
	// document service family), so the content-class hint no longer describes
	// the loaded document and a cache hit could return the wrong service
	// family. Skip the disk sniff completely on this rare path and query the
	// loaded document directly without caching.
	hint := ""
	if len(req.LoadOptions) == 0 {
		hint = string(container.Classify(srcPath))
	}

	services, fromCache, err := session.ServiceNames(ctx, doc, hint)
	if err != nil {
		return uno.Filter{}, OpFilter, err
	}

	if !fromCache {
		// ServiceNames caches its authoritative answer under hint on a miss.
		// If the hint and the loaded document disagree on the document family,
		// discard that entry now; this task still uses the authoritative
		// services, but later tasks must re-query instead of silently choosing
		// a filter from the wrong family. Unknown families are not flagged.
		if hf, sf := hintFamily(hint), serviceFamily(services); hf != "" && sf != "" && hf != sf {
			session.InvalidateServiceCache(hint)
		}
	}

	filter, err := caps.ResolveFilter(services, format, req.FilterName, req.AutoDetectFilter)
	if err != nil && fromCache {
		// A stale/misclassified cache entry must not change behavior: invalidate
		// and redo resolution from the authoritative loaded document once.
		session.InvalidateServiceCache(hint)

		services, serviceErr := doc.SupportedServiceNames(ctx)
		if serviceErr != nil {
			return uno.Filter{}, OpFilter, serviceErr
		}

		filter, err = caps.ResolveFilter(services, format, req.FilterName, req.AutoDetectFilter)
	}

	if err != nil {
		return uno.Filter{}, OpFilter, err
	}
	return filter, "", nil
}

// exportWithWatchdog writes the loaded document to tmpOut while watchExport
// polls its growth and cancels exportCtx if MaxOutputSize or the staging quota
// is exceeded.
func (c *Converter) exportWithWatchdog(
	ctx context.Context,
	doc *uno.Object,
	dstURL string,
	sprops []any,
	tmpOut string,
) (time.Duration, int64, error) {
	// Cancel only this export call when the watchdog trips, leaving the
	// caller's ctx intact so we can still distinguish a watchdog breach from
	// a caller deadline.
	exportCtx, cancelExport := context.WithCancel(ctx)
	watch := c.watchExport(exportCtx, cancelExport, tmpOut)

	exportStart := time.Now()
	err := storeToURL(exportCtx, doc, dstURL, sprops)
	duration := time.Since(exportStart)
	c.m.exported(duration)

	cancelExport()

	watched := <-watch
	if watched.err != nil {
		// The watchdog's breach is the real cause, not the ctx cancellation
		// storeToURL observed.
		err = watched.err
	}
	// A short export can finish before the first poll. Charge its final size
	// while the export file is still live. The normal validation step handles
	// missing files and output size/signature errors.
	if err == nil {
		if info, statErr := os.Stat(tmpOut); statErr == nil && info.Size() > watched.held {
			if limit := c.opts.Limits.MaxOutputSize; limit > 0 && info.Size() > limit {
				err = fmt.Errorf("%w: output exceeds %d bytes", ErrOutputInvalid, limit)
			} else if c.temp.reserveNow(info.Size() - watched.held) {
				watched.held = info.Size()
			} else {
				err = fmt.Errorf("%w: export temp needs %d bytes, staging quota is %d", ErrIO, info.Size(), c.temp.quota)
			}
		}
	}
	return duration, watched.held, err
}

// classifyLoadFailure applies the M6c three-state evidence decision (SPEC
// §5.1(2)). Only a "fuzzy" load failure — a null reference or a load-stage
// exception — consults interaction evidence; explicit ctx/connection faults and
// already-recognized password requests keep their own classification (R2).
func (c *Converter) classifyLoadFailure(err error, srcPath string, handler *interaction.Interaction) error {
	if isExplicitLoadFault(err) {
		return err
	}

	if handler != nil {
		ev, _ := handler.Evidence()
		switch ev {
		case interaction.EvidenceWrongPassword:
			return chainedError{sentinel: ErrWrongPassword, cause: err}
		case interaction.EvidenceEncrypted:
			return chainedError{sentinel: errEncryptedEvidence, cause: err}
		case interaction.EvidenceNone:
			// No interaction evidence: fall through to the bounded probe below.
		}
	}

	// No evidence from the channel: fall back to the bounded container probe.
	// This is the degradation path when the runtime cannot negotiate exports.
	if container.ProbeEncrypted(srcPath) {
		return chainedError{sentinel: errEncryptedEvidence, cause: err}
	}
	return err
}

// isExplicitLoadFault reports errors that must NOT be reclassified as an
// encryption/password failure: caller cancellation, deadline, connection
// loss, or a password exception already recognized by codeOf (R2 layer 1).
func isExplicitLoadFault(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}

	if isPasswordRequest(err) {
		return true
	}

	if errors.Is(err, workerpkg.ErrClosed) || errors.Is(err, urp.ErrClosed) || errors.Is(err, urp.ErrProtocol) {
		return true
	}

	if isRemoteException(err, "com.sun.star.lang.DisposedException") {
		return true
	}

	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

// taskStatus maps a classified failure to the terminal Status. Unknown wins
// over Canceled/Failed from the storeToURL dispatch point on: even a ctx cancel may
// have left the remote export in effect. Deterministic failures (output
// invalid, IO, request-level codes) stay Failed at every stage.
func taskStatus(op string, exportDispatched bool, err *Error) Status {
	if err == nil {
		return StatusSucceeded
	}

	if exportDispatched && uncertainStage(op) && err.Code.IsUncertain() {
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

// validateRequestWithSource applies the request-level rules before any URP call
// (FR-03/FR-04/FR-12) and captures the source identity pin. For path-mode
// sources the returned sourceRef is threaded to sourcePath and re-verified
// immediately before the load; for byte-stream sources it is nil.
func (c *Converter) validateRequestWithSource(req Request) (*sourceRef, error) {
	if req.DirectStream && (req.SourceReader == nil || req.DestinationWriter == nil) {
		return nil, fmt.Errorf("%w: direct streaming requires both a source reader and a destination writer", ErrInvalidRequest)
	}

	if err := ValidatePropertyMaps(req); err != nil {
		return nil, err
	}

	format := uno.NormalizeFormat(req.Format)

	if !req.ExtractText && format == "" && req.FilterName == "" {
		return nil, fmt.Errorf("%w: Format and FilterName are both empty", ErrInvalidRequest)
	}

	if !req.ExtractText && !req.AutoDetectFilter && req.FilterName == "" {
		return nil, fmt.Errorf(
			"%w: AutoDetectFilter is disabled without FilterName (set AutoDetectFilter: true or choose a FilterName)",
			ErrInvalidRequest,
		)
	}

	if (req.Source == "") == (req.SourceReader == nil) {
		return nil, fmt.Errorf("%w: exactly one of Source or SourceReader is required", ErrInvalidRequest)
	}

	if !req.ExtractText && (req.Destination == "") == (req.DestinationWriter == nil) {
		return nil, fmt.Errorf("%w: exactly one of Destination or DestinationWriter is required", ErrInvalidRequest)
	}

	// Resolve both paths once and operate on the canonical form: the whitelist
	// is enforced on the resolved path and the size/existence check stats it, so
	// a symlink swapped after validation cannot redirect the read (C-L5 read
	// side, mirroring the write side in staging/output).
	var (
		srcResolved, dstResolved string
		srcRef                   *sourceRef
	)

	if req.Source != "" {
		src, err := c.resolveWhitelisted(req.Source)
		if err != nil {
			return nil, err
		}

		info, err := c.checkSourcePath(src)
		if err != nil {
			return nil, err
		}

		srcResolved = src
		srcRef = &sourceRef{path: src, info: info}
	}

	if req.Destination != "" {
		dst, err := c.resolveWhitelisted(req.Destination)
		if err != nil {
			return nil, err
		}

		if err := refuseExistingDest(dst, req.Overwrite); err != nil {
			return nil, err
		}

		dstResolved = dst
	}

	// A path-mode source and destination must not refer to the same file: the
	// export replaces the destination atomically, which would otherwise destroy
	// the source. os.SameFile catches hard links and symlinks to one inode; the
	// canonical-path fallback catches a destination about to be created at the
	// source's location.
	if srcResolved != "" && dstResolved != "" {
		same, err := sameFileOrPath(srcResolved, dstResolved)
		if err != nil {
			return nil, err
		}

		if same {
			return nil, fmt.Errorf("%w: source and destination refer to the same file %q", ErrInvalidRequest, req.Source)
		}
	}

	return srcRef, nil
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

		if log != nil {
			log.WarnContext(ctx, "converter: close vetoed, retrying",
				"attempt", attempt+1, "error", err)
		}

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
			if log != nil {
				log.WarnContext(context.Background(), "converter: temp file cleanup failed",
					"path", path, "error", err)
			}
		}
	}
}

// logResult emits the FR-15 observable fields. Success is Debug so a busy
// batch does not flood Info; failures are Warn so they stand out in log
// aggregation (D11). Result/Metrics still carry the same success information.
func (c *Converter) logResult(res Result) {
	if c.log == nil {
		return
	}

	if res.Err == nil {
		c.log.DebugContext(context.Background(), "converter: converted",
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

	cerr, ok := errors.AsType[*Error](res.Err)
	if !ok || cerr == nil {
		cerr = &Error{Op: OpCleanup, Code: CodeInternal, Err: res.Err}
	}

	c.log.WarnContext(context.Background(), "converter: conversion failed",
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

// Document families shared by content-class hints and UNO service-name lists.
// They are deliberately coarse: only the three families with distinct PDF
// export filters matter for filter resolution.
const (
	familyText         = "text"
	familySpreadsheet  = "spreadsheet"
	familyPresentation = "presentation"
)

// UNO document service strings that identify a family in an authoritative
// getSupportedServiceNames reply (JODConverter's service-name mapping).
const (
	serviceTextDocument         = "com.sun.star.text.TextDocument"
	serviceGenericTextDocument  = "com.sun.star.text.GenericTextDocument"
	serviceSpreadsheetDocument  = "com.sun.star.sheet.SpreadsheetDocument"
	servicePresentationDocument = "com.sun.star.presentation.PresentationDocument"
)

// hintFamily maps a content-class hint to its document family. Only the hint's
// suffix carries class information ("odf:text", "ooxml:word", "ole:excel", ...).
// An empty or unrecognized hint yields "" so callers can skip consistency
// checks instead of rejecting a document they cannot classify.
func hintFamily(hint string) string {
	switch {
	case strings.HasSuffix(hint, ":text"), strings.HasSuffix(hint, ":word"):
		return familyText
	case strings.HasSuffix(hint, ":spreadsheet"), strings.HasSuffix(hint, ":excel"):
		return familySpreadsheet
	case strings.HasSuffix(hint, ":presentation"), strings.HasSuffix(hint, ":powerpoint"), strings.HasSuffix(hint, ":ppt"):
		return familyPresentation
	default:
		return ""
	}
}

// serviceFamily maps an authoritative UNO service-name list to the document
// family it describes. The specific TextDocument marker wins over the more
// generic GenericTextDocument marker (JODConverter precedence); an
// unrecognized list yields "" so a service set without a known document marker
// is not treated as a mismatch.
func serviceFamily(services []string) string {
	switch {
	case slices.Contains(services, serviceTextDocument), slices.Contains(services, serviceGenericTextDocument):
		return familyText
	case slices.Contains(services, serviceSpreadsheetDocument):
		return familySpreadsheet
	case slices.Contains(services, servicePresentationDocument):
		return familyPresentation
	default:
		return ""
	}
}
