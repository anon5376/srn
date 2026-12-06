#!/bin/bash
# Apply the SRN changes to the Firefox checkout.
#
#   prototype/firefox/tree/<path>        new files, copied to <checkout>/<path>
#   prototype/firefox/patches/NN-*.patch edits to existing files, -p1 against BASE, applied in order
#
# Usage: apply.sh [--force] [--dry-run]
#   --force    overwrite local edits in the files the patches touch (they are reset to
#              BASE + patches) and go ahead even if other tracked files are modified
#              (those are left alone).
#   --dry-run  check the patches and report what would change; write nothing.
#
# Idempotent: when the checkout already holds exactly BASE + tree + patches, it does
# nothing. Files whose content is already right are not rewritten, so their mtimes do
# not change and an incremental build stays small.
#
# The patches are applied to a scratch git index first, so a patch that fails leaves
# the checkout untouched. State from the last run is kept in <checkout>/.git/srn-apply.state
# so that a file that drops out of tree/ or patches/ goes back to BASE (or is removed)
# on the next run, if it still holds what this script wrote.
#
# Environment: SRN_FIREFOX=<checkout>  (required)
#              SRN_BASE=<commit>       (default 3b9fb2f9da; for testing)
# bash 3.2 compatible.

set -eu

BASE=${SRN_BASE:-3b9fb2f9da}
HERE=$(cd "$(dirname "$0")" && pwd)
FF=${SRN_FIREFOX:?set SRN_FIREFOX to your mozilla-central checkout}
TREE=$HERE/tree
PATCHES=$HERE/patches

FORCE=0
DRY=0
for a in "$@"; do
  case $a in
    --force) FORCE=1 ;;
    --dry-run) DRY=1 ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "apply.sh: unknown argument: $a" >&2; exit 2 ;;
  esac
done

die() { echo "apply.sh: $*" >&2; exit 1; }

[ -d "$FF/.git" ] || die "no git checkout at $FF"
cd "$FF"
git cat-file -e "$BASE^{commit}" 2>/dev/null || die "base commit $BASE not in $FF"

