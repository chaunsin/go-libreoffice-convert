// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"testing"
)

func TestReorderArgsConvert(t *testing.T) {
	cases := []struct {
		name           string
		args           []string
		wantFormat     string
		wantPassword   string
		wantReadOnly   bool
		wantPositional []string
	}{
		{
			name:           "flags after positionals",
			args:           []string{"src.docx", "out.md", "--format", "md"},
			wantFormat:     "md",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "flag between positionals",
			args:           []string{"src.docx", "--format", "md", "out.md"},
			wantFormat:     "md",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "flags before positionals",
			args:           []string{"--format", "md", "src.docx", "out.md"},
			wantFormat:     "md",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "value flag after positionals",
			args:           []string{"src.docx", "out.md", "-p", "secret"},
			wantPassword:   "secret",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "equals form after positionals",
			args:           []string{"src.docx", "out.md", "--format=md"},
			wantFormat:     "md",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "bool flag after positionals",
			args:           []string{"src.docx", "out.md", "-r=false"},
			wantReadOnly:   false,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "bool flag without value keeps following positional",
			args:           []string{"src.docx", "-r", "out.md"},
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "last flag wins",
			args:           []string{"src.docx", "out.md", "-f", "pdf", "-f", "md"},
			wantFormat:     "md",
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "out.md"},
		},
		{
			name:           "double dash ends flag parsing",
			args:           []string{"src.docx", "--", "--format", "md"},
			wantReadOnly:   true,
			wantPositional: []string{"src.docx", "--format", "md"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var flags convertFlags

			fs := newConvertFlagSet(&flags)
			fs.SetOutput(flagOutputDiscard{})

			reordered, err := reorderArgs(fs, tc.args)
			if err != nil {
				t.Fatalf("reorderArgs: %v", err)
			}

			if err := fs.Parse(reordered); err != nil {
				t.Fatalf("Parse: %v", err)
			}

			if flags.format != tc.wantFormat {
				t.Errorf("format = %q, want %q", flags.format, tc.wantFormat)
			}

			if flags.password != tc.wantPassword {
				t.Errorf("password = %q, want %q", flags.password, tc.wantPassword)
			}

			if flags.readOnly != tc.wantReadOnly {
				t.Errorf("readOnly = %v, want %v", flags.readOnly, tc.wantReadOnly)
			}

			if got := fs.Args(); !reflect.DeepEqual(got, tc.wantPositional) {
				t.Errorf("positional = %q, want %q", got, tc.wantPositional)
			}
		})
	}
}

func TestReorderArgsBatch(t *testing.T) {
	var flags batchFlags

	fs := newBatchFlagSet(&flags)
	fs.SetOutput(flagOutputDiscard{})

	args := []string{"a.docx", "b.docx", "--format", "md", "-o", "out"}

	reordered, err := reorderArgs(fs, args)
	if err != nil {
		t.Fatalf("reorderArgs: %v", err)
	}

	if err := fs.Parse(reordered); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if flags.format != "md" || flags.outdir != "out" {
		t.Fatalf("format = %q, outdir = %q; want md / out", flags.format, flags.outdir)
	}

	if got := fs.Args(); !reflect.DeepEqual(got, []string{"a.docx", "b.docx"}) {
		t.Fatalf("positional = %q, want [a.docx b.docx]", got)
	}
}

func TestReorderArgsUnknownFlagStillErrors(t *testing.T) {
	var flags convertFlags

	fs := newConvertFlagSet(&flags)
	fs.SetOutput(flagOutputDiscard{})

	reordered, err := reorderArgs(fs, []string{"src.docx", "--bogus", "out.md"})
	if err != nil {
		t.Fatalf("reorderArgs: %v", err)
	}

	if err := fs.Parse(reordered); err == nil {
		t.Fatal("unknown flag was silently accepted")
	}
}

// TestReorderArgsTerminatorKeepsDashPath guards the "--" terminator: a path
// beginning with "-" after it must stay positional, not become a flag.
func TestReorderArgsTerminatorKeepsDashPath(t *testing.T) {
	var flags convertFlags

	fs := newConvertFlagSet(&flags)
	fs.SetOutput(flagOutputDiscard{})

	reordered, err := reorderArgs(fs, []string{"--format", "md", "--", "-weird-name.md", "out.md"})
	if err != nil {
		t.Fatalf("reorderArgs: %v", err)
	}

	if err := fs.Parse(reordered); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if flags.format != "md" {
		t.Fatalf("format = %q, want md", flags.format)
	}

	want := []string{"-weird-name.md", "out.md"}
	if got := fs.Args(); !reflect.DeepEqual(got, want) {
		t.Fatalf("positional = %q, want %q", got, want)
	}
}

// TestReorderArgsTrailingValueFlag guards against a value flag at the end
// stealing the first positional argument. reorderArgs must report it so the
// caller can emit a usage error instead of silently converting with a path
// string used as the format.
func TestReorderArgsTrailingValueFlag(t *testing.T) {
	for _, name := range []string{"-f", "--format", "-p", "--password"} {
		var flags convertFlags

		fs := newConvertFlagSet(&flags)
		fs.SetOutput(flagOutputDiscard{})

		_, err := reorderArgs(fs, []string{"a.docx", "b.docx", name})
		if err == nil {
			t.Fatalf("%s with no value was accepted", name)
		}
	}
}

// flagOutputDiscard keeps flag package diagnostics out of test output.
type flagOutputDiscard struct{}

func (flagOutputDiscard) Write(p []byte) (int, error) { return len(p), nil }
