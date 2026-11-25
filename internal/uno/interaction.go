// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import "github.com/chaunsin/go-libreoffice-convert/internal/unotype"

// Interaction interfaces and their methods, registered before NewConn so the
// read loop can decode LibreOffice's reverse callbacks (SPEC M6a W3 / FR-22).
//
// FunctionIDs follow D4 (cppu/source/typelib/typelib.cxx:297-359): XInterface
// contributes queryInterface=0, acquire=1 (reserved), release=2, so the first
// own member of every interface below starts at 3. Signatures and member order
// are taken from the official IDL (udkapi/com/sun/star/task/XInteraction*.idl,
// offapi/com/sun/star/task/*.idl), not guessed (PRD H8 / R3).
var (
	XInteractionHandler      = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionHandler"}
	XInteractionHandler2     = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionHandler2"}
	XInteractionRequest      = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionRequest"}
	XInteractionContinuation = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionContinuation"}

	// XInteractionApprove, XInteractionDisapprove, XInteractionAbort,
	// XInteractionRetry and XInteractionPassword are continuation
	// sub-interfaces. Each derives from XInteractionContinuation (select=3)
	// and adds no earlier members, so select stays FunctionID 3.
	XInteractionApprove    = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionApprove"}
	XInteractionDisapprove = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionDisapprove"}
	XInteractionAbort      = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionAbort"}
	XInteractionRetry      = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionRetry"}
	XInteractionPassword   = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.XInteractionPassword"}
)

var (
	// Handle is XInteractionHandler.handle(XInteractionRequest): void return,
	// FunctionID 3. This is the call LO makes into a client-exported handler.
	Handle = &unotype.Method{
		Name:       "handle",
		FunctionID: 3,
		In:         []*unotype.Type{XInteractionRequest},
		Return:     unotype.TypeVoid,
	}

	// HandleInteractionRequest is XInteractionHandler2.handleInteractionRequest(XInteractionRequest):
	// boolean return, FunctionID 4. XInteractionHandler contributes handle=3, so the
	// first own member of XInteractionHandler2 starts at 4
	// (udkapi/com/sun/star/task/XInteractionHandler2.idl).
	HandleInteractionRequest = &unotype.Method{
		Name:       "handleInteractionRequest",
		FunctionID: 4,
		In:         []*unotype.Type{XInteractionRequest},
		Return:     unotype.TypeBoolean,
	}

	// GetRequest / GetContinuations are the two XInteractionRequest methods.
	GetRequest = &unotype.Method{
		Name:       "getRequest",
		FunctionID: 3,
		Return:     unotype.TypeAny,
	}
	GetContinuations = &unotype.Method{
		Name:       "getContinuations",
		FunctionID: 4,
		Return:     unotype.SequenceOf(XInteractionContinuation),
	}

	// Select is XInteractionContinuation.select(): void, FunctionID 3.
	Select = &unotype.Method{
		Name:       "select",
		FunctionID: 3,
		Return:     unotype.TypeVoid,
	}

	// SetPassword is XInteractionPassword.setPassword(string): void,
	// FunctionID 4. XInteractionContinuation contributes select=3, so the
	// first own member of XInteractionPassword is 4
	// (offapi/com/sun/star/task/XInteractionPassword.idl).
	SetPassword = &unotype.Method{
		Name:       "setPassword",
		FunctionID: 4,
		In:         []*unotype.Type{unotype.TypeString},
		Return:     unotype.TypeVoid,
	}
)

