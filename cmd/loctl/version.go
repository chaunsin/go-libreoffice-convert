// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	defaultBuildVersion = "dev"
	unknownBuildValue   = "unknown"
	shortCommitLen      = 7
)

// Version, Commit and BuildTime are build identity vars injected via
// -ldflags "-X main.Version=... -X main.Commit=... -X main.BuildTime=...".
// Unset values fall back to runtime/debug build info and then dev/unknown.
var (
	Version   string
	Commit    string
	BuildTime string
)

type buildIdentity struct {
	version   string
	commit    string
	buildTime string
}

// buildInfo formats the CLI version, filling gaps in the injected values
// from the module version and VCS metadata embedded by Go.
func buildInfo(in buildIdentity, info *debug.BuildInfo) string {
	in.version = strings.TrimSpace(in.version)
	in.commit = strings.TrimSpace(in.commit)
	in.buildTime = strings.TrimSpace(in.buildTime)

	var mainVer, vcsRev, vcsTime string

	if info != nil && (in.version == "" || in.commit == "" || in.buildTime == "") {
		if v := strings.TrimSpace(info.Main.Version); v != "(devel)" {
			mainVer = v
		}

		var vcsModified bool

		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				vcsRev = strings.TrimSpace(setting.Value)
			case "vcs.time":
				vcsTime = strings.TrimSpace(setting.Value)
			case "vcs.modified":
				vcsModified = setting.Value == "true"
			}
		}

		if vcsRev != "" {
			vcsRev = vcsRev[:min(len(vcsRev), shortCommitLen)]
			if vcsModified {
				vcsRev += "-dirty"
			}
		}
	}

	return fmt.Sprintf(`loctl (go-libreoffice-convert)
  version:     %s
  build_time:  %s
  commit:      %s
  go_version:  %s
  os_arch:     %s/%s`,
		cmp.Or(in.version, mainVer, defaultBuildVersion),
		cmp.Or(in.buildTime, vcsTime, unknownBuildValue),
		cmp.Or(in.commit, vcsRev, unknownBuildValue),
		runtime.Version(), runtime.GOOS, runtime.GOARCH,
	)
}

// versionUsage renders the structured help for the version subcommand.
func versionUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  loctl version

Flags:
  -h, --help                 help for version

Print the CLI version, build time, Git commit, Go version and OS/Arch.
Like 'loctl -v' and 'loctl --version', this never starts or connects to LibreOffice.
`)
}

func cmdVersion(args []string) int {
	if code, ok := parseNoArgCommand("version", args, versionUsage); !ok {
		return code
	}

	info, _ := debug.ReadBuildInfo()

	id := buildIdentity{version: Version, commit: Commit, buildTime: BuildTime}
	if _, err := fmt.Fprintln(os.Stdout, buildInfo(id, info)); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: version: %v\n", err)
		return exitFailed
	}
	return exitOK
}
