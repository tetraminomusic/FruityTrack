#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
case "${1:-$(uname -m)}" in
  arm64) arch=arm64; mach_arch=arm64; platform=AppleSilicon ;;
  x86_64|amd64) arch=amd64; mach_arch=x86_64; platform=Intel ;;
  *) echo "Unsupported macOS architecture" >&2; exit 1 ;;
esac

version="$(sed -n 's/^const version = "\([0-9.]*\)"$/\1/p' package.go)"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid app version in package.go: $version" >&2; exit 1; }
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
app="$work/FruityTrack.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" dist
cp packaging/macos/Info.plist "$app/Contents/"
cp packaging/macos/FruityTrack.icns "$app/Contents/Resources/"
cp LICENSE "$app/Contents/Resources/LICENSE.txt"
for key in CFBundleVersion CFBundleShortVersionString; do
  plist_version="$(/usr/libexec/PlistBuddy -c "Print $key" "$app/Contents/Info.plist")"
  [[ "$plist_version" == "$version" ]] || { echo "$key is $plist_version, expected $version" >&2; exit 1; }
done

min_os="$(/usr/libexec/PlistBuddy -c 'Print LSMinimumSystemVersion' "$app/Contents/Info.plist")"
CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" MACOSX_DEPLOYMENT_TARGET="$min_os" \
  go build -trimpath -ldflags '-s -w' -o "$app/Contents/MacOS/FruityTrack" .
lipo -verify_arch "$mach_arch" "$app/Contents/MacOS/FruityTrack"
codesign --force --sign - "$app"
codesign --verify --strict "$app"
ditto -c -k --norsrc --keepParent "$app" "$work/FruityTrack.zip"
mv "$work/FruityTrack.zip" "dist/FruityTrack-$version-macOS-$platform.zip"
