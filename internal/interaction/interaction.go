// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// Caller is the narrow urp surface the interaction needs: issue the reverse
// getRequest/getContinuations/select calls and write the deferred reply.
// *urp.Conn satisfies it; tests substitute a scripted caller. Keeping this
// interface local avoids interaction importing concrete connection state.
type Caller interface {
	Call(ctx context.Context, oid string, iface *unotype.Type, m *unotype.Method, args []any) (any, []any, error)
	SendReplyAsync(tid string, m *unotype.Method, ret any, exception bool) error
}

// Interaction implements urp.ExportedObject for XInteractionHandler. One Interaction
// belongs to one conversion task and one OID; it is created per task and
// Unexported when the task ends (SPEC §5.3 / US-008).
//
// R1: Handle runs on urp's dispatcher goroutine and never calls Call. It only
// enqueues the decoded request; a dedicated worker goroutine performs the
// reverse calls and writes the reply asynchronously.
type Interaction struct {
	ctx     context.Context //nolint:containedctx // bound to the owning task so reverse calls honor its deadline
	cancel  context.CancelFunc
	caller  Caller
	policy  Policy
	log     *slog.Logger
	tracker *evidenceTracker

	mu        sync.Mutex
	queue     []*urp.IncomingCall
	running   bool
	done      chan struct{}
	closeOnce sync.Once
	dropped   atomic.Uint64
}

const (
	// maxHandlerQueueLen bounds the interaction's dedicated-goroutine queue. It is
	// separate from urp's outbound write queue (1024) and inbound queue (64); a
	// single load raises only a handful of interactions (SPEC §8.2).
	maxHandlerQueueLen = 64

	// callbackTimeout bounds each callback's reverse calls so a stalled LO cannot
	// hold the interaction worker forever. It participates in the engine's L2/L3 task
	// deadline via the caller ctx where available (SPEC R5 / A9).
	callbackTimeout = 30 * time.Second
)

// NewInteraction builds an Interaction over conn with the given policy. policy nil means
// AbortAllHandler (v1.0 default). The interaction starts its worker lazily on the
// first callback so a load with no interaction raises no goroutine. ctx is the
// owning task's context: reverse calls and policy execution are bounded by it
// and by callbackTimeout (SPEC §4.2 / §5.4 R5).
func NewInteraction(ctx context.Context, c Caller, policy Policy, log *slog.Logger) *Interaction {
	if ctx == nil {
		ctx = context.Background()
	}

	ctx, cancel := context.WithCancel(ctx)

	if policy == nil {
		policy = AbortAllHandler{}
	}
	return &Interaction{
		ctx:     ctx,
		cancel:  cancel,
		caller:  c,
		policy:  policy,
		log:     log,
		tracker: &evidenceTracker{},
		done:    make(chan struct{}),
	}
}

// Handle implements urp.ExportedObject. It only enqueues; the reply is written
// later by the worker via SendReplyAsync. Returning nil means "no inline reply".
// A closed interaction, an unknown method, or a full queue gets an immediate void
// reply so the peer's MUSTREPLY never hangs (SPEC §5.4).
func (i *Interaction) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	if call.Method != uno.Handle {
		i.replyVoid(call)
		return nil, nil //nolint:nilnil // a nil reply signals a deferred SendReplyAsync, not an error
	}

	select {
	case <-i.done:
		i.replyVoid(call)
		return nil, nil //nolint:nilnil // closed interactions reply immediately
	default:
	}

	i.mu.Lock()
	select {
	case <-i.done:
		i.mu.Unlock()
		i.replyVoid(call)
		return nil, nil //nolint:nilnil // closed interactions reply immediately
	default:
	}

	if len(i.queue) >= maxHandlerQueueLen {
		i.mu.Unlock()
		i.dropped.Add(1)
		i.replyVoid(call)
		return nil, nil //nolint:nilnil // queue full: degrade without blocking
	}

	i.queue = append(i.queue, call)

	start := !i.running
	if start {
		i.running = true
	}
	i.mu.Unlock()

	if start {
		go i.drain()
	}
	return nil, nil //nolint:nilnil // a nil reply signals a deferred SendReplyAsync, not an error
}

// Dropped reports how many callbacks were dropped because the interaction queue
// was full. It is monotonic and safe to call concurrently.
func (i *Interaction) Dropped() uint64 { return i.dropped.Load() }

// SupportsInterface implements urp.InterfaceExporter: the interaction only exposes
// XInterface and XInteractionHandler. Answering void for anything else stops LO
// from invoking methods this object cannot decode (SPEC §5.2 queryInterface).
func (i *Interaction) SupportsInterface(iface *unotype.Type) bool {
	if iface == nil {
		return true
	}
	return iface.Name == uno.XInterface.Name || iface.Name == uno.XInteractionHandler.Name
}