// First-crop interaction exception types (offapi/com/sun/star/task/*.idl and
// ucb/*.idl). Registering them matters beyond decoding: an unregistered type in
// getRequest() fails readMessage and tears down the bridge, while SPEC §5.2
// requires an unknown request to degrade to "unhandled" without a panic.
// Field order follows MemberTypes() (base members first, own members in IDL
// declaration order), cross-checked against the local LibreOffice IDL.
var (
	ErrorCodeRequest = &unotype.Type{
		Class:  unotype.ClassException,
		Name:   "com.sun.star.task.ErrorCodeRequest",
		Base:   Exception,
		Fields: []unotype.Field{{Name: "ErrCode", Type: unotype.TypeLong}},
	}
	ErrorCodeRequest2 = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.ErrorCodeRequest2",
		Base:  ErrorCodeRequest,
		Fields: []unotype.Field{
			{Name: "Arg1", Type: unotype.TypeString},
			{Name: "Arg2", Type: unotype.TypeString},
			{Name: "DialogMask", Type: unotype.TypeShort},
		},
	}

	// XStorage, XCertificate, XGraphic, DocumentSignatureInformation and
	// IOErrorCode are helper types referenced by the request exceptions below.
	// Interfaces need only their name; structs/enums need their members so the
	// decoder can consume the value.
	XStorage                     = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.embed.XStorage"}
	XCertificate                 = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.security.XCertificate"}
	XGraphic                     = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.graphic.XGraphic"}
	DocumentSignatureInformation = &unotype.Type{
		Class: unotype.ClassStruct,
		Name:  "com.sun.star.security.DocumentSignatureInformation",
		Fields: []unotype.Field{
			{Name: "Signer", Type: XCertificate},
			{Name: "SignatureDate", Type: unotype.TypeLong},
			{Name: "SignatureTime", Type: unotype.TypeLong},
			{Name: "SignatureIsValid", Type: unotype.TypeBoolean},
			{Name: "CertificateStatus", Type: unotype.TypeLong},
			{Name: "PartialDocumentSignature", Type: unotype.TypeBoolean},
			{Name: "SignatureLineId", Type: unotype.TypeString},
			{Name: "ValidSignatureLineImage", Type: XGraphic},
			{Name: "InvalidSignatureLineImage", Type: XGraphic},
		},
	}
	DocumentMacroConfirmationRequest = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.DocumentMacroConfirmationRequest",
		Base:  ClassifiedInteractionRequest,
		Fields: []unotype.Field{
			{Name: "DocumentURL", Type: unotype.TypeString},
			{Name: "DocumentStorage", Type: XStorage},
			{Name: "DocumentVersion", Type: unotype.TypeString},
			{Name: "DocumentSignatureInformation", Type: unotype.SequenceOf(DocumentSignatureInformation)},
		},
	}

	// IOErrorCode has 36 sequential constants (ABORT=0 .. WRONG_VERSION=35):
	// the tail is WRITE_PROTECTED=33, WRONG_FORMAT=34, WRONG_VERSION=35.
	// decode.go validates enum values against this list, so a truncated table
	// makes a legal InteractiveIOException/InteractiveAugmentedIOException
	// Code fail to decode and tears down the bridge instead of degrading the
	// interaction to "unhandled" (offapi/.../ucb/IOErrorCode.idl).
	IOErrorCode = func() *unotype.Type {
		values := make([]int32, 36)
		for i := range 36 {
			values[i] = int32(i)
		}
		return &unotype.Type{Class: unotype.ClassEnum, Name: "com.sun.star.ucb.IOErrorCode", Values: values}
	}()
	InteractiveIOException = &unotype.Type{
		Class:  unotype.ClassException,
		Name:   "com.sun.star.ucb.InteractiveIOException",
		Base:   ClassifiedInteractionRequest,
		Fields: []unotype.Field{{Name: "Code", Type: IOErrorCode}},
	}
	InteractiveAugmentedIOException = &unotype.Type{
		Class:  unotype.ClassException,
		Name:   "com.sun.star.ucb.InteractiveAugmentedIOException",
		Base:   InteractiveIOException,
		Fields: []unotype.Field{{Name: "Arguments", Type: unotype.SequenceOf(unotype.TypeAny)}},
	}
)

// requestExceptionTypes are the exception types a getRequest() reply may carry
// in its any. All must be in the Registry before NewConn so an unrecognized
// request degrades to "unhandled" instead of killing the bridge (AC-033).
var requestExceptionTypes = []*unotype.Type{
	ErrorCodeRequest,
	ErrorCodeRequest2,
	DocumentMacroConfirmationRequest,
	InteractiveIOException,
	InteractiveAugmentedIOException,
}

// registerInteractionTypes adds interaction interfaces and their method tables
// to reg. It must run before the Registry is handed to urp.NewConn.
func registerInteractionTypes(reg *unotype.Registry) {
	for _, t := range []*unotype.Type{
		XInteractionHandler,
		XInteractionHandler2,
		XInteractionRequest,
		XInteractionContinuation,
		XInteractionApprove,
		XInteractionDisapprove,
		XInteractionAbort,
		XInteractionRetry,
		XInteractionPassword,
		// Exception/struct/enum types carried by getRequest() and their
		// dependencies. Without them a single callback tears down the bridge.
		XStorage,
		XCertificate,
		XGraphic,
		DocumentSignatureInformation,
		IOErrorCode,
		ErrorCodeRequest,
		ErrorCodeRequest2,
		DocumentMacroConfirmationRequest,
		InteractiveIOException,
		InteractiveAugmentedIOException,
	} {
		reg.Register(t)
	}

	reg.RegisterMethod(XInteractionHandler, Handle)
	reg.RegisterMethod(XInteractionHandler2, Handle)
	reg.RegisterMethod(XInteractionHandler2, HandleInteractionRequest)
	reg.RegisterMethod(XInteractionRequest, GetRequest)
	reg.RegisterMethod(XInteractionRequest, GetContinuations)
	// All continuation sub-interfaces share select() at FunctionID 3.
	for _, t := range []*unotype.Type{
		XInteractionContinuation,
		XInteractionApprove,
		XInteractionDisapprove,
		XInteractionAbort,
		XInteractionRetry,
		XInteractionPassword,
	} {
		reg.RegisterMethod(t, Select)
	}

	reg.RegisterMethod(XInteractionPassword, SetPassword)
}
