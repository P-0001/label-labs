#!/usr/bin/env bash
# Builds the Wails host for Linux (x64/arm64) or macOS (Apple Silicon) and packages it.
#
#   scripts/build-unix.sh [--platform linux-x64|linux-arm64|osx-arm64] [--dry-run] [--binary PATH]
#
#   --dry-run      validate the platform and version, print the plan, build nothing.
#   --binary PATH  package an already-built host binary: skips minify, the Go build and
#                  frontend staging (used to test packaging without GTK/Xcode).
#
# Linux output: dist/Label-Labs-<version>-linux-<x64|arm64>.tar.gz
# macOS output: dist/Label Labs.app and dist/Label-Labs-<version>-macos-arm64.zip
#
# macOS signing (all optional; without them the app is ad-hoc signed, which arm64 requires):
#   MACOS_SIGN_IDENTITY   e.g. "Developer ID Application: Name (TEAMID)"
#   APPLE_ID, APPLE_TEAM_ID, APPLE_APP_PASSWORD   notarize and staple when all three are set
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
platform=""
dry_run=0
prebuilt=""
while [[ $# -gt 0 ]]; do
  case $1 in
    --platform) platform=${2:?--platform needs a value}; shift 2 ;;
    --dry-run) dry_run=1; shift ;;
    --binary) prebuilt=${2:?--binary needs a path}; shift 2 ;;
    -h | --help) sed -n '2,15p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ -z $platform ]]; then
  os=$(uname -s)
  arch=$(uname -m)
  case "$os/$arch" in
    Linux/x86_64) platform=linux-x64 ;;
    Linux/aarch64 | Linux/arm64) platform=linux-arm64 ;;
    Darwin/arm64) platform=osx-arm64 ;;
    Darwin/x86_64) echo "Intel Macs are not supported; Label Labs ships for Apple Silicon (arm64) only." >&2; exit 1 ;;
    *) echo "unsupported platform: $os/$arch" >&2; exit 1 ;;
  esac
fi
case $platform in
  linux-x64 | linux-arm64 | osx-arm64) ;;
  *) echo "unsupported --platform '$platform' (want linux-x64, linux-arm64 or osx-arm64)" >&2; exit 1 ;;
esac

version=$(cd "$root" && bun -e 'console.log(JSON.parse(require("node:fs").readFileSync("package.json", "utf8")).version)')
# The version is interpolated into -ldflags and Info.plist, so reject anything odd.
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "package.json version '$version' is not x.y.z[-prerelease]" >&2
  exit 1
fi

# The update check reads GitHub Releases of owner/repo, derived from package.json "repository".
release_repo=$(cd "$root" && bun -e 'const r = JSON.parse(require("node:fs").readFileSync("package.json", "utf8")).repository; const u = typeof r === "string" ? r : (r && r.url) || ""; const m = u.match(/github\.com[\/:]([A-Za-z0-9._-]+\/[A-Za-z0-9._-]+?)(?:\.git)?\/?$/); console.log(m ? m[1] : "")')
if [[ ! $release_repo =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]]; then
  echo "package.json repository.url is not a github.com owner/repo URL" >&2
  exit 1
fi

goos=linux
[[ $platform == osx-* ]] && goos=darwin
goarch=amd64
[[ $platform == *arm64 ]] && goarch=arm64
dist="$root/dist"
bin_dir="$root/build/bin"
ort_dir="$root/build/ort/$platform"
frontend_out="$root/build/minified/src"
embedded_frontend="$root/backend/internal/frontend/assets/app"
binary="$bin_dir/label-labs"

echo "Label Labs $version for $platform"
if ((dry_run)); then
  echo "dry run: would build $binary, fetch ONNX Runtime into $ort_dir and package into $dist"
  exit 0
fi

mkdir -p "$bin_dir" "$dist"

if [[ -n $prebuilt ]]; then
  [[ -f $prebuilt ]] || { echo "--binary $prebuilt not found" >&2; exit 1; }
  cp "$prebuilt" "$binary"
else
  cleanup() { rm -rf "$embedded_frontend"; }
  trap cleanup EXIT
  (cd "$root" && bun run minify)
  [[ -d $frontend_out ]] || { echo "Minified frontend missing after bun run minify: $frontend_out" >&2; exit 1; }
  # Go embed patterns cannot reach outside their package tree, so stage the frontend
  # beneath the embed package for the duration of the build only.
  rm -rf "$embedded_frontend"
  cp -R "$frontend_out" "$embedded_frontend"
  # Drop any previous binary so a failed build can never be mistaken for a fresh one.
  rm -f "$binary"
  (cd "$root/backend" && CGO_ENABLED=1 GOOS=$goos GOARCH=$goarch go build -buildvcs=false -trimpath \
    -ldflags "-s -w -X main.version=$version -X main.releaseRepo=$release_repo" -o "$binary" ./cmd/labellabs-wails)
