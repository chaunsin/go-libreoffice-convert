// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"strings"
)

// boolFlag is the internal interface the standard flag package uses to tell
// boolean flags (which do not consume the next argument) from value flags.
// flag.BoolVar registers values that implement it.
type boolFlag interface {
	IsBoolFlag() bool
}

// reorderArgs moves flags ahead of positional arguments so flags may appear
// anywhere on the command line. The standard library's flag package stops
// parsing at the first non-flag argument, which otherwise makes the natural
// "convert SRC DST --format F" form fail with a misleading arity error.
//
// The relative order of flags and of positional arguments is preserved, so
// "last flag wins" semantics are unchanged. A bare "--" ends flag parsing;
// everything after it stays positional. Unknown flags are kept untouched for
// the flag package to report.
func reorderArgs(fs *flag.FlagSet, args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		a := args[i]

		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}

		if len(a) < 2 || a[0] != '-' {
			positionals = append(positionals, a)
			continue
		}

		// Split "-name" / "--name" from an optional "=value".
		name := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")

		name, _, hasValue := strings.Cut(name, "=")
		if hasValue || name == "" {
			// Self-contained (-n=v) or malformed; leave it to flag.Parse.
			flags = append(flags, a)
			continue
		}

		f := fs.Lookup(name)
		if f == nil {
			// Unknown flag: let flag.Parse surface the proper error. Do not
			// consume the next token — it may be a SRC/DST path.
			flags = append(flags, a)
			continue
		}

		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			flags = append(flags, a)
			continue
		}

		// Value flag in "-name value" form: keep the pair together.
		if i+1 < len(args) {
			flags = append(flags, a, args[i+1])
			i++
			continue
		}

		flags = append(flags, a)
	}

	return append(flags, positionals...)
}