// Close stops the worker and cancels any in-flight reverse call or policy
// callback. Pending callbacks receive void replies from drain, so cancellation
// never leaves a peer waiting on a MUSTREPLY (SPEC §5.4).
func (i *Interaction) Close() {
	i.closeOnce.Do(func() {
		i.cancel()
		close(i.done)
	})
}

// Evidence returns the current three-state evidence and its source type.
func (i *Interaction) Evidence() (Evidence, string) { return i.tracker.get() }

// replyVoid writes a degraded (void) reply and surfaces write failures instead
// of silently dropping a MUSTREPLY answer.
func (i *Interaction) replyVoid(call *urp.IncomingCall) {
	if err := i.caller.SendReplyAsync(call.TID, call.Method, nil, false); err != nil {
		if i.log != nil {
			i.log.WarnContext(context.Background(), "interaction: deferred reply failed", "error", err)
		}
	}
}

// drain processes queued callbacks one at a time. It is the only place that
// issues reverse Call, keeping the urp dispatcher free (R1).
func (i *Interaction) drain() {
	for {
		i.mu.Lock()
		if len(i.queue) == 0 {
			// Clear running under the same lock that observes the empty queue.
			// If this were deferred until after Unlock, a concurrent Handle
			// could enqueue while running is still true, skip starting a new
			// drain, and leave the call stranded with no deferred reply.
			i.running = false
			i.mu.Unlock()
			return
		}

		call := i.queue[0]
		i.queue[0] = nil
		i.queue = i.queue[1:]
		i.mu.Unlock()

		select {
		case <-i.done:
			i.replyVoid(call)
			// A callback admitted just before Close may still be queued. Reply
			// to every pending call, then stop; Handle rejects new ones.
			for {
				i.mu.Lock()
				if len(i.queue) == 0 {
					i.running = false
					i.mu.Unlock()
					return
				}

				pending := i.queue[0]
				i.queue[0] = nil
				i.queue = i.queue[1:]
				i.mu.Unlock()
				i.replyVoid(pending)
			}
		default:
		}

		i.process(call)
	}
}

// process translates one handle() call, runs the policy and selects a
// continuation. Every failure degrades to a void reply so LO never hangs.
func (i *Interaction) process(call *urp.IncomingCall) {
	ctx, cancel := context.WithTimeout(i.ctx, callbackTimeout)
	defer cancel()

	reqRef, ok := argInterface(call, 0)
	if !ok {
		i.replyVoid(call)
		return
	}

	ev, conts := i.translate(ctx, reqRef)
	logObserver(i.log, ev)

	resp := i.policy.Handle(ctx, ev)
	i.tracker.observe(ev, resp)

	switch ev.Type {
	case uno.AuthenticationRequest.Name, uno.URLAuthenticationRequest.Name,
		uno.CertificateValidationRequest.Name, uno.NameClashResolveRequest.Name:
		handled := i.selectExplicitContinuation(ctx, ev, conts, resp)

		var result any
		if call.Method == uno.HandleInteractionRequest {
			result = handled
		}

		if err := i.caller.SendReplyAsync(call.TID, call.Method, result, false); err != nil && i.log != nil {
			i.log.WarnContext(context.Background(), "interaction: deferred reply failed", "error", err)
		}
		return
	}

	// Select the chosen continuation on the request object using the
	// continuations already retrieved during translate.
	i.selectContinuation(ctx, conts, resp)

	i.replyVoid(call)
}

// argInterface extracts an unotype.Interface from a decoded call argument.
func argInterface(call *urp.IncomingCall, i int) (unotype.Interface, bool) {
	if i >= len(call.Args) {
		return unotype.Interface{}, false
	}

	ref, ok := call.Args[i].(unotype.Interface)
	return ref, ok && ref.OID != ""
}

// translate turns the remote XInteractionRequest into a structured Event and
// returns the raw continuation sequence so selectContinuation can reuse it
// without a duplicate getContinuations RPC. Any decoding failure yields an
// event with just the interface type (degradation, never panic — AC-033).
func (i *Interaction) translate(ctx context.Context, ref unotype.Interface) (Event, []any) {
	ev := Event{}
	if ref.Type != nil {
		ev.Type = ref.Type.Name
	}

	ret, _, err := i.caller.Call(ctx, ref.OID, ref.Type, uno.GetRequest, nil)
	if err == nil {
		ev = applyRequestAny(ev, ret)
	}

	var seq []any

	conts, _, err := i.caller.Call(ctx, ref.OID, ref.Type, uno.GetContinuations, nil)
	if err == nil {
		ev.Continuations = continuationNames(conts)
		seq, _ = conts.([]any)
	}
	return ev, seq
}