fi

"$root/scripts/fetch-ort.sh" "$platform" "$ort_dir"

package_linux() {
  local arch=${platform#linux-}
  local name="Label-Labs-$version-linux-$arch"
  local stage="$dist/$name"
  rm -rf "$stage" "$dist/$name.tar.gz"
  mkdir -p "$stage"
  install -m 755 "$binary" "$stage/label-labs"
  install -m 755 "$ort_dir/libonnxruntime.so" "$stage/libonnxruntime.so"
  cp "$root/build/linux/label-labs.desktop" "$stage/"
  install -m 755 "$root/build/linux/install.sh" "$stage/install.sh"
  cp -R "$root/build/linux/icons" "$stage/icons"
  cp "$root/LICENSE" "$stage/LICENSE"
  sed -e "s/@VERSION@/$version/g" -e "s/@ARCH@/$arch/g" "$root/build/linux/INSTALL.txt" >"$stage/INSTALL.txt"
  if tar --version 2>/dev/null | grep -q GNU; then
    tar -C "$dist" --owner=0 --group=0 --numeric-owner -czf "$dist/$name.tar.gz" "$name"
  else
    tar -C "$dist" -czf "$dist/$name.tar.gz" "$name"
  fi
  rm -rf "$stage"
  echo "Artifact: $dist/$name.tar.gz"
}

package_macos() {
  local app="$dist/Label Labs.app"
  local zip="$dist/Label-Labs-$version-macos-arm64.zip"
  rm -rf "$app" "$zip"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Frameworks" "$app/Contents/Resources"
  install -m 755 "$binary" "$app/Contents/MacOS/label-labs"
  install -m 755 "$ort_dir/libonnxruntime.dylib" "$app/Contents/Frameworks/libonnxruntime.dylib"
  cp "$root/build/darwin/icon.icns" "$app/Contents/Resources/icon.icns"
  sed "s/@VERSION@/$version/g" "$root/build/darwin/Info.plist" >"$app/Contents/Info.plist"
  cp "$root/LICENSE" "$app/Contents/Resources/LICENSE"

  if [[ -n ${MACOS_SIGN_IDENTITY:-} ]]; then
    # Sign inside-out: the dylib first, then the bundle (which seals the main binary).
    codesign --force --options runtime --timestamp -s "$MACOS_SIGN_IDENTITY" "$app/Contents/Frameworks/libonnxruntime.dylib"
    codesign --force --options runtime --timestamp --entitlements "$root/build/darwin/entitlements.plist" \
      -s "$MACOS_SIGN_IDENTITY" "$app"
  else
    echo "MACOS_SIGN_IDENTITY not set: ad-hoc signing (Gatekeeper will warn on other Macs)"
    codesign --force --deep -s - "$app"
  fi
  codesign --verify --deep --strict --verbose=2 "$app"

  ditto -c -k --keepParent "$app" "$zip"
  if [[ -n ${MACOS_SIGN_IDENTITY:-} && -n ${APPLE_ID:-} && -n ${APPLE_TEAM_ID:-} && -n ${APPLE_APP_PASSWORD:-} ]]; then
    local log
    log=$(xcrun notarytool submit "$zip" --apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" \
      --password "$APPLE_APP_PASSWORD" --wait 2>&1) || { echo "$log" >&2; exit 1; }
    echo "$log"
    # notarytool can exit 0 for a rejected submission, so check the verdict explicitly.
    grep -q 'status: Accepted' <<<"$log" || { echo "notarization was not accepted" >&2; exit 1; }
    xcrun stapler staple "$app"
    rm -f "$zip"
    ditto -c -k --keepParent "$app" "$zip"
  else
    echo "Notarization skipped (needs MACOS_SIGN_IDENTITY, APPLE_ID, APPLE_TEAM_ID, APPLE_APP_PASSWORD)"
  fi
  echo "Artifact: $app"
  echo "Artifact: $zip"
}

case $platform in
  linux-*) package_linux ;;
  osx-arm64) package_macos ;;
esac
