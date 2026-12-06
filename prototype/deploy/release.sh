#!/usr/bin/env bash
# Build static srn binaries for six platforms into ../dist with a checksum file.
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=${OUT:-../dist}; mkdir -p "$OUT"
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${t%/*}; arch=${t#*/}; ext=; [[ $os == windows ]] && ext=.exe
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$OUT/srn-$os-$arch$ext" ./cmd/srn
  if GOOS=$os GOARCH=$arch go list -deps ./cmd/srn | grep -qE '^crypto/(tls|x509|rsa|ecdsa|ed25519|ecdh|elliptic|dsa)$'; then echo "classical crypto linked for $t"; exit 1; fi
done
(cd "$OUT" && shasum -a 256 srn-* > SHA256SUMS)
cat "$OUT/SHA256SUMS"