// applyRequestAny fills Type/Mode/Document from the getRequest() any value. The
// any's value is a *unotype.Struct whose members follow Type.MemberTypes() order:
// base Exception(Message, Context) first, then the derived request's members.
func applyRequestAny(ev Event, ret any) Event {
	anyVal, ok := ret.(unotype.Any)
	if !ok || anyVal.Type == nil {
		return ev
	}

	ev.Type = anyVal.Type.Name

	st, ok := anyVal.Value.(*unotype.Struct)
	if !ok || st.Type == nil {
		return ev
	}

	// Walk fields by name in wire order to find Mode and document identifiers.
	fields := flattenFields(st.Type)
	for i, f := range fields {
		if i >= len(st.Values) {
			break
		}

		switch f.Name {
		case "Mode":
			if n, ok := st.Values[i].(int32); ok && n >= 0 && int(n) < len(passwordModeNames) {
				ev.Mode = passwordModeNames[n]
			}
		case "Name", "DocumentURL":
			if s, ok := st.Values[i].(string); ok {
				ev.Document = s
			}
		case "ServerName", "HostName":
			ev.Host, _ = st.Values[i].(string)
			if strings.ContainsAny(ev.Host, "@/\\\r\n") {
				ev.Host = ""
			}
		case "CertificateValidity":
			ev.CertificateValidity, _ = st.Values[i].(int32)
		case "ClashingName":
			ev.ClashingName, _ = st.Values[i].(string)
		}
	}
	return ev
}

// passwordModeNames maps com.sun.star.task.PasswordRequestMode values to names
// (interfaces.go:101-105: PASSWORD_CREATE/ENTER/REENTER).
var passwordModeNames = []string{"PASSWORD_CREATE", "PASSWORD_ENTER", "PASSWORD_REENTER"}

// flattenFields returns own fields of a struct plus its bases, base first,
// matching Type.MemberTypes() wire order.
func flattenFields(t *unotype.Type) []unotype.Field {
	var out []unotype.Field
	if t == nil {
		return out
	}

	if t.Base != nil {
		out = append(out, flattenFields(t.Base)...)
	}

	out = append(out, t.Fields...)
	return out
}

// continuationNames extracts canonical interface names from getContinuations().
func continuationNames(v any) []string {
	seq, ok := v.([]any)
	if !ok {
		return nil
	}

	names := make([]string, 0, len(seq))
	for _, item := range seq {
		ref, ok := item.(unotype.Interface)
		if !ok || ref.Type == nil {
			continue
		}

		names = append(names, ref.Type.Name)
	}
	return names
}

// selectContinuation chooses the continuation matching resp.Choice. The wire
// reports every continuation as XInteractionContinuation, so we identify a
// password continuation by querying for XInteractionPassword; otherwise the
// first continuation is used as a generic Abort/Approve on the policy's behalf.
func (i *Interaction) selectContinuation(ctx context.Context, seq []any, resp Response) {
	if len(seq) == 0 {
		return
	}

	if resp.Choice == ChoicePassword {
		for _, item := range seq {
			ref, ok := item.(unotype.Interface)
			if !ok {
				continue
			}

			pwIface, supported := i.queryIface(ctx, ref, uno.XInteractionPassword)
			if !supported {
				continue
			}

			if _, _, err := i.caller.Call(ctx, ref.OID, pwIface, uno.SetPassword, []any{resp.Password}); err == nil {
				_, _, _ = i.caller.Call(ctx, ref.OID, pwIface, uno.Select, nil)
				return
			}
		}
	}

	// A caller may ask for a specific continuation sub-interface. The wire
	// types every continuation as XInteractionContinuation, so the concrete
	// sub-interface must be confirmed with queryInterface before select().
	var want *unotype.Type

	switch resp.Choice {
	case ChoiceApprove:
		want = uno.XInteractionApprove
	case ChoiceDisapprove:
		want = uno.XInteractionDisapprove
	case ChoiceRetry:
		want = uno.XInteractionRetry
	case ChoiceDefault, ChoiceAbort, ChoicePassword, ChoiceAuthenticate:
		// Password was handled above; default/abort use the first continuation.
	}

	if want != nil {
		for _, item := range seq {
			ref, ok := item.(unotype.Interface)
			if !ok {
				continue
			}

			qi, supported := i.queryIface(ctx, ref, want)
			if !supported {
				continue
			}

			if _, _, err := i.caller.Call(ctx, ref.OID, qi, uno.Select, nil); err == nil {
				return
			}
		}
	}

	// Default: abort via the first continuation's select(). This matches the
	// built-in default and ChoiceAbort; if a specific continuation was not
	// offered, degrade to the first one rather than leave the request open.
	if ref, ok := seq[0].(unotype.Interface); ok {
		_, _, _ = i.caller.Call(ctx, ref.OID, ref.Type, uno.Select, nil)
	}
}

