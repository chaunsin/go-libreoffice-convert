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

			if err := fs.Parse(reorderArgs(fs, tc.args)); err != nil {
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
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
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

	if err := fs.Parse(reorderArgs(fs, []string{"src.docx", "--bogus", "out.md"})); err == nil {
		t.Fatal("unknown flag was silently accepted")
	}
}

// flagOutputDiscard keeps flag package diagnostics out of test output.
type flagOutputDiscard struct{}

func (flagOutputDiscard) Write(p []byte) (int, error) { return len(p), nil }
