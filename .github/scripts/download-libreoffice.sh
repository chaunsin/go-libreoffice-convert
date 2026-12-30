#!/usr/bin/env bash
# Copyright (c) 2026 chaunsin
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

version=$1
output=$2

# Pin the official stable .sha256 values. Stable mirrors use the release
# number (e.g. 26.8.3), while the archive includes the build number (26.8.3.1).
case "$RUNNER_OS/$version" in
  Linux/26.8.3.1)   sha=e7cd3538e85818ff9dd9bb65386769fde927011242aace5a144989f4000dcabf ;;
  Linux/26.2.7.2)   sha=8cd04a88396a9230264ff784ec89cc090cbfd0960c192483ba2b80fa53939416 ;;
  Windows/26.8.3.1) sha=0e6918c273eabbdbbd800ee0dacbbf130a14c13c2e4cec861b06dd59e015bf94 ;;
  *) echo "Unsupported LibreOffice package: $RUNNER_OS/$version" >&2; exit 1 ;;
esac

verify() {
  local digest
  digest=$(sha256sum < "$output") || return 1
  if [[ ${digest%% *} != "$sha" ]]; then
    echo "LibreOffice $version SHA-256 mismatch: ${digest%% *}, expected $sha" >&2
    return 1
  fi
}

download() {
  curl -fsSL --connect-timeout 15 --max-time 240 --retry 2 --retry-delay 3 \
    -o "$output" -- "$1" && verify
}

if [[ -n ${LO_URL:-} ]]; then
  download "$LO_URL"
  exit 0
fi

if [[ -f $output ]] && verify; then
  echo "Using verified LibreOffice $version from cache"
  exit 0
fi

if [[ $RUNNER_OS == Windows ]]; then
  platform=win
  suffix=Win_x86-64.msi
else
  platform=deb
  suffix=Linux_x86-64_deb.tar.gz
fi

archive="https://downloadarchive.documentfoundation.org/libreoffice/old/$version/$platform/x86_64"
if ! download "$archive/LibreOffice_${version}_$suffix"; then
  release=${version%.*}
  echo "Archive unavailable or invalid for $version, trying the official $release mirrors" >&2
  stable="https://download.documentfoundation.org/libreoffice/stable/$release/$platform/x86_64"
  download "$stable/LibreOffice_${release}_$suffix"
fi
