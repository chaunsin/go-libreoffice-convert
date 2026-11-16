// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"os"
)

// helpUsage renders the structured help for the help subcommand.
func helpUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  lo-convert help [command]

Flags:
  -h, --help                 help for help

Display help for a command.
`)
}

// cmdHelp implements `help [command]`.
func cmdHelp(args []string, fs *flag.FlagSet) int {
	if len(args) == 0 {
		usage(fs)
		return exitOK
	}

	switch args[0] {
	case "convert":
		convertUsage()
		return exitOK
	case "batch":
		batchUsage()
		return exitOK
	case "filters", "capabilities":
		filtersUsage()
		return exitOK
	case "health":
		healthUsage()
		return exitOK
	case "version":
		versionUsage()
		return exitOK
	case "help", "-h", "--help":
		helpUsage()
		return exitOK
	default:
		fmt.Fprintf(os.Stderr, "lo-convert: unknown command %q\n", args[0])
		usage(fs)
		return exitUsage
	}
}
