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
	"path/filepath"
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
	// maxExtractTextBytes caps the text ExtractText returns at 16MiB
	// (docs/sdk-guide.md §11). A smaller Limits.MaxOutputSize lowers it.
	maxExtractTextBytes int64 = 16 << 20
)

// A conversion owns the files and output of one attempt. It never outlives
// the worker lease or carries state into a retry.
type conversion struct {
	converter *Converter
	req       Request
	result    Result
	direct    bool

	source *sourceRef
	staged *stagedFile

	outputPath   string
	outputData   []byte
	outputHeld   int64
	outputFormat string
	dispatched   bool // storeToURL may have had effects even when it returns an error
	drainWorker  bool // a failed document close can accompany a reusable request error
}

// convert owns the lease, error classification and logging for one attempt.
// A retry can enter with a replacement worker already leased.
func (c *Converter) convert(ctx context.Context, req Request, worker *workerpkg.Worker) Result {
	start := time.Now()
	task := conversion{
		converter: c,
		req:       req,
		direct:    req.DirectStream || c.opts.TransferFiles,
		result:    Result{Source: req.Source, Destination: req.Destination, Format: uno.NormalizeFormat(req.Format)},
	}
	res := &task.result

	defer func() {
		if worker == nil {
			return
		}

		if task.drainWorker {
			c.p.Drain(worker)
		} else {
			c.p.Release(worker)
		}
	}()

	fail := func(op string, err error) Result {
		classified := classify(op, req.Source, err)
		res.Duration = time.Since(start)
		res.Err = classified
		res.Status = classified.taskStatus(task.dispatched)
		task.drainWorker = task.drainWorker || !classified.IsReusable()

		c.logResult(res)
		return *res
	}

	var (
		resolvedFormat string
		err            error
	)

	task.source, resolvedFormat, err = c.validateRequestWithSource(req)
	if err != nil {
		return fail(OpValidate, err)
	}

	if resolvedFormat != "" {
		req.Format = resolvedFormat
		task.req.Format = resolvedFormat
		res.Format = resolvedFormat
	}

	if req.SourceReader != nil && !task.direct {
		task.staged, err = c.stage(ctx, req.SourceReader, !req.ExtractText)
		if err != nil {
			return fail(OpStage, err)
		}
		defer task.releaseInput()
	}

	if worker == nil {
		worker, err = c.p.Acquire(ctx)
		if err != nil {
			return fail(OpAcquire, err)
		}
	}

	res.Worker = worker.Endpoint()

	caps := worker.Conn().Capabilities()
	if caps == nil {
		return fail(OpAcquire, errors.New("converter: worker has no capability snapshot"))
	}
	// A later reconnect or refresh must not change this attempt's identity.
	rt := caps.Runtime()
	res.Version, res.BuildID = rt.Version, rt.BuildID

	session, ok := worker.UnoSession()
	if !ok || session == nil {
		return fail(OpAcquire, errors.New("converter: worker session is not backed by uno"))
	}

	if raw := session.RawConn(); raw != nil && c.opts.Retry.MaxAttempts > 0 && !task.direct &&
		req.SourceReader == nil && req.DestinationWriter == nil {
		if connectionErr := raw.TerminalError(); connectionErr != nil {
			failed := fail(OpAcquire, connectionErr)
			failed.retryBeforeDispatch = errors.Is(failed.Err, ErrConnection)
			return failed
		}
	}

	if !task.direct && !req.ExtractText {
		task.outputPath, err = c.exportTemp(req)
		if err != nil {
			return fail(OpExport, err)
		}
		defer func() {
			cleanupTemp([]string{task.outputPath}, c.log)
			c.temp.release(task.outputHeld)
		}()
	}

	if op, docErr := task.processDocument(ctx, session, caps); docErr != nil {
		return fail(op, docErr)
	}

	if !req.ExtractText {
		// A slow Writer should hold neither the input nor UNO callbacks.
		task.releaseInput()

		if op, publishErr := task.publish(ctx); publishErr != nil {
			return fail(op, publishErr)
		}
	}

	res.Duration = time.Since(start)
	res.Status = StatusSucceeded
	c.logResult(res)
	return *res
}

