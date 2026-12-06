#!/usr/bin/env bash
# Build the friend kit into ../dist/friend-kit (git-ignored):
#   binaries for six platforms + SHA256SUMS (deploy/release.sh), the kit files,
#   and one zip per platform with just what that friend needs.
set -euo pipefail
cd "$(dirname "$0")/.."                      # prototype/
root=$(git rev-parse --show-toplevel)
revision=$(git rev-parse HEAD)
dist="$root/dist"
OUT="$dist/friend-kit"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for arch in x64 arm64; do
  browser="$dist/SRN-Browser-windows-$arch.zip"
  [[ -f "$browser" ]] || { echo "Missing required Windows browser: $browser" >&2; exit 1; }
  unzip -q "$browser" -d "$tmp/$arch"
  app="$tmp/$arch/SRN Browser"
  if ! printf '%s\n' "$revision" | cmp -s - "$app/REVISION"; then
    echo "Windows $arch browser REVISION must match kit $revision" >&2; exit 1
  fi
  for payload in 'SRN Browser.exe' srn.exe README.txt testnet.conf; do
    [[ -s "$app/$payload" ]] || { echo "Missing Windows $arch file: $payload" >&2; exit 1; }
  done
  (cd "$app" && shasum -a 256 'SRN Browser.exe' srn.exe testnet.conf README.txt REVISION | cmp - SHA256SUMS) ||
    { echo "Windows $arch browser checksum manifest mismatch" >&2; exit 1; }
done
# Build binaries and copy kit files from the revision used for both browsers.
git -C "$root" archive "$revision" prototype/{cmd,internal,go.mod,go.sum,deploy,friend-kit} | tar -x -C "$tmp"
cd "$tmp/prototype"
rm -rf "$OUT"; mkdir -p "$OUT"
OUT=$OUT deploy/release.sh >/dev/null
FILES=(FRIEND-GUIDE.md friend-start.ps1 friend-start.sh params.json testnet.conf)
for f in "${FILES[@]}"; do cp "friend-kit/$f" "$OUT/"; done
cd "$OUT"
for t in windows-amd64 windows-arm64 darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  bin=srn-$t; [[ $t == windows-* ]] && bin=$bin.exe
  grep " $bin\$" SHA256SUMS > "SHA256SUMS.$t"
  scripts=(friend-start.sh); [[ $t == windows-* ]] && scripts=(friend-start.ps1)
  stage=$(mktemp -d); mkdir "$stage/srn-friend-kit"
  cp "$bin" "${scripts[@]}" FRIEND-GUIDE.md params.json testnet.conf "$stage/srn-friend-kit/"
  cp "SHA256SUMS.$t" "$stage/srn-friend-kit/SHA256SUMS"
  if [[ $t == windows-* ]]; then
    arch=${t#windows-}
    [[ $arch != amd64 ]] || arch=x64
    cp -R "$tmp/$arch/SRN Browser" "$stage/srn-friend-kit/"
  fi
  rm -f "srn-friend-kit-$t.zip"
  (cd "$stage" && zip -qrX - srn-friend-kit) > "srn-friend-kit-$t.zip"
  rm -rf "$stage" "SHA256SUMS.$t"
done
shasum -a 256 srn-friend-kit-*.zip > ZIPSUMS
cat SHA256SUMS ZIPSUMS
