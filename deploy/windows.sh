#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
fruityhub="${FRUITYHUB_ROOT:-$(dirname "$root")/fl-studio-sync}"
target="${1:-192.168.1.126}"
version="$(sed -n 's/^const version = "\([0-9.]*\)"$/\1/p' "$root/package.go")"
archive="$root/dist/FruityTrack-$version-Windows-x64.zip"

[[ -s "$archive" ]] || { echo "Сначала соберите Windows ZIP: $archive" >&2; exit 1; }
[[ -x "$fruityhub/deploy/deploy-windows.sh" ]] || { echo "Укажите папку FruityHub в FRUITYHUB_ROOT" >&2; exit 1; }
unzip -tq "$archive"
exec "$fruityhub/deploy/deploy-windows.sh" "$target" -f "$archive"
