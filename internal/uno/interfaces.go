// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// Interface types used by the session bootstrap and conversion chains.
var (
	XInterface             = unotype.TypeXInterface
	XComponentContext      = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.uno.XComponentContext"}
	XMultiComponentFactory = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.lang.XMultiComponentFactory"}
	XMultiServiceFactory   = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.lang.XMultiServiceFactory"}
	XComponentLoader       = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.frame.XComponentLoader"}
	XComponent             = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.lang.XComponent"}
	XEventListener         = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.lang.XEventListener"}
	XStorable              = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.frame.XStorable"}
	XCloseable             = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.util.XCloseable"}
	XNameAccess            = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.container.XNameAccess"}
	XServiceInfo           = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.lang.XServiceInfo"}
	XDesktop               = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.frame.XDesktop"}
	XEnumeration           = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.container.XEnumeration"}
	XEnumerationAccess     = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.container.XEnumerationAccess"}
)

// PropertyState (udkapi/com/sun/star/beans/PropertyState.idl).
var PropertyState = &unotype.Type{
	Class:  unotype.ClassEnum,
	Name:   "com.sun.star.beans.PropertyState",
	Values: []int32{0, 1, 2}, // DIRECT_VALUE, DEFAULT_VALUE, AMBIGUOUS_VALUE
}

// PropertyValue (udkapi/com/sun/star/beans/PropertyValue.idl).
var PropertyValue = &unotype.Type{
	Class: unotype.ClassStruct,
	Name:  "com.sun.star.beans.PropertyValue",
	Fields: []unotype.Field{
		{Name: "Name", Type: unotype.TypeString},
		{Name: "Handle", Type: unotype.TypeLong},
		{Name: "Value", Type: unotype.TypeAny},
		{Name: "State", Type: PropertyState},
	},
}

// NamedValue (udkapi/com/sun/star/beans/NamedValue.idl) is the argument form the
// configuration provider expects.
var NamedValue = &unotype.Type{
	Class: unotype.ClassStruct,
	Name:  "com.sun.star.beans.NamedValue",
	Fields: []unotype.Field{
		{Name: "Name", Type: unotype.TypeString},
		{Name: "Value", Type: unotype.TypeAny},
	},
}

// Exceptions the bootstrap chain can raise. An exception whose type is not
// registered cannot be decoded, so every declared exception is listed here.
var (
	Exception        = unotype.TypeException
	RuntimeException = unotype.TypeRuntimeException
	IOException      = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.io.IOException",
		Base:  Exception,
	}
	IllegalArgumentException = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.lang.IllegalArgumentException",
		Base:  RuntimeException,
		Fields: []unotype.Field{
			{Name: "ArgumentPosition", Type: unotype.TypeShort},
		},
	}
	DisposedException = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.lang.DisposedException",
		Base:  RuntimeException,
	}
	CloseVetoException = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.util.CloseVetoException",
		Base:  Exception,
	}
	NoSuchElementException = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.container.NoSuchElementException",
		Base:  Exception,
	}
	WrappedTargetException = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.lang.WrappedTargetException",
		Base:  Exception,
		Fields: []unotype.Field{
			{Name: "TargetException", Type: unotype.TypeAny},
		},
	}
)

