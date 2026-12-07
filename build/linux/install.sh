#!/usr/bin/env bash
# Installs this extracted Label Labs directory. PREFIX defaults to ~/.local.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
prefix=${PREFIX:-$HOME/.local}
app="$prefix/lib/label-labs"

mkdir -p "$app" "$prefix/bin" "$prefix/share/applications" "$prefix/share/icons"
install -m 755 "$here/label-labs" "$app/label-labs"
install -m 755 "$here/libonnxruntime.so" "$app/libonnxruntime.so"
ln -sf "$app/label-labs" "$prefix/bin/label-labs"
cp -R "$here/icons/hicolor" "$prefix/share/icons/"
# Quoted so a PREFIX or $HOME with spaces still yields a valid Exec line.
sed "s|^Exec=.*|Exec=\"$app/label-labs\"|""$here/label-labs.desktop" >"$prefix/share/applications/label-labs.desktop"
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$prefix/share/applications" || true
command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t "$prefix/share/icons/hicolor" || true
echo "Installed to $app (launcher: $prefix/share/applications/label-labs.desktop)"
