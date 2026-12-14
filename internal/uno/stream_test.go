// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"bytes"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func TestSeekableStreamCallbacks(t *testing.T) {
	input := NewInputStream([]byte("abcdef"))
	if !input.SupportsInterface(XInputStream) || !input.SupportsInterface(XSeekable) || input.SupportsInterface(XOutputStream) || input.SupportsInterface(nil) {
		t.Fatal("wrong stream interface set")
	}

	for _, test := range []struct {
		name      string
		call      urp.IncomingCall
		result    any
		payload   []byte
		exception bool
	}{
		{"length", urp.IncomingCall{Method: getLengthXSeekable}, int64(6), nil, false},
		{"begin", urp.IncomingCall{Method: readBytesXInputStream, Args: []any{int32(3)}}, int32(3), []byte("abc"), false},
		{"position", urp.IncomingCall{Method: getPositionXSeekable}, int64(3), nil, false},
		{"available", urp.IncomingCall{Method: availableXInputStream}, int32(3), nil, false},
		{"skip", urp.IncomingCall{Method: skipBytesXInputStream, Args: []any{int32(1)}}, nil, nil, false},
		{"short read", urp.IncomingCall{Method: readSomeBytesXInputStream, Args: []any{int32(5)}}, int32(2), []byte("ef"), false},
		{"rewind", urp.IncomingCall{Method: seekXSeekable, Args: []any{int64(0)}}, nil, nil, false},
		{"invalid seek", urp.IncomingCall{Method: seekXSeekable, Args: []any{int64(7)}}, nil, nil, true},
		{"malformed read", urp.IncomingCall{Method: readBytesXInputStream}, nil, nil, true},
		{"close", urp.IncomingCall{Method: closeInputXInputStream}, nil, nil, false},
		{"closed read", urp.IncomingCall{Method: readBytesXInputStream, Args: []any{int32(1)}}, nil, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reply, err := input.Handle(&test.call)
			if err != nil || reply.Exception != test.exception {
				t.Fatalf("callback reply: %+v, %v", reply, err)
			}

			if !reply.Exception && reply.Return != test.result {
				t.Fatalf("return = %v, want %v", reply.Return, test.result)
			}

			if test.payload != nil {
				got, ok := reply.OutArgs[0].([]byte)
				if !ok || !bytes.Equal(got, test.payload) {
					t.Fatalf("out = %v, want %q", reply.OutArgs, test.payload)
				}
			}
		})
	}
}

func TestBoundedOutputStream(t *testing.T) {
	output := NewOutputStream(3)
	if !output.SupportsInterface(XOutputStream) || output.SupportsInterface(XSeekable) || output.SupportsInterface(nil) {
		t.Fatal("wrong output interface set")
	}

	for _, sample := range []struct {
		data      string
		exception bool
	}{{"abc", false}, {"d", true}} {
		reply, err := output.Handle(&urp.IncomingCall{
			Method: writeBytesXOutputStream, Args: []any{[]byte(sample.data)},
		})
		if err != nil || reply.Exception != sample.exception {
			t.Fatalf("write %q: %+v, %v", sample.data, reply, err)
		}
	}

	data, err := output.Result()
	if string(data) != "abc" || err == nil {
		t.Fatalf("sealed payload %q, error=%v", data, err)
	}

	reply, err := output.Handle(&urp.IncomingCall{Method: writeBytesXOutputStream, Args: []any{[]byte("X")}})
	if err != nil || !reply.Exception || string(data) != "abc" {
		t.Fatalf("late write mutated the payload: %q, %v", data, err)
	}
}