func (t *conversion) releaseInput() {
	if err := t.staged.cleanup(); err != nil {
		if log := t.converter.log; log != nil {
			log.WarnContext(context.Background(), "converter: staged input cleanup failed", "error", err)
		}
		return
	}

	t.staged = nil
}

// processDocument binds the request callbacks to the loaded document. Both
// extraction and conversion must close it before publishing a result.
func (t *conversion) processDocument(ctx context.Context, session *uno.Session, caps *uno.Capabilities) (string, error) {
	c := t.converter

	props, err := loadProps(t.req)
	if err != nil {
		return OpLoad, err
	}

	var srcPath string

	url := directStreamURL

	if t.direct {
		data, readErr := c.readTransferInput(ctx, t.req.SourceReader, t.source)
		if readErr != nil {
			return OpStage, readErr
		}

		oid, exportErr := session.Export(uno.NewInputStream(data))
		if exportErr != nil {
			return OpLoad, exportErr
		}
		defer session.Unexport(oid)

		props = append(props, streamProperty("InputStream", oid, uno.XInputStream))
	}

	handler, handlerOID, err := t.exportInteraction(ctx, session)
	if err != nil {
		return OpLoad, err
	}

	if handler != nil {
		defer handler.Close()
		defer session.Unexport(handlerOID)

		props = withInteractionHandler(props, handlerOID)
	}

	if !t.direct {
		// Re-check the source identity immediately before load (B2).
		srcPath, err = c.sourcePath(t.staged, t.source)
		if err != nil {
			return OpValidate, err
		}

		url, err = c.fileURL(srcPath)
		if err != nil {
			return OpLoad, err
		}
	}

	loadStart := time.Now()

	doc, err := session.LoadComponent(ctx, url, props)
	t.result.LoadDuration = time.Since(loadStart)

	if err != nil {
		c.m.loadFailed()
		return OpLoad, c.classifyLoadFailure(err, srcPath, handler)
	}

	defer func() { _ = doc.Release() }()

	var op string
	if t.req.ExtractText {
		op = OpLoad
		err = t.extractText(ctx, doc)
	} else {
		op, err = t.exportDocument(ctx, session, caps, doc, srcPath, handlerOID)
	}
	// Close has an independent cleanup deadline. Preserve the primary error
	// when cleanup also fails (FR-05), and never publish an unclosed export.
	if closeErr := closeDocument(doc, c.log); closeErr != nil {
		t.drainWorker = true
		if err == nil {
			t.result.Text = nil
			return OpClose, closeErr
		}

		if c.log != nil {
			c.log.WarnContext(context.Background(), "converter: document close failed during error path", "error", closeErr)
		}
	}
	return op, err
}

func (t *conversion) exportInteraction(ctx context.Context, session *uno.Session) (*interaction.Interaction, string, error) {
	policy := t.req.InteractionHandler
	if policy == nil {
		policy = t.converter.opts.InteractionHandler
	}

	raw := session.RawConn()
	if policy == nil || raw == nil {
		return nil, "", nil
	}

	overwrite := t.req.Overwrite
	handler := interaction.NewInteraction(ctx, raw, interaction.PolicyFunc(func(ctx context.Context, event interaction.Event) interaction.Response {
		if event.Type == uno.NameClashResolveRequest.Name && !overwrite {
			return interaction.Response{Choice: interaction.ChoiceAbort}
		}
		return policy.Handle(ctx, event)
	}), t.converter.log)

	oid, err := session.Export(handler)
	if err != nil {
		handler.Close()
		return nil, "", fmt.Errorf("converter: export interaction handler: %w", err)
	}
	return handler, oid, nil
}

func (t *conversion) extractText(ctx context.Context, doc *uno.Object) error {
	limit := maxExtractTextBytes
	if outputCap := t.converter.opts.Limits.MaxOutputSize; outputCap > 0 {
		limit = min(limit, outputCap)
	}

	sections, err := doc.ExtractText(ctx, limit)
	switch {
	case errors.Is(err, uno.ErrTextLimit):
		return errors.Join(ErrOutputInvalid, err)
	case errors.Is(err, uno.ErrUnsupportedInterface):
		return errors.Join(ErrUnsupportedFormat, err)
	case err != nil:
		return err
	}

	t.result.Text = sections
	return nil
}

