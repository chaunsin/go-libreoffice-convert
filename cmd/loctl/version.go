// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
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

// buildInfo renders the three-part build identity shared by --version and the
// version subcommand. The first line keeps the historical output shape.
func buildInfo() string {
	info, _ := debug.ReadBuildInfo()
	id := resolveBuildInfo(buildIdentity{
		version:   Version,
		commit:    Commit,
		buildTime: BuildTime,
	}, info)

	return fmt.Sprintf("loctl (go-libreoffice-convert) %s\nbuild_time: %s\ncommit: %s",
		id.version, id.buildTime, id.commit)
}

// resolveBuildInfo fills values not injected via ldflags from Go build info:
// the module version (from `go install ...@version` or Go 1.24+ local VCS
// builds), VCS revision (shortened to 7 chars, with "-dirty" on modified
// trees) and VCS commit time. Remaining gaps default to dev / unknown.
func resolveBuildInfo(in buildIdentity, info *debug.BuildInfo) buildIdentity {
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

	return buildIdentity{
		version:   cmp.Or(in.version, mainVer, defaultBuildVersion),
		commit:    cmp.Or(in.commit, vcsRev, unknownBuildValue),
		buildTime: cmp.Or(in.buildTime, vcsTime, unknownBuildValue),
	}
}

// versionUsage renders the structured help for the version subcommand.
func versionUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  loctl version

Flags:
  -h, --help                 help for version

Print version and runtime info.

Notes:
  Global flags such as -e/--endpoint must precede the subcommand
  (e.g. 'loctl --remote -e 127.0.0.1:2002 version'). By default the CLI probes a local
  LibreOffice; -e/--endpoint only applies together with --remote.
  -t/--timeout also bounds the optional runtime probe (capped at 3s).
`)
}

// cmdVersion implements `version`: build identity (version / build time /
// commit hash) plus the connected Runtime version when a local or --remote
// Runtime is available (FR-11). The probe is optional; failures are not fatal.
func cmdVersion(ctx context.Context, args []string, cfg func() []loconvert.Option, timeout time.Duration) int {
	if code, ok := parseNoArgCommand("version", args, versionUsage); !ok {
		return code
	}

	_, _ = fmt.Fprintln(os.Stdout, buildInfo())

	// Bound the runtime probe with a short timeout (max 3s or user-specified)
	// so a slow or unreachable endpoint never hangs `loctl version`.
	probeTimeout := 3 * time.Second
	if timeout > 0 && timeout < probeTimeout {
		probeTimeout = timeout
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	c, err := newConverter(probeCtx, cfg()...)
	if err != nil {
		return exitOK // Runtime probe is optional here
	}
	defer closeConverter(c)

	rt, err := c.Runtime(probeCtx)
	if err != nil {
		return exitOK
	}

	_, _ = fmt.Fprintf(os.Stdout, "runtime: %s %s\n", rt.ProductName, rt.Version)
	return exitOK
}