// Password interaction request chain (offapi/com/sun/star/task/*.idl). Loading
// an encrypted document without an InteractionHandler raises one of these as a
// regular UNO exception (MediaDescriptor.idl:232); callers map them to an
// encrypted-document error instead of hanging for headless interaction.
var (
	InteractionClassification = &unotype.Type{
		Class:  unotype.ClassEnum,
		Name:   "com.sun.star.task.InteractionClassification",
		Values: []int32{0, 1, 2, 3}, // ERROR, WARNING, INFO, QUERY
	}
	PasswordRequestMode = &unotype.Type{
		Class:  unotype.ClassEnum,
		Name:   "com.sun.star.task.PasswordRequestMode",
		Values: []int32{0, 1, 2}, // PASSWORD_CREATE, PASSWORD_ENTER, PASSWORD_REENTER
	}
	ClassifiedInteractionRequest = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.ClassifiedInteractionRequest",
		Base:  Exception,
		Fields: []unotype.Field{
			{Name: "Classification", Type: InteractionClassification},
		},
	}
	PasswordRequest = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.PasswordRequest",
		Base:  ClassifiedInteractionRequest,
		Fields: []unotype.Field{
			{Name: "Mode", Type: PasswordRequestMode},
		},
	}
	DocumentPasswordRequest = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.DocumentPasswordRequest",
		Base:  PasswordRequest,
		Fields: []unotype.Field{
			{Name: "Name", Type: unotype.TypeString},
		},
	}
	DocumentPasswordRequest2 = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.DocumentPasswordRequest2",
		Base:  DocumentPasswordRequest,
		Fields: []unotype.Field{
			{Name: "IsRequestPasswordToModify", Type: unotype.TypeBoolean},
		},
	}
	DocumentMSPasswordRequest = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.DocumentMSPasswordRequest",
		Base:  PasswordRequest,
		Fields: []unotype.Field{
			{Name: "Name", Type: unotype.TypeString},
		},
	}
	DocumentMSPasswordRequest2 = &unotype.Type{
		Class: unotype.ClassException,
		Name:  "com.sun.star.task.DocumentMSPasswordRequest2",
		Base:  DocumentMSPasswordRequest,
		Fields: []unotype.Field{
			{Name: "IsRequestPasswordToModify", Type: unotype.TypeBoolean},
		},
	}
)

