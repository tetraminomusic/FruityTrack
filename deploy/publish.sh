#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
fruityhub="${FRUITYHUB_ROOT:-$(dirname "$root")/fl-studio-sync}"
version="$(sed -n 's/^const version = "\([0-9.]*\)"$/\1/p' "$root/package.go")"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

for system in Windows-x64 macOS-AppleSilicon; do
  name="FruityTrack-$version-$system.zip"
  unzip -tq "$root/dist/$name"
  cp "$root/dist/$name" "$work/"
done

python3 - "$work" "$version" "$root/docs/releases/$version.md" <<'PYTHON'
import hashlib
import json
from pathlib import Path
import sys

folder, version, notes_file = Path(sys.argv[1]), sys.argv[2], Path(sys.argv[3])
files = {}
for platform, suffix in (('windows-amd64', 'Windows-x64'), ('darwin-arm64', 'macOS-AppleSilicon')):
    name = f'FruityTrack-{version}-{suffix}.zip'
    archive = folder / name
    checksum = hashlib.sha256()
    with archive.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            checksum.update(chunk)
    files[platform] = {'name': name, 'size': archive.stat().st_size, 'sha256': checksum.hexdigest()}
notes = ' '.join(line.removeprefix('- ').strip() for line in notes_file.read_text(encoding='utf-8').splitlines()
                 if line.startswith('- '))
manifest = {'product': 'FruityTrack', 'version': version, 'notes': notes, 'files': files}
(folder / 'latest.json').write_text(json.dumps(manifest, ensure_ascii=False) + '\n', encoding='utf-8')
with (folder / 'SHA256SUMS').open('w', encoding='utf-8') as sums:
    for package in files.values():
        sums.write(f"{package['sha256']}  {package['name']}\n")
PYTHON

if [[ "${1:-}" == --stage ]]; then
  output="${2:?Укажите папку канала обновлений}"
  mkdir -p "$output"
  cp "$work"/FruityTrack-*.zip "$output/"
  cp "$work/latest.json" "$output/"
  exit 0
fi

target="${1:-}"
if [[ -z "$target" && -f "$fruityhub/deploy/server.local" ]]; then
  target="$(awk '!/^[[:space:]]*#/ && NF {print $1; exit}' "$fruityhub/deploy/server.local")"
fi
[[ "$target" =~ ^[a-zA-Z0-9_.@:-]+$ && "$target" != -* ]] || { echo 'Укажите SSH-адрес сервера' >&2; exit 1; }
ssh_opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10)
remote_dir="$(ssh "${ssh_opts[@]}" "$target" 'mktemp -d /tmp/fruitytrack-release.XXXXXXXX')"
[[ "$remote_dir" =~ ^/tmp/fruitytrack-release\.[a-zA-Z0-9]+$ ]]
if ! scp -q "${ssh_opts[@]}" "$work"/* "$target:$remote_dir/"; then
  ssh "${ssh_opts[@]}" "$target" "rm -rf -- '$remote_dir'"
  exit 1
fi

ssh "${ssh_opts[@]}" "$target" "if [ \"\$(id -u)\" -eq 0 ]; then exec bash -s -- '$remote_dir'; else exec sudo -n bash -s -- '$remote_dir'; fi" <<'REMOTE'
set -euo pipefail
incoming="$1"
channel=/var/lib/uzbek-server/fruitytrack-updates
test -d /var/lib/uzbek-server
install -d -m 755 "$channel"
work=""
lock=""
cleanup() {
  [[ -z "$work" ]] || rm -rf -- "$work"
  [[ -z "$lock" ]] || rmdir "$lock"
  rm -rf -- "$incoming"
}
trap cleanup EXIT
mkdir "$channel/.publish-lock"
lock="$channel/.publish-lock"
cd "$incoming"
sha256sum --strict -c SHA256SUMS
for archive in FruityTrack-*.zip; do
  if [[ -e "$channel/$archive" ]] && ! cmp -s "$archive" "$channel/$archive"; then
    echo "Другая сборка с таким именем уже опубликована: $archive" >&2
    exit 1
  fi
done
work="$(mktemp -d "$channel/.publish.XXXXXXXX")"
for archive in FruityTrack-*.zip; do
  [[ -e "$channel/$archive" ]] && continue
  install -m 644 "$archive" "$work/$archive"
  mv "$work/$archive" "$channel/$archive"
done
install -m 644 latest.json "$work/latest.json"
mv -f "$work/latest.json" "$channel/latest.json"
echo 'Канал FruityTrack опубликован'
REMOTE