STATE=$FF/.git/srn-apply.state
WORK=$(mktemp -d "${TMPDIR:-/tmp}/srn-apply.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
IDX=$WORK/index

# 1. Build the target state of the patched files in a scratch index: BASE + patches.
GIT_INDEX_FILE=$IDX git read-tree "$BASE"
NPATCH=0
if [ -d "$PATCHES" ]; then
  for p in $(ls "$PATCHES" | grep '\.patch$' | LC_ALL=C sort); do
    if ! GIT_INDEX_FILE=$IDX git apply --cached "$PATCHES/$p" 2>"$WORK/err"; then
      cat "$WORK/err" >&2
      die "patch $p does not apply on BASE + the patches before it; checkout untouched"
    fi
    NPATCH=$((NPATCH + 1))
  done
fi

# "<status>\t<path>" for every file the patches add (A), modify (M) or delete (D).
GIT_INDEX_FILE=$IDX git diff-index --cached --no-renames --name-status "$BASE" >"$WORK/patched"

# "<path>\t<mode>\t<blob>" wanted in the checkout (patched files, A/M only).
GIT_INDEX_FILE=$IDX git ls-files -s >"$WORK/idx"
awk -F'\t' 'NR==FNR { if ($1=="A"||$1=="M") want[$2]=1; next }
             { split($1, f, " "); if ($2 in want) print $2 "\t" f[1] "\t" f[2] }' \
  "$WORK/patched" "$WORK/idx" >"$WORK/want"

# Tree files: "<relpath>" list.
: >"$WORK/treelist"
if [ -d "$TREE" ]; then
  (cd "$TREE" && find . -type f ! -name .DS_Store ! -name '*.orig' ! -name '*.rej' | sed 's|^\./||' | LC_ALL=C sort) >"$WORK/treelist"
fi

# A path must not be both a tree file and a patch target.
cut -f2 "$WORK/patched" | LC_ALL=C sort >"$WORK/patchedpaths"
both=$(LC_ALL=C comm -12 "$WORK/patchedpaths" "$WORK/treelist")
[ -z "$both" ] || die "these paths are in both tree/ and patches/: $both"

blob_of() { # current checkout content as a blob id, or "-" if missing
  if [ -f "$1" ]; then git hash-object -- "$1"; else echo -; fi
}
base_blob() { # blob id at BASE, or "-" if the path is not in BASE
  git rev-parse -q --verify "$BASE:$1" 2>/dev/null || echo -
}

# 2. Previous run: paths it wrote that are no longer managed go back to BASE (or are removed).
: >"$WORK/stale"
if [ -f "$STATE" ]; then
  while IFS="$(printf '\t')" read -r kind blob path; do
    [ -n "$path" ] || continue
    if grep -Fxq -- "$path" "$WORK/patchedpaths" || grep -Fxq -- "$path" "$WORK/treelist"; then
      continue
    fi
    printf '%s\t%s\n' "$blob" "$path" >>"$WORK/stale"
  done <"$STATE"
fi

# 3. Classify every managed path: ok (already right), write (pristine or ours), foreign (someone else's edit).
CHANGES=0
FOREIGN=0
: >"$WORK/plan"   # "<action>\t<arg>\t<path>"
while IFS="$(printf '\t')" read -r st path; do
  cur=$(blob_of "$path")
  base=$(base_blob "$path")
  if [ "$st" = D ]; then
    if [ "$cur" = - ]; then continue; fi
    [ "$cur" = "$base" ] || { echo "local edits in $path (a patch deletes it)" >&2; FOREIGN=1; }
    printf 'rm\t-\t%s\n' "$path" >>"$WORK/plan"; CHANGES=$((CHANGES + 1)); continue
  fi
  mode=$(awk -F'\t' -v p="$path" '$1 == p { print $2; exit }' "$WORK/want")
  want=$(awk -F'\t' -v p="$path" '$1 == p { print $3; exit }' "$WORK/want")
  [ "$cur" = "$want" ] && continue
  if [ "$cur" != "$base" ]; then
    echo "local edits in $path (neither BASE nor BASE+patches)" >&2; FOREIGN=1
  fi
  printf 'blob\t%s %s\t%s\n' "$mode" "$want" "$path" >>"$WORK/plan"; CHANGES=$((CHANGES + 1))
done <"$WORK/patched"

while IFS= read -r rel; do
  [ -n "$rel" ] || continue
  if [ -f "$rel" ] && cmp -s "$TREE/$rel" "$rel"; then continue; fi
  if [ -f "$rel" ]; then
    cur=$(blob_of "$rel")
    base=$(base_blob "$rel")
    ours=-
    [ -f "$STATE" ] && ours=$(awk -F'\t' -v p="$rel" '$1 == "tree" && $3 == p { print $2; exit }' "$STATE")
    [ -n "$ours" ] || ours=-
    if [ "$cur" != "$base" ] && [ "$cur" != "$ours" ]; then
      echo "local edits in $rel (differs from tree/ and from what apply.sh last wrote)" >&2; FOREIGN=1
    fi
  fi
  printf 'copy\t-\t%s\n' "$rel" >>"$WORK/plan"; CHANGES=$((CHANGES + 1))
done <"$WORK/treelist"

while IFS="$(printf '\t')" read -r blob path; do
  cur=$(blob_of "$path")
  base=$(base_blob "$path")
  [ "$cur" = "$base" ] && continue
  if [ "$cur" != "$blob" ]; then
    echo "note: $path dropped out of tree/ or patches/ but was edited since; left as is" >&2
    continue
  fi
  if [ "$base" = - ]; then
    printf 'rm\t-\t%s\n' "$path" >>"$WORK/plan"
  else
    printf 'restore\t-\t%s\n' "$path" >>"$WORK/plan"
  fi
  CHANGES=$((CHANGES + 1))
done <"$WORK/stale"

# 4. Other tracked files modified relative to BASE: not ours.
cat "$WORK/patchedpaths" "$WORK/treelist" >"$WORK/managed"
cut -f2 "$WORK/stale" >>"$WORK/managed"
LC_ALL=C sort -u "$WORK/managed" -o "$WORK/managed"
git diff --name-only "$BASE" -- . | LC_ALL=C sort >"$WORK/dirty"
OTHER=$(LC_ALL=C comm -23 "$WORK/dirty" "$WORK/managed")

echo "apply.sh: $FF  base $BASE  patches $NPATCH  tree files $(wc -l <"$WORK/treelist" | tr -d ' ')  changes $CHANGES"

if [ -n "$OTHER" ]; then
  echo "tracked files modified outside tree/ and patches/:" >&2
  echo "$OTHER" | sed 's/^/  /' >&2
  [ $FORCE = 1 ] || die "checkout is dirty; commit/stash that work or rerun with --force (it is left alone)"
fi
if [ $FOREIGN = 1 ] && [ $FORCE = 0 ]; then
  die "local edits in managed files (listed above); rerun with --force to reset them to BASE + patches"
fi

if [ $DRY = 1 ]; then
  awk -F'\t' '{ printf "  %-8s %s\n", $1, $3 }' "$WORK/plan"
  echo "apply.sh: dry run, nothing written"
  exit 0
fi

# 5. Write.
while IFS="$(printf '\t')" read -r action arg path; do
  case $action in
    blob)
      mode=${arg%% *}; blob=${arg#* }
      mkdir -p "$(dirname "$path")"
      git cat-file blob "$blob" >"$path.srn-tmp"
      if [ "$mode" = 100755 ]; then chmod 755 "$path.srn-tmp"; else chmod 644 "$path.srn-tmp"; fi
      mv -f "$path.srn-tmp" "$path"
      echo "  patched  $path" ;;
    copy)
      mkdir -p "$(dirname "$path")"
      cp -f "$TREE/$path" "$path"
      echo "  copied   $path" ;;
    restore)
      git checkout "$BASE" -- "$path"
      git reset -q -- "$path" 2>/dev/null || true
      echo "  restored $path (no longer managed)" ;;
    rm)
      rm -f -- "$path"
      echo "  removed  $path" ;;
  esac
done <"$WORK/plan"

# 6. Record what this run manages, with the content it left there.
: >"$STATE.new"
while IFS="$(printf '\t')" read -r st path; do
  printf 'patch\t%s\t%s\n' "$(blob_of "$path")" "$path" >>"$STATE.new"
done <"$WORK/patched"
while IFS= read -r rel; do
  [ -n "$rel" ] || continue
  printf 'tree\t%s\t%s\n' "$(blob_of "$rel")" "$rel" >>"$STATE.new"
done <"$WORK/treelist"
mv -f "$STATE.new" "$STATE"

if [ $CHANGES = 0 ]; then
  echo "apply.sh: already applied, nothing to do"
else
  echo "apply.sh: done"
fi
