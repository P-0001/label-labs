#!/usr/bin/env bash
# Fetch the pinned ONNX Runtime shared library for Linux/macOS builds.
# Usage: scripts/fetch-ort.sh <linux-x64|linux-arm64|osx-arm64> <outdir>
# Prints the path of the verified library. Idempotent.
set -euo pipefail

ORT_VERSION=1.32.0
NUPKG_URL="https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/${ORT_VERSION}/microsoft.ml.onnxruntime.${ORT_VERSION}.nupkg"
NUPKG_SHA256=a9150bc2992cbbb6722070da9910e1ffa989a8bfc67bdd5bb8e745ca755641db

platform=${1:-}
outdir=${2:-}
if [[ -z $platform || -z $outdir ]]; then
  echo "usage: $0 <linux-x64|linux-arm64|osx-arm64> <outdir>" >&2
  exit 2
fi

case $platform in
  linux-x64)   lib=libonnxruntime.so;    lib_sha256=4213d6d8c42ac4754865849cb139d31fc39127db6a326babf90bbc81a6eb52fc ;;
  linux-arm64) lib=libonnxruntime.so;    lib_sha256=fd1db07c49cb1ad11370ef4393a405eef959fa9622fb5b2880f85d025757e719 ;;
  osx-arm64)   lib=libonnxruntime.dylib; lib_sha256=21ff304871400e846a30c8a1165d15173add56598afb45f98227e2dfc716a497 ;;
  *) echo "unsupported platform: $platform (want linux-x64, linux-arm64 or osx-arm64)" >&2; exit 2 ;;
esac

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

mkdir -p "$outdir"
target="$outdir/$lib"

if [[ -f $target && $(sha256_of "$target") == "$lib_sha256" ]]; then
  echo "$target"
  exit 0
fi

# The nupkg is shared by all platforms; cache it one level above a per-platform outdir.
cache_dir=${ORT_CACHE_DIR:-$(dirname "$outdir")/.cache}
mkdir -p "$cache_dir"
nupkg="$cache_dir/onnxruntime-$ORT_VERSION.nupkg"

if [[ ! -f $nupkg || $(sha256_of "$nupkg") != "$NUPKG_SHA256" ]]; then
  tmp=$(mktemp "$cache_dir/download.XXXXXX")
  trap 'rm -f "$tmp"' EXIT
  echo "downloading ONNX Runtime $ORT_VERSION nupkg" >&2
  curl -fsSL --retry 3 -o "$tmp" "$NUPKG_URL"
  if [[ $(sha256_of "$tmp") != "$NUPKG_SHA256" ]]; then
    echo "nupkg SHA-256 mismatch" >&2
    exit 1
  fi
  mv "$tmp" "$nupkg"
  trap - EXIT
fi

member="runtimes/$platform/native/$lib"
tmpdir=$(mktemp -d "$cache_dir/extract.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT
unzip -qo "$nupkg" "$member" -d "$tmpdir"
if [[ $(sha256_of "$tmpdir/$member") != "$lib_sha256" ]]; then
  echo "$lib SHA-256 mismatch for $platform" >&2
  exit 1
fi
mv "$tmpdir/$member" "$target.tmp"
chmod 755 "$target.tmp"
mv "$target.tmp" "$target"
echo "$target"
