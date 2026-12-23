// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// boolFlag is the internal interface the standard flag package uses to tell
// boolean flags (which do not consume the next argument) from value flags.
// flag.BoolVar registers values that implement it.
type boolFlag interface {
	IsBoolFlag() bool
}

// parseFlags parses args under the CLI error contract. The standard flag
// package writes its own error text to fs.Output and calls fs.Usage directly,
// so both are suppressed during Parse and re-emitted here: parse errors get
// the "loctl: " prefix followed by the command usage, while -h/--help prints
// the usage alone and succeeds. The second result tells the caller whether to
// continue.
func parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	usage := fs.Usage

	fs.SetOutput(io.Discard)
	fs.Usage = func() {}

	err := fs.Parse(args)
	fs.Usage = usage

	if errors.Is(err, flag.ErrHelp) {
		if usage != nil {
			usage()
		}
		return exitOK, false
	}

	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: %v\n", err)

		if usage != nil {
			usage()
		}
		return exitUsage, false
	}
	return exitOK, true
}

// parseFileArgs handles interspersed file paths and flags. The second result
// tells the caller whether to continue after a usage error or help request.
func parseFileArgs(fs *flag.FlagSet, args []string) (int, bool) {
	reordered, err := reorderArgs(fs, args)
	if err != nil {
		return failUsage("%v", err), false
	}
	return parseFlags(fs, reordered)
}

// reorderArgs moves flags ahead of positional arguments so flags may appear
// anywhere on the command line. The standard library's flag package stops
// parsing at the first non-flag argument, which otherwise makes the natural
// "convert SRC DST --format F" form fail with a misleading arity error.
//
// The relative order of flags and of positional arguments is preserved, so
// "last flag wins" semantics are unchanged. A bare "--" is kept as the last
// flag so everything after it stays positional, even if it starts with "-".
// Unknown flags are kept untouched for the flag package to report.
//
// A value flag that is the final token with no value cannot be reordered:
// moving it ahead of the positionals would make it consume the first one.
// Such a flag is reported as an error instead of being silently misparsed.
func reorderArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		a := args[i]

		if a == "--" {
			// Keep the terminator itself so flag.Parse stops before the
			// remaining positionals, even when they start with "-".
			flags = append(flags, "--")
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
		if i+1 >= len(args) {
			return nil, fmt.Errorf("flag needs an argument: -%s", name)
		}

		flags = append(flags, a, args[i+1])
		i++
	}

	return append(flags, positionals...), nil
}
