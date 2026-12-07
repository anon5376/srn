#!/usr/bin/env bash
# Build the friend kit into ../dist/friend-kit (git-ignored):
#   binaries for six platforms + SHA256SUMS (deploy/release.sh), the kit files,
#   and one zip per platform with just what that friend needs.
# RELEASE=../dist/release-v0.1.0 build-kit.sh packs a published release instead:
#   its srn-* binaries and Windows browser zips (checked against its SHA256SUMS),
#   with the kit files from the revision in the browsers' REVISION file.
set -euo pipefail
RELEASE=${RELEASE:+$(cd "$RELEASE" && pwd)}  # absolute, before the cd below
cd "$(dirname "$0")/.."                      # prototype/
root=$(git rev-parse --show-toplevel)
dist="$root/dist"
if [[ -n $RELEASE ]]; then
  (cd "$RELEASE" && shasum -a 256 -c SHA256SUMS >/dev/null) || { echo "$RELEASE/SHA256SUMS does not match" >&2; exit 1; }
  src=$RELEASE
  revision=$(unzip -p "$RELEASE/SRN-Browser-windows-x64.zip" "SRN Browser/REVISION")
  revision=$(git rev-parse --verify "$revision^{commit}")
else
  src=$dist
  revision=$(git rev-parse HEAD)
fi
OUT="$dist/friend-kit"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for arch in x64 arm64; do
  browser="$src/SRN-Browser-windows-$arch.zip"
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
if [[ -n $RELEASE ]]; then
  cp "$RELEASE"/srn-* "$OUT/"
  grep -E ' srn-[a-z0-9-]+(\.exe)?$' "$RELEASE/SHA256SUMS" > "$OUT/SHA256SUMS"
  [[ $(wc -l < "$OUT/SHA256SUMS") -eq 6 ]] || { echo "release needs six srn binaries" >&2; exit 1; }
else
  OUT=$OUT deploy/release.sh >/dev/null
fi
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