func (i *Interaction) selectExplicitContinuation(ctx context.Context, event Event, refs []any, response Response) bool {
	var want *unotype.Type

	switch event.Type {
	case uno.AuthenticationRequest.Name, uno.URLAuthenticationRequest.Name:
		if response.Choice == ChoiceAuthenticate && event.Host != "" {
			want = uno.SupplyAuthentication
		}
	case uno.CertificateValidationRequest.Name:
		if response.Choice == ChoiceApprove && event.Host != "" {
			want = uno.XInteractionApprove
		}
	case uno.NameClashResolveRequest.Name:
		if response.Choice == ChoiceApprove {
			want = uno.ReplaceExisting
		}
	}

	if want != nil && i.selectMatching(ctx, refs, want, response) {
		return true
	}
	return i.selectMatching(ctx, refs, uno.XInteractionAbort, Response{}) ||
		i.selectMatching(ctx, refs, uno.XInteractionDisapprove, Response{})
}

func (i *Interaction) selectMatching(ctx context.Context, refs []any, want *unotype.Type, response Response) bool {
	for _, item := range refs {
		ref, ok := item.(unotype.Interface)
		if !ok {
			continue
		}

		iface, supported := i.queryIface(ctx, ref, want)
		if !supported {
			continue
		}

		if want == uno.SupplyAuthentication && !i.setCredentials(ctx, ref.OID, iface, response) {
			continue
		}

		if _, _, err := i.caller.Call(ctx, ref.OID, iface, uno.Select, nil); err == nil {
			return true
		}
	}
	return false
}

func (i *Interaction) setCredentials(ctx context.Context, oid string, iface *unotype.Type, response Response) bool {
	for _, credential := range []struct {
		canSet, set *unotype.Method
		value       string
	}{
		{uno.CanSetUser, uno.SetAuthUser, response.Username},
		{uno.CanSetAuthPassword, uno.SetAuthPassword, response.Password},
	} {
		if credential.value == "" {
			continue
		}

		ok, _, err := i.caller.Call(ctx, oid, iface, credential.canSet, nil)
		if err != nil || ok != true {
			return false
		}

		if _, _, err := i.caller.Call(ctx, oid, iface, credential.set, []any{credential.value}); err != nil {
			return false
		}
	}
	return response.Username != "" || response.Password != ""
}

// queryIface reports whether a continuation implements iface. UNO
// queryInterface signals "unsupported" with a void any (nil value), NOT an
// exception: the call itself succeeds. Sending setPassword to an Abort
// continuation makes binaryurp reject the unknown method and tear down the
// bridge (measured on 26.8.3.1), so the returned value must be a real interface.
func (i *Interaction) queryIface(ctx context.Context, ref unotype.Interface, iface *unotype.Type) (*unotype.Type, bool) {
	ret, _, err := i.caller.Call(ctx, ref.OID, ref.Type, unotype.MethodQueryInterface, []any{iface})
	if err != nil {
		return nil, false
	}

	anyVal, ok := ret.(unotype.Any)
	if !ok || anyVal.Value == nil {
		return nil, false
	}

	if _, ok := anyVal.Value.(unotype.Interface); !ok {
		return nil, false
	}
	return iface, true
}

// evidenceTracker is the shared per-load state that turns the sequence of
// observed password events into the three-state Evidence. The handler updates
// it; the engine reads it after a failed load.
type evidenceTracker struct {
	mu            sync.Mutex
	state         Evidence
	source        string
	passwordGiven bool
}

func (t *evidenceTracker) observe(ev Event, resp Response) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !IsPasswordEvent(ev.Type) {
		return
	}

	if ev.Mode == "PASSWORD_REENTER" || (t.passwordGiven && ev.Mode == "PASSWORD_ENTER") {
		t.state = EvidenceWrongPassword
		t.source = ev.Type + "/reenter"
		return
	}

	// First password request. If a password was supplied in the response,
	// remember it so a subsequent ENTER request becomes WrongPassword.
	if t.state == EvidenceNone {
		t.state = EvidenceEncrypted
		t.source = ev.Type
	}

	if resp.Choice == ChoicePassword && resp.Password != "" {
		t.passwordGiven = true
	}
}

func (t *evidenceTracker) get() (Evidence, string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.state, t.source
}

// logObserver optionally emits a redacted observation line for an event. It
// never logs a password or credential (SPEC §7.3).
func logObserver(log *slog.Logger, ev Event) {
	if log == nil {
		return
	}

	log.InfoContext(context.Background(), "interaction: request observed",
		"type", ev.Type,
		"mode", ev.Mode,
		"continuations", strings.Join(ev.Continuations, ","),
	)
}
