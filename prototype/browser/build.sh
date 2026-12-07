#!/usr/bin/env bash
# Build "SRN Browser.app" (macOS, Apple Silicon or Intel) into ../dist (it stays there: never /Applications).
# Needs only the Swift compiler (Xcode command-line tools) and Go: no other dependencies.
# SRN_SRC=<dir with cmd/srn> builds the embedded srn from another tree (e.g. a clean worktree's prototype/).
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=../dist; APP="$OUT/SRN Browser.app"
rm -rf "$APP"; mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp browser/Info.plist "$APP/Contents/"
cp assets/srn-logo.svg "$APP/Contents/Resources/" # the SRN mark, shown only for verified srn pages
cp browser/wallet.html "$APP/Contents/Resources/"
cp browser/start.html "$APP/Contents/Resources/"   # the built-in start page (new tabs, homepage fallback)
cp browser/icon/SRNBrowser.icns "$APP/Contents/Resources/" # app icon (browser/icon/make-icon.swift makes it)
touch "$OUT/.metadata_never_index"                 # owner: keep dist/ out of Spotlight; never copied to /Applications
SRC="${SRN_SRC:-.}"; BIN="$(cd "$APP/Contents/MacOS" && pwd)/srn"
(cd "$SRC" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$BIN" ./cmd/srn)
if (cd "$SRC" && go list -deps ./cmd/srn) | grep -qE '^crypto/(tls|x509|rsa|ecdsa|ed25519|ecdh|elliptic|dsa)$'; then echo "classical crypto linked"; exit 1; fi
# Target the Info.plist minimum: swiftc otherwise targets the build Mac's own macOS, and older Macs refuse the app.
MIN=$(/usr/libexec/PlistBuddy -c 'Print :LSMinimumSystemVersion' browser/Info.plist)
swiftc -swift-version 5 -O -target "$(uname -m)-apple-macos$MIN" -o "$APP/Contents/MacOS/SRNBrowser" browser/*.swift -framework Cocoa -framework WebKit
codesign --force --sign - "$APP/Contents/MacOS/srn" "$APP" >/dev/null
echo "built $APP"