// Method tables. Function IDs follow typelib_typedescription_initTables
// (cppu/source/typelib/typelib.cxx:297-359): base interface members first, then
// own members in IDL declaration order, with read/write attributes taking two
// slots. XInterface contributes queryInterface=0, acquire=1, release=2, so every
// derived interface starts at 3.
//
// These IDs are derived from the IDL and the typelib rule. The bootstrap subset
// was confirmed against LibreOffice 26.8.3.1 (docs/decisions-and-open-questions.md
// 第 5 节 M0 报告); the conversion subset is checked by the M2 integration tests.
var (
	// GetValueByName is com.sun.star.uno.XComponentContext.getValueByName.
	GetValueByName = &unotype.Method{
		Name:       "getValueByName",
		FunctionID: 3,
		In:         []*unotype.Type{unotype.TypeString},
		Return:     unotype.TypeAny,
	}
	// GetServiceManager is com.sun.star.uno.XComponentContext.getServiceManager.
	GetServiceManager = &unotype.Method{
		Name:       "getServiceManager",
		FunctionID: 4,
		Return:     XMultiComponentFactory,
	}

	// CreateInstanceWithContext is com.sun.star.lang.XMultiComponentFactory.createInstanceWithContext.
	CreateInstanceWithContext = &unotype.Method{
		Name:       "createInstanceWithContext",
		FunctionID: 3,
		In:         []*unotype.Type{unotype.TypeString, XComponentContext},
		Return:     XInterface,
		Exceptions: []*unotype.Type{Exception},
	}
	// CreateInstanceWithArgumentsAndContext is XMultiComponentFactory.createInstanceWithArgumentsAndContext.
	CreateInstanceWithArgumentsAndContext = &unotype.Method{
		Name:       "createInstanceWithArgumentsAndContext",
		FunctionID: 4,
		In:         []*unotype.Type{unotype.TypeString, unotype.SequenceOf(unotype.TypeAny), XComponentContext},
		Return:     XInterface,
		Exceptions: []*unotype.Type{Exception},
	}
	// GetAvailableServiceNames is XMultiComponentFactory.getAvailableServiceNames.
	GetAvailableServiceNames = &unotype.Method{
		Name:       "getAvailableServiceNames",
		FunctionID: 5,
		Return:     unotype.SequenceOf(unotype.TypeString),
	}

	// LoadComponentFromURL is com.sun.star.frame.XComponentLoader.loadComponentFromURL.
	LoadComponentFromURL = &unotype.Method{
		Name:       "loadComponentFromURL",
		FunctionID: 3,
		In: []*unotype.Type{
			unotype.TypeString,
			unotype.TypeString,
			unotype.TypeLong,
			unotype.SequenceOf(PropertyValue),
		},
		Return:     XComponent,
		Exceptions: []*unotype.Type{IOException, IllegalArgumentException},
	}

	// StoreToURL is com.sun.star.frame.XStorable.storeToURL. XStorable declares
	// hasLocation, getLocation, isReadonly, store, storeAsURL before it
	// (offapi/com/sun/star/frame/XStorable.idl:50-142), so it lands on 3+5=8.
	// storeToURL is the export entry point; storeAsURL would reject pure export
	// filters (XStorable.idl:88-93).
	StoreToURL = &unotype.Method{
		Name:       "storeToURL",
		FunctionID: 8,
		In:         []*unotype.Type{unotype.TypeString, unotype.SequenceOf(PropertyValue)},
		Return:     unotype.TypeVoid,
		Exceptions: []*unotype.Type{IOException},
	}

	// Close is com.sun.star.util.XCloseable.close. XCloseable derives from
	// XCloseBroadcaster, which contributes addCloseListener=3 and
	// removeCloseListener=4 (offapi/com/sun/star/util/XCloseBroadcaster.idl:44-51).
	Close = &unotype.Method{
		Name:       "close",
		FunctionID: 5,
		In:         []*unotype.Type{unotype.TypeBoolean},
		Return:     unotype.TypeVoid,
		Exceptions: []*unotype.Type{CloseVetoException},
	}

	// Dispose is com.sun.star.lang.XComponent.dispose, the first own member
	// (udkapi/com/sun/star/lang/XComponent.idl:69).
	Dispose = &unotype.Method{
		Name:       "dispose",
		FunctionID: 3,
		Return:     unotype.TypeVoid,
	}

	// GetByName is com.sun.star.container.XNameAccess.getByName. XNameAccess
	// derives from XElementAccess, which contributes getElementType=3 and
	// hasElements=4 (udkapi/com/sun/star/container/XElementAccess.idl:35-42).
	GetByName = &unotype.Method{
		Name:       "getByName",
		FunctionID: 5,
		In:         []*unotype.Type{unotype.TypeString},
		Return:     unotype.TypeAny,
		Exceptions: []*unotype.Type{NoSuchElementException, WrappedTargetException},
	}
	// GetElementNames is XNameAccess.getElementNames.
	GetElementNames = &unotype.Method{
		Name:       "getElementNames",
		FunctionID: 6,
		Return:     unotype.SequenceOf(unotype.TypeString),
	}
	// HasByName is XNameAccess.hasByName.
	HasByName = &unotype.Method{
		Name:       "hasByName",
		FunctionID: 7,
		In:         []*unotype.Type{unotype.TypeString},
		Return:     unotype.TypeBoolean,
	}

	// GetSupportedServiceNames is com.sun.star.lang.XServiceInfo.getSupportedServiceNames,
	// after getImplementationName=3 and supportsService=4
	// (udkapi/com/sun/star/lang/XServiceInfo.idl:35-53).
	GetSupportedServiceNames = &unotype.Method{
		Name:       "getSupportedServiceNames",
		FunctionID: 5,
		Return:     unotype.SequenceOf(unotype.TypeString),
	}

	// CreateInstanceWithArguments is com.sun.star.lang.XMultiServiceFactory
	// .createInstanceWithArguments, after createInstance=3
	// (udkapi/com/sun/star/lang/XMultiServiceFactory.idl:20-34). The configuration
	// provider uses it to open a registry node (filter/source/pdf/pdfexport.cxx:312-322).
	CreateInstanceWithArguments = &unotype.Method{
		Name:       "createInstanceWithArguments",
		FunctionID: 4,
		In:         []*unotype.Type{unotype.TypeString, unotype.SequenceOf(unotype.TypeAny)},
		Return:     XInterface,
		Exceptions: []*unotype.Type{Exception},
	}

	// Terminate is XDesktop.terminate, the first member after XInterface in
	// offapi/com/sun/star/frame/XDesktop.idl (core 34554daa).
	Terminate = &unotype.Method{Name: "terminate", FunctionID: 3, Return: unotype.TypeBoolean}

	// GetComponents is com.sun.star.frame.XDesktop.getComponents, after
	// terminate=3, addTerminateListener=4 and removeTerminateListener=5
	// (offapi/com/sun/star/frame/XDesktop.idl:95). It returns an
	// XEnumerationAccess over the desktop's loaded components — NOT an
	// XEnumeration; createEnumeration must run before iterating. The component
	// count is the "accepts new loads" cleanliness probe: a healthy idle
	// Runtime must report zero.
	GetComponents = &unotype.Method{
		Name:       "getComponents",
		FunctionID: 6,
		Return:     XEnumerationAccess,
	}

	// CreateEnumeration is com.sun.star.container.XEnumerationAccess
	// .createEnumeration, the first own member after the inherited
	// XElementAccess members getElementType=3 and hasElements=4
	// (udkapi/com/sun/star/container/XEnumerationAccess.idl). Calling
	// XEnumeration members on the access object itself is a protocol error
	// that LibreOffice answers by terminating the bridge.
	CreateEnumeration = &unotype.Method{
		Name:       "createEnumeration",
		FunctionID: 5,
		Return:     XEnumeration,
	}

	// HasMoreElements is com.sun.star.container.XEnumeration.hasMoreElements,
	// the first own member after XInterface (udkapi/com/sun/star/container
	// /XEnumeration.idl:36-42).
	HasMoreElements = &unotype.Method{
		Name:       "hasMoreElements",
		FunctionID: 3,
		Return:     unotype.TypeBoolean,
	}
	// NextElement is XEnumeration.nextElement.
	NextElement = &unotype.Method{
		Name:       "nextElement",
		FunctionID: 4,
		Return:     unotype.TypeAny,
		Exceptions: []*unotype.Type{NoSuchElementException},
	}
)

