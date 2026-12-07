#!/usr/bin/env bash
# Fetch the pinned Windows ML (ONNX Runtime) win-x64 natives and their license notices.
# Usage: scripts/fetch-winml.sh [outdir]   (default: build/winml/win-x64)
# Prints the output directory. Idempotent. Keep hashes in sync with fetch-winml.ps1.
set -euo pipefail

WINML_VERSION=2.5.96
NUPKG_URL="https://api.nuget.org/v3-flatcontainer/microsoft.windows.ai.machinelearning/${WINML_VERSION}/microsoft.windows.ai.machinelearning.${WINML_VERSION}.nupkg"
NUPKG_SHA256=35d6e84feb4142e8cecaf36704fa3ab0fc8251d892850fb80e8341f7d09653a3

outdir=${1:-build/winml/win-x64}

# name:sha256 of runtimes/win-x64/native/<name>
natives=(
  "onnxruntime.dll:f4904f839c48216fa98c83847a9eb8ded25e3258105630cad98916329a0538ef"
  "DirectML.dll:82c6e345cc62a9d1e06874aac4e3e1f990432a2baeae5888477933e26b2c0894"
  "Microsoft.Windows.AI.MachineLearning.dll:8205a572b36423860a7a584e67d6c4f2dd2ece497ab8a3c82129c114fb6d7be0"
)
# Redistribution notices at the package root; covered by the nupkg hash.
notices=(license.txt ThirdPartyNotices.txt)

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

mkdir -p "$outdir"

complete=1
for entry in "${natives[@]}"; do
  name=${entry%%:*}; want=${entry#*:}
  if [[ ! -f $outdir/$name || $(sha256_of "$outdir/$name") != "$want" ]]; then complete=0; fi
done
for n in "${notices[@]}"; do [[ -f $outdir/$n ]] || complete=0; done
if [[ $complete == 1 ]]; then
  echo "$outdir"
  exit 0
fi

cache_dir=${WINML_CACHE_DIR:-$(dirname "$outdir")/.cache}
mkdir -p "$cache_dir"
nupkg="$cache_dir/winml-$WINML_VERSION.nupkg"

if [[ ! -f $nupkg || $(sha256_of "$nupkg") != "$NUPKG_SHA256" ]]; then
  tmp=$(mktemp "$cache_dir/download.XXXXXX")
  trap 'rm -f "$tmp"' EXIT
  echo "downloading Windows ML $WINML_VERSION nupkg" >&2
  curl -fsSL --retry 3 -o "$tmp" "$NUPKG_URL"
  if [[ $(sha256_of "$tmp") != "$NUPKG_SHA256" ]]; then
    echo "nupkg SHA-256 mismatch" >&2
    exit 1
  fi
  mv "$tmp" "$nupkg"
  trap - EXIT
fi

tmpdir=$(mktemp -d "$cache_dir/extract.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT
members=()
for entry in "${natives[@]}"; do members+=("runtimes/win-x64/native/${entry%%:*}"); done
members+=("${notices[@]}")
unzip -qo "$nupkg" "${members[@]}" -d "$tmpdir"

for entry in "${natives[@]}"; do
  name=${entry%%:*}; want=${entry#*:}
  src="$tmpdir/runtimes/win-x64/native/$name"
  if [[ $(sha256_of "$src") != "$want" ]]; then
    echo "$name SHA-256 mismatch" >&2
    exit 1
  fi
  mv "$src" "$outdir/$name.tmp"
  mv "$outdir/$name.tmp" "$outdir/$name"
done
for n in "${notices[@]}"; do
  mv "$tmpdir/$n" "$outdir/$n.tmp"
  mv "$outdir/$n.tmp" "$outdir/$n"
done
echo "$outdir"
