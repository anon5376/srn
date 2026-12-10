#!/bin/bash
# Build the SRN patches for Firefox: apply tree/ + patches/, ./mach build, then put the Go
# `srn` bridge binary next to the Firefox executable in the built app.
#
# Usage: build.sh [--force]      (--force is passed to apply.sh)
# Environment: SRN_FIREFOX=<checkout>  (required)
#              SRN_MAX_LOAD=<n>        (default 10; waits until the 1-minute load is at or below it)
# Prints the path of the runnable app on the last line.
# bash 3.2 compatible.

set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
PROTO=$(cd "$HERE/.." && pwd)
FF=${SRN_FIREFOX:?set SRN_FIREFOX to your mozilla-central checkout}
MAX_LOAD=${SRN_MAX_LOAD:-10}

die() { echo "build.sh: $*" >&2; exit 1; }

# Toolchains bootstrapped into ~/.mozbuild (see BUILD-NOTES.md); the mozconfig points
# RUSTC/CARGO at the rustup toolchain there.
export PATH="$HOME/.mozbuild/cargo/bin:$PATH"
PY=python3
for v in python3.14 python3.13 python3.12; do
  if command -v $v >/dev/null 2>&1; then PY=$v; break; fi
done

[ -f "$FF/mozconfig" ] || die "no $FF/mozconfig (see BUILD-NOTES.md)"
OBJ=$FF/obj-srn

/bin/bash "$HERE/apply.sh" "$@"

# Wait until the 1-minute load is at or below MAX_LOAD (the mozconfig caps jobs at 2).
while :; do
  load=$(sysctl -n vm.loadavg | awk '{print $2}')
  if awk -v l="$load" -v m="$MAX_LOAD" 'BEGIN { exit !(l <= m) }'; then break; fi
  echo "build.sh: load $load > $MAX_LOAD, waiting 60 s"
  sleep 60
done

start=$(date +%s)
(cd "$FF" && "$PY" ./mach build)
echo "build.sh: mach build took $(( ($(date +%s) - start) / 60 )) min"

APP=$(find "$OBJ/dist" -maxdepth 1 -name '*.app' -type d | head -1)
[ -n "$APP" ] || die "no .app under $OBJ/dist"
[ -e "$APP/Contents/MacOS/firefox" ] || die "$APP/Contents/MacOS/firefox missing"

# The bridge binary. GreBinD is the directory of the Firefox executable; in a local
# build Contents/MacOS/firefox may be a symlink into dist/bin, so put it in both.
(cd "$PROTO" && CGO_ENABLED=0 go build -trimpath -o "$APP/Contents/MacOS/srn" ./cmd/srn)
if [ -d "$OBJ/dist/bin" ]; then
  cp -f "$APP/Contents/MacOS/srn" "$OBJ/dist/bin/srn"
fi

echo "build.sh: run with: \"$APP/Contents/MacOS/firefox\" -profile <dir>   (or: cd $FF && $PY ./mach run)"
echo "$APP"