// NewRegistry returns a registry holding every type the bootstrap and
// conversion chains need. Register all types before handing the registry to
// urp.NewConn: decoding resolves names lazily and is not safe against concurrent
// registration.
func NewRegistry() *unotype.Registry {
	r := urp.NewRegistry()
	for _, t := range []*unotype.Type{
		XComponentContext,
		XMultiComponentFactory,
		XMultiServiceFactory,
		XComponentLoader,
		XComponent,
		XEventListener,
		XStorable,
		XCloseable,
		XNameAccess,
		XServiceInfo,
		XDesktop,
		XEnumeration,
		XEnumerationAccess,
		PropertyState,
		PropertyValue,
		NamedValue,
		IOException,
		IllegalArgumentException,
		DisposedException,
		CloseVetoException,
		NoSuchElementException,
		WrappedTargetException,
		InteractionClassification,
		PasswordRequestMode,
		ClassifiedInteractionRequest,
		PasswordRequest,
		DocumentPasswordRequest,
		DocumentPasswordRequest2,
		DocumentMSPasswordRequest,
		DocumentMSPasswordRequest2,
	} {
		r.Register(t)
	}

	registerInteractionTypes(r)
	registerStreamTypes(r)
	registerTextTypes(r)
	return r
}

// PropertyValueOf builds a com.sun.star.beans.PropertyValue with a direct value.
func PropertyValueOf(name string, value unotype.Any) *unotype.Struct {
	return &unotype.Struct{
		Type: PropertyValue,
		Values: []any{
			name,
			int32(0),
			value,
			int32(0), // DIRECT_VALUE
		},
	}
}

// NamedValueOf builds a com.sun.star.beans.NamedValue wrapped in an any, which
// is the form sequence<any> arguments such as the configuration provider's
// nodepath require.
func NamedValueOf(name string, value unotype.Any) unotype.Any {
	return unotype.Any{
		Type: NamedValue,
		Value: &unotype.Struct{
			Type:   NamedValue,
			Values: []any{name, value},
		},
	}
}
