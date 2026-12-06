#!/usr/bin/env bash
# Package one committed revision. Run from any directory on macOS or Linux (needs git, Go and the .NET 8 SDK).
set -euo pipefail
cd "$(dirname "$0")"
root=$(git rev-parse --show-toplevel)
[[ $# -le 1 ]] || { echo "Usage: $0 [revision]" >&2; exit 2; }
revision=${1:-HEAD}
commit=$(git rev-parse --verify --end-of-options "$revision^{commit}") || exit 1
for input in packaging/{package.sh,check-publish.pl,README.txt} Directory.Build.props \
    SrnBrowser/SrnBrowser.csproj SrnBrowser.Core/SrnBrowser.Core.csproj SrnBrowser/Resources/{icon.ico,start.html}; do
  if ! git cat-file -e "$commit:prototype/browser-win/$input" 2>/dev/null; then
    echo "Windows browser source is missing at $revision ($commit). Commit the complete prototype/browser-win directory first." >&2
    exit 1
  fi
done

dist="$root/dist"
mkdir -p "$dist"
tmp=$(mktemp -d "$dist/.browser-win.XXXXXXXX")
tree="$tmp/source"
cleanup() {
  if [[ -f "$tree/.git" ]]; then git -C "$root" worktree remove --force "$tree"; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
git worktree add --detach "$tree" "$commit"
echo "Packaging SRN Browser from $commit"
recipe="$tree/prototype/browser-win/packaging/package.sh"
bash "$recipe" "$tmp" "$dist"