func (t *conversion) exportDocument(ctx context.Context, session *uno.Session, caps *uno.Capabilities, doc *uno.Object, srcPath, handlerOID string) (string, error) {
	c := t.converter

	filter, op, err := c.resolveFilter(ctx, doc, caps, session, srcPath, t.source, t.req, t.result.Format)
	if err != nil {
		return op, err
	}

	t.result.FilterName = filter.Name
	t.outputFormat = formatKey(t.result.Format, filter)

	props, err := storeProps(filter.Name, t.req.FilterData, t.req.StoreOptions)
	if err != nil {
		return OpExport, err
	}

	props = withInteractionHandler(props, handlerOID)
	if t.direct {
		return OpExport, t.exportStream(ctx, session, doc, props)
	}

	url, err := c.fileURL(t.outputPath)
	if err != nil {
		return OpExport, err
	}

	reserved, err := c.reserveExport(ctx, t.staged)
	if err != nil {
		return OpExport, err
	}

	t.dispatched = true
	t.result.ExportDuration, t.outputHeld, err = c.exportWithWatchdog(ctx, doc, url, props, t.outputPath, reserved)
	return OpExport, err
}

func (t *conversion) exportStream(ctx context.Context, session *uno.Session, doc *uno.Object, props []any) error {
	out := uno.NewOutputStream(t.converter.outputLimit())

	oid, err := session.Export(out)
	if err != nil {
		return err
	}
	defer session.Unexport(oid)

	props = append(props, streamProperty("OutputStream", oid, uno.XOutputStream))
	t.dispatched = true
	start := time.Now()
	err = storeToURL(ctx, doc, directStreamURL, props)
	t.result.ExportDuration = time.Since(start)
	t.converter.m.exported(t.result.ExportDuration)

	data, sinkErr := out.Result()
	if sinkErr != nil {
		return errors.Join(ErrOutputInvalid, sinkErr)
	}

	t.outputData = data
	return err
}

func (t *conversion) publish(ctx context.Context) (string, error) {
	c, res := t.converter, &t.result

	var err error
	if t.direct {
		res.Size, res.OutputValidated, err = validateDirectOutput(t.outputData, t.outputFormat)
	} else {
		res.Size, res.OutputValidated, err = c.validateOutput(t.outputPath, t.outputFormat)
	}

	if err != nil {
		return OpValidate, err
	}

	if err := ctx.Err(); err != nil {
		return OpFinalize, err
	}

	if t.direct {
		return OpFinalize, c.publishTransferOutput(ctx, t.req, t.source, t.outputData)
	}
	return OpFinalize, c.finalizeOutput(ctx, t.outputPath, t.req.Destination, t.req.DestinationWriter, t.req.Overwrite, t.source)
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
	if srcPath != "" && len(req.LoadOptions) == 0 {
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
	reserved int64,
) (time.Duration, int64, error) {
	// Cancel only this export call when the watchdog trips, leaving the
	// caller's ctx intact so we can still distinguish a watchdog breach from
	// a caller deadline.
	exportCtx, cancelExport := context.WithCancel(ctx)
	watch := c.watchExport(exportCtx, cancelExport, tmpOut, reserved)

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
	// A short export can complete before the watchdog's first poll. Retain
	// reservations on failure until the task has removed the temporary file.
	if err != nil {
		return duration, max(reserved, watched.held), err
	}

	info, err := os.Stat(tmpOut)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Join(ErrOutputInvalid, err)
		}
		return duration, max(reserved, watched.held), fmt.Errorf("converter: stat export: %w", err)
	}

	held, err := c.accountExport(info.Size(), watched.held, reserved)
	if err != nil {
		return duration, max(reserved, held), err
	}
	// A filter may have truncated the file after the final watchdog poll.
	c.temp.release(max(reserved, held) - info.Size())
	return duration, info.Size(), nil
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
	if srcPath != "" && container.ProbeEncrypted(srcPath) {
		return chainedError{sentinel: errEncryptedEvidence, cause: err}
	}
	return err
}

