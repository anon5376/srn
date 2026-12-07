#!/bin/sh
# Pick the srn binary for this CPU, then run it with the given arguments.
d=$(dirname "$0")
case "$(uname -m)" in
  x86_64|amd64) exec "$d/srn-linux-amd64" "$@" ;;
  aarch64|arm64) exec "$d/srn-linux-arm64" "$@" ;;
  *) echo "srn: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac
