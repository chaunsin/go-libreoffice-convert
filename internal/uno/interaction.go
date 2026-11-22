// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import "github.com/chaunsin/go-libreoffice-convert/internal/urp"

// Interaction interfaces and their methods, registered before NewConn so the
// read loop can decode LibreOffice's reverse callbacks (SPEC M6a W3 / FR-22).
//
// FunctionIDs follow D4 (cppu/source/typelib/typelib.cxx:297-359): XInterface
// contributes queryInterface=0, acquire=1 (reserved), release=2, so the first
// own member of every interface below starts at 3. Signatures and member order
// are taken from the official IDL (udkapi/com/sun/star/task/XInteraction*.idl,
// offapi/com/sun/star/task/*.idl), not guessed (PRD H8 / R3).
var (
	XInteractionHandler      = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionHandler"}
	XInteractionRequest      = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionRequest"}
	XInteractionContinuation = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionContinuation"}

	// XInteractionApprove, XInteractionDisapprove, XInteractionAbort,
	// XInteractionRetry and XInteractionPassword are continuation
	// sub-interfaces. Each derives from XInteractionContinuation (select=3)
	// and adds no earlier members, so select stays FunctionID 3.
	XInteractionApprove    = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionApprove"}
	XInteractionDisapprove = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionDisapprove"}
	XInteractionAbort      = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionAbort"}
	XInteractionRetry      = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionRetry"}
	XInteractionPassword   = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.task.XInteractionPassword"}
)

var (
	// Handle is XInteractionHandler.handle(XInteractionRequest): void return,
	// FunctionID 3. This is the call LO makes into a client-exported handler.
	Handle = &urp.Method{
		Name:       "handle",
		FunctionID: 3,
		In:         []*urp.Type{XInteractionRequest},
		Return:     urp.TypeVoid,
	}

	// GetRequest / GetContinuations are the two XInteractionRequest methods.
	GetRequest = &urp.Method{
		Name:       "getRequest",
		FunctionID: 3,
		Return:     urp.TypeAny,
	}
	GetContinuations = &urp.Method{
		Name:       "getContinuations",
		FunctionID: 4,
		Return:     urp.SequenceOf(XInteractionContinuation),
	}

	// Select is XInteractionContinuation.select(): void, FunctionID 3.
	Select = &urp.Method{
		Name:       "select",
		FunctionID: 3,
		Return:     urp.TypeVoid,
	}
)

// First-crop interaction exception types (offapi/com/sun/star/task/*.idl and
// ucb/*.idl). Registering them matters beyond decoding: an unregistered type in
// getRequest() fails readMessage and tears down the bridge, while SPEC §5.2
// requires an unknown request to degrade to "unhandled" without a panic.
// Field order follows MemberTypes() (base members first, own members in IDL
// declaration order), cross-checked against the local LibreOffice IDL.
var (
	ErrorCodeRequest = &urp.Type{
		Class:  urp.ClassException,
		Name:   "com.sun.star.task.ErrorCodeRequest",
		Base:   Exception,
		Fields: []urp.Field{{Name: "ErrCode", Type: urp.TypeLong}},
	}
	ErrorCodeRequest2 = &urp.Type{
		Class: urp.ClassException,
		Name:  "com.sun.star.task.ErrorCodeRequest2",
		Base:  ErrorCodeRequest,
		Fields: []urp.Field{
			{Name: "Arg1", Type: urp.TypeString},
			{Name: "Arg2", Type: urp.TypeString},
			{Name: "DialogMask", Type: urp.TypeShort},
		},
	}

	// XStorage, XCertificate, XGraphic, DocumentSignatureInformation and
	// IOErrorCode are helper types referenced by the request exceptions below.
	// Interfaces need only their name; structs/enums need their members so the
	// decoder can consume the value.
	XStorage                     = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.embed.XStorage"}
	XCertificate                 = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.security.XCertificate"}
	XGraphic                     = &urp.Type{Class: urp.ClassInterface, Name: "com.sun.star.graphic.XGraphic"}
	DocumentSignatureInformation = &urp.Type{
		Class: urp.ClassStruct,
		Name:  "com.sun.star.security.DocumentSignatureInformation",
		Fields: []urp.Field{
			{Name: "Signer", Type: XCertificate},
			{Name: "SignatureDate", Type: urp.TypeLong},
			{Name: "SignatureTime", Type: urp.TypeLong},
			{Name: "SignatureIsValid", Type: urp.TypeBoolean},
			{Name: "CertificateStatus", Type: urp.TypeLong},
			{Name: "PartialDocumentSignature", Type: urp.TypeBoolean},
			{Name: "SignatureLineId", Type: urp.TypeString},
			{Name: "ValidSignatureLineImage", Type: XGraphic},
			{Name: "InvalidSignatureLineImage", Type: XGraphic},
		},
	}
	DocumentMacroConfirmationRequest = &urp.Type{
		Class: urp.ClassException,
		Name:  "com.sun.star.task.DocumentMacroConfirmationRequest",
		Base:  ClassifiedInteractionRequest,
		Fields: []urp.Field{
			{Name: "DocumentURL", Type: urp.TypeString},
			{Name: "DocumentStorage", Type: XStorage},
			{Name: "DocumentVersion", Type: urp.TypeString},
			{Name: "DocumentSignatureInformation", Type: urp.SequenceOf(DocumentSignatureInformation)},
		},
	}

	// IOErrorCode has 36 sequential constants (ABORT=0 .. WRONG_VERSION=35):
	// the tail is WRITE_PROTECTED=33, WRONG_FORMAT=34, WRONG_VERSION=35.
	// decode.go validates enum values against this list, so a truncated table
	// makes a legal InteractiveIOException/InteractiveAugmentedIOException
	// Code fail to decode and tears down the bridge instead of degrading the
	// interaction to "unhandled" (offapi/.../ucb/IOErrorCode.idl).
	IOErrorCode = func() *urp.Type {
		values := make([]int32, 36)
		for i := range values {
			values[i] = int32(i)
		}
		return &urp.Type{Class: urp.ClassEnum, Name: "com.sun.star.ucb.IOErrorCode", Values: values}
	}()
	InteractiveIOException = &urp.Type{
		Class:  urp.ClassException,
		Name:   "com.sun.star.ucb.InteractiveIOException",
		Base:   ClassifiedInteractionRequest,
		Fields: []urp.Field{{Name: "Code", Type: IOErrorCode}},
	}
	InteractiveAugmentedIOException = &urp.Type{
		Class:  urp.ClassException,
		Name:   "com.sun.star.ucb.InteractiveAugmentedIOException",
		Base:   InteractiveIOException,
		Fields: []urp.Field{{Name: "Arguments", Type: urp.SequenceOf(urp.TypeAny)}},
	}
)

// requestExceptionTypes are the exception types a getRequest() reply may carry
// in its any. All must be in the Registry before NewConn so an unrecognized
// request degrades to "unhandled" instead of killing the bridge (AC-033).
var requestExceptionTypes = []*urp.Type{
	ErrorCodeRequest,
	ErrorCodeRequest2,
	DocumentMacroConfirmationRequest,
	InteractiveIOException,
	InteractiveAugmentedIOException,
}

// registerInteractionTypes adds interaction interfaces and their method tables
// to reg. It must run before the Registry is handed to urp.NewConn.
func registerInteractionTypes(reg *urp.Registry) {
	for _, t := range []*urp.Type{
		XInteractionHandler,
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
	reg.RegisterMethod(XInteractionRequest, GetRequest)
	reg.RegisterMethod(XInteractionRequest, GetContinuations)
	// All continuation sub-interfaces share select() at FunctionID 3.
	for _, t := range []*urp.Type{
		XInteractionContinuation,
		XInteractionApprove,
		XInteractionDisapprove,
		XInteractionAbort,
		XInteractionRetry,
		XInteractionPassword,
	} {
		reg.RegisterMethod(t, Select)
	}
}