// ResolveFormat resolves the target format when FilterName is not forcing a
// filter: an explicit format wins (normalized like uno.NormalizeFormat) and must
// agree with the destination file extension when both are present; otherwise
// the destination extension supplies it. A non-blank format that normalizes to
// empty (such as "." or "..") is rejected as invalid instead of falling back to
// the destination extension. Dotfiles (".hidden"), trailing dots ("out.") and
// trailing path separators ("dir.pdf/") have no extension. Returns
// ErrInvalidRequest on conflict, invalid format, or when neither a format nor
// an extension is available.
func ResolveFormat(format, destination string) (string, error) {
	trimmed := strings.TrimSpace(format)

	normalized := uno.NormalizeFormat(trimmed)
	if trimmed != "" && normalized == "" {
		return "", fmt.Errorf("%w: invalid OutputFormat %q", ErrInvalidRequest, format)
	}

	ext := ""

	if destination != "" && !strings.HasSuffix(destination, "/") && !strings.HasSuffix(destination, "\\") {
		base := filepath.Base(destination)
		if raw := filepath.Ext(base); raw != "" && raw != base {
			ext = uno.NormalizeFormat(raw)
		}
	}

	if normalized != "" {
		if ext != "" && ext != normalized {
			return "", fmt.Errorf(
				"%w: OutputFormat %q conflicts with OutputPath extension %q (omit OutputFormat to infer it from OutputPath, or use FilterName)",
				ErrInvalidRequest, normalized, ext,
			)
		}
		return normalized, nil
	}

	if ext == "" {
		if destination == "" {
			return "", fmt.Errorf("%w: OutputFormat or FilterName is required with DestinationWriter stream output", ErrInvalidRequest)
		}
		return "", fmt.Errorf("%w: OutputFormat or FilterName is required when OutputPath has no file extension", ErrInvalidRequest)
	}
	return ext, nil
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
func (e *Error) taskStatus(exportDispatched bool) Status {
	if e == nil {
		return StatusSucceeded
	}

	if exportDispatched && uncertainStage(e.Op) && e.Code.IsUncertain() {
		return StatusUnknown
	}

	// A canceled background reconnect is not a cancellation of this task.
	if e.Code != CodeWorkerUnavailable && errors.Is(e, context.Canceled) {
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
func (c *Converter) validateRequestWithSource(req Request) (*sourceRef, string, error) {
	if req.DirectStream && (req.SourceReader == nil || req.DestinationWriter == nil) {
		return nil, "", fmt.Errorf("%w: direct streaming requires both a source reader and a destination writer", ErrInvalidRequest)
	}

	if err := ValidatePropertyMaps(req); err != nil {
		return nil, "", err
	}

	if (req.Source == "") == (req.SourceReader == nil) {
		return nil, "", fmt.Errorf("%w: exactly one of Source or SourceReader is required", ErrInvalidRequest)
	}

	if !req.ExtractText && (req.Destination == "") == (req.DestinationWriter == nil) {
		return nil, "", fmt.Errorf("%w: exactly one of Destination or DestinationWriter is required", ErrInvalidRequest)
	}

	var resolvedFormat string

	if !req.ExtractText {
		if req.FilterName != "" {
			if strings.TrimSpace(req.FilterName) != req.FilterName {
				return nil, "", fmt.Errorf("%w: FilterName has surrounding whitespace", ErrInvalidRequest)
			}
		} else {
			if !req.AutoDetectFilter {
				return nil, "", fmt.Errorf(
					"%w: AutoDetectFilter is disabled without FilterName (set AutoDetectFilter: true or choose a FilterName)",
					ErrInvalidRequest,
				)
			}

			var err error

			resolvedFormat, err = ResolveFormat(req.Format, req.Destination)
			if err != nil {
				return nil, "", err
			}
		}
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
			return nil, "", err
		}

		info, err := c.checkSourcePath(src)
		if err != nil {
			return nil, "", err
		}

		srcResolved = src
		srcRef = &sourceRef{path: src, info: info}
	}

	if req.Destination != "" {
		dst, err := c.resolveWhitelisted(req.Destination)
		if err != nil {
			return nil, "", err
		}

		if err := refuseExistingDest(dst, req.Overwrite); err != nil {
			return nil, "", err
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
			return nil, "", err
		}

		if same {
			return nil, "", fmt.Errorf("%w: source and destination refer to the same file %q", ErrInvalidRequest, req.Source)
		}
	}

	return srcRef, resolvedFormat, nil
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
func (c *Converter) logResult(res *Result) {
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
