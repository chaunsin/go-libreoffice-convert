// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Code generated from LibreOffice core 34554daa75201720d66f503661ab6a6ea558eb73 by idlgen. DO NOT EDIT.

package uno

import "github.com/chaunsin/go-libreoffice-convert/internal/unotype"

var (
	XInputStream              = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.io.XInputStream"}
	readBytesXInputStream     = &unotype.Method{Name: "readBytes", FunctionID: 3, Return: unotype.TypeLong, In: []*unotype.Type{unotype.TypeLong}, Out: []*unotype.Type{unotype.SequenceOf(unotype.TypeByte)}}
	readSomeBytesXInputStream = &unotype.Method{Name: "readSomeBytes", FunctionID: 4, Return: unotype.TypeLong, In: []*unotype.Type{unotype.TypeLong}, Out: []*unotype.Type{unotype.SequenceOf(unotype.TypeByte)}}
	skipBytesXInputStream     = &unotype.Method{Name: "skipBytes", FunctionID: 5, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.TypeLong}, Out: nil}
	availableXInputStream     = &unotype.Method{Name: "available", FunctionID: 6, Return: unotype.TypeLong, In: nil, Out: nil}
	closeInputXInputStream    = &unotype.Method{Name: "closeInput", FunctionID: 7, Return: unotype.TypeVoid, In: nil, Out: nil}
	XOutputStream             = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.io.XOutputStream"}
	writeBytesXOutputStream   = &unotype.Method{Name: "writeBytes", FunctionID: 3, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.SequenceOf(unotype.TypeByte)}, Out: nil}
	flushXOutputStream        = &unotype.Method{Name: "flush", FunctionID: 4, Return: unotype.TypeVoid, In: nil, Out: nil}
	closeOutputXOutputStream  = &unotype.Method{Name: "closeOutput", FunctionID: 5, Return: unotype.TypeVoid, In: nil, Out: nil}
	XSeekable                 = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.io.XSeekable"}
	seekXSeekable             = &unotype.Method{Name: "seek", FunctionID: 3, Return: unotype.TypeVoid, In: []*unotype.Type{unotype.TypeHyper}, Out: nil}
	getPositionXSeekable      = &unotype.Method{Name: "getPosition", FunctionID: 4, Return: unotype.TypeHyper, In: nil, Out: nil}
	getLengthXSeekable        = &unotype.Method{Name: "getLength", FunctionID: 5, Return: unotype.TypeHyper, In: nil, Out: nil}
)
