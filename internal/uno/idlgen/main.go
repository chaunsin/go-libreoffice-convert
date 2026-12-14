// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// The idlgen command derives the stream method descriptors consumed by URP
// from the LibreOffice IDL declaration order.
package main

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

type streamIDL struct {
	name   string
	digest string
}

type coreVersion struct {
	commit  string
	streams [3]streamIDL
}

// libreOfficeCore pins each stream IDL's raw SHA-256 under udkapi/com/sun/star/io.
// A checkout can have local edits even when HEAD points at the expected commit.
var libreOfficeCore = coreVersion{
	commit: "34554daa75201720d66f503661ab6a6ea558eb73",
	streams: [3]streamIDL{
		{"XInputStream", "a2fe6cb94fa97ad69df3e79d58716017deef840071182855ecda61c6a8c61d35"},
		{"XOutputStream", "65e243a60ead5917bd43e7d53bd5192eac61c9087f0961eccd931bbb27c57d37"},
		{"XSeekable", "7ca32c15aa930abebbcdfb86f4c9a40a85044abdcc5359f1655617605fcea006"},
	},
}

var (
	comments           = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
	interfaceBody      = regexp.MustCompile(`interface\s+(X\w+)\s*:\s*com::sun::star::uno::XInterface\s*\{([^{}]*)\}`)
	methodSignature    = regexp.MustCompile(`^\s*([\w<> ]+?)\s+(\w+)\s*\(([^)]*)\)`)
	parameterSignature = regexp.MustCompile(`^\s*\[(in|out|inout)\]\s*([\w<> ]+?)\s+\w+\s*$`)
)

type method struct {
	name    string
	ret     string
	in, out []string
}

func (version coreVersion) generate(core fs.FS) ([]byte, error) {
	var source strings.Builder
	fmt.Fprintf(&source, "// Copyright (c) 2026 chaunsin\n// SPDX-License-Identifier: Apache-2.0\n\n"+
		"// Code generated from LibreOffice core %s by idlgen. DO NOT EDIT.\n\n"+
		"package uno\n\nimport \"github.com/chaunsin/go-libreoffice-convert/internal/unotype\"\n\nvar (\n", version.commit)

	for _, input := range version.streams {
		name := input.name
		path := "udkapi/com/sun/star/io/" + name + ".idl"

		raw, err := fs.ReadFile(core, path)
		if err != nil {
			return nil, err
		}

		if digest := fmt.Sprintf("%x", sha256.Sum256(raw)); digest != input.digest {
			return nil, fmt.Errorf("%s: SHA-256 mismatch for LibreOffice core %s: got %s, want %s",
				path, version.commit, digest, input.digest)
		}

		methods, err := parseInterface(string(raw), name)
		if err != nil {
			return nil, err
		}

		fmt.Fprintf(&source, "%s = &unotype.Type{Class: unotype.ClassInterface, Name: %q}\n", name, "com.sun.star.io."+name)

		for index, m := range methods {
			fmt.Fprintf(&source, "%s%s = &unotype.Method{Name: %q, FunctionID: %d, Return: %s, In: %s, Out: %s}\n",
				m.name, name, m.name, index+3, m.ret, typeList(m.in), typeList(m.out))
		}
	}

	source.WriteString(")\n")
	return format.Source([]byte(source.String()))
}

func parseInterface(raw, name string) ([]method, error) {
	match := interfaceBody.FindStringSubmatch(comments.ReplaceAllString(raw, ""))
	if len(match) == 0 || match[1] != name {
		return nil, fmt.Errorf("expected %s directly inheriting XInterface", name)
	}

	var methods []method

	for declaration := range strings.SplitSeq(match[2], ";") {
		if strings.TrimSpace(declaration) == "" {
			continue
		}

		signature := methodSignature.FindStringSubmatch(declaration)
		if len(signature) == 0 {
			return nil, fmt.Errorf("%s: unsupported method declaration %q", name, declaration)
		}

		ret, err := goType(signature[1])
		if err != nil {
			return nil, err
		}

		m := method{name: signature[2], ret: ret}
		if strings.TrimSpace(signature[3]) != "" {
			for rawParam := range strings.SplitSeq(signature[3], ",") {
				param := parameterSignature.FindStringSubmatch(rawParam)
				if len(param) == 0 {
					return nil, fmt.Errorf("%s: unsupported parameter %q", m.name, rawParam)
				}

				kind, err := goType(param[2])
				if err != nil {
					return nil, err
				}

				if param[1] != "out" {
					m.in = append(m.in, kind)
				}

				if param[1] != "in" {
					m.out = append(m.out, kind)
				}
			}
		}

		methods = append(methods, m)
	}
	return methods, nil
}

func goType(raw string) (string, error) {
	kind := strings.Join(strings.Fields(raw), "")
	switch kind {
	case "void":
		return "unotype.TypeVoid", nil
	case "long":
		return "unotype.TypeLong", nil
	case "hyper":
		return "unotype.TypeHyper", nil
	case "sequence<byte>":
		return "unotype.SequenceOf(unotype.TypeByte)", nil
	default:
		return "", fmt.Errorf("unsupported IDL type %q", raw)
	}
}

func typeList(types []string) string {
	if len(types) == 0 {
		return "nil"
	}
	return "[]*unotype.Type{" + strings.Join(types, ", ") + "}"
}

func main() {
	core := flag.String("core", "../../references/libreoffice/core", "LibreOffice core source matching "+libreOfficeCore.commit)
	output := flag.String("out", "stream_idl.go", "generated Go file")

	flag.Parse()

	source, err := libreOfficeCore.generate(os.DirFS(*core))
	if err == nil {
		err = os.WriteFile(*output, source, 0o600)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
