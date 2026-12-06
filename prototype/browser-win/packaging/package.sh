#!/usr/bin/env bash
# Called by build.sh from a fresh detached worktree.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$1
dist=$2
revision=$(git rev-parse HEAD)
checkout=$(git rev-parse --show-toplevel)
export GOMAXPROCS=2 DOTNET_PROCESSOR_COUNT=2
for arch in x64 arm64; do
  rid="win-$arch"
  goarch=$arch
  [[ $arch != x64 ]] || goarch=amd64
  output="$tmp/$rid"
  stage="$output/SRN Browser"
  mkdir -p "$stage"
  GOOS=windows GOARCH="$goarch" CGO_ENABLED=0 go -C .. build -p 2 -trimpath -ldflags "-s -w" -o "$stage/srn.exe" ./cmd/srn
  dotnet publish SrnBrowser -c Release -r "$rid" --self-contained -p:PublishSingleFile=true -m:1 -o "$output/publish"
  exe="$output/publish/SrnBrowser.exe"
  cp "$exe" "$stage/SRN Browser.exe"
  cp ../friend-kit/testnet.conf packaging/README.txt "$stage/"
  printf '%s\n' "$revision" > "$stage/REVISION"
  (cd "$stage" && shasum -a 256 'SRN Browser.exe' srn.exe testnet.conf README.txt REVISION > SHA256SUMS)
  archive="$tmp/SRN-Browser-windows-$arch.zip"
  (cd "$output" && zip -qX "$archive" 'SRN Browser/SRN Browser.exe' 'SRN Browser/srn.exe' \
    'SRN Browser/testnet.conf' 'SRN Browser/README.txt' 'SRN Browser/REVISION' 'SRN Browser/SHA256SUMS')
  unzip -q "$archive" -d "$output/verify"
  verified="$output/verify/SRN Browser"
  (cd "$verified" && cmp SHA256SUMS "$stage/SHA256SUMS" && shasum -a 256 -c SHA256SUMS)
  perl packaging/check-publish.pl "$(dirname "$dist")" "$checkout" "$tmp" "$verified/SRN Browser.exe" \
    "SrnBrowser/bin/Release/net8.0-windows/$rid/WebView2Loader.dll" "$verified"/*
done
for arch in x64 arm64; do
  mv -f "$tmp/SRN-Browser-windows-$arch.zip" "$dist/"
done
(cd "$dist" && shasum -a 256 SRN-Browser-windows-{x64,arm64}.zip)
