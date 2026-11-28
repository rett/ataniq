#!/usr/bin/env bash
# Build the Ataniq documentation site on this machine the way .github/workflows/pages.yml does: take Qargi's
# generator from a checkout of the Qargi repository at the pinned tag, take Ataniq's sources of the release from
# a checkout of the Ataniq repository, then check the pages, build the site and check the built tree. Nothing is
# pushed or deployed, and both repositories are only read.
#
#   tools/build-local.sh ATANIQ_REPO QARGI_REPO [OUT_DIR]
#
# ATANIQ_REPO  a checkout of the Ataniq repository
# QARGI_REPO   a checkout of the Qargi repository that has the pinned tag
# OUT_DIR      where the built site goes; it must not exist or must be empty (default: a new temporary directory)
# ATANIQ_REF   the Ataniq ref to take the sources from (default: the tag named by "release" in site/site.json, else
#              develop, built with --allow-unreleased as the workflow does)
# QARGI_REF    the Qargi ref of the generator (default: the tag pinned in the workflow)
#
# Exit status: 0 the site was built and checked, 1 a check failed, 2 a usage error.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
main=${1:-}; qrepo=${2:-}; out=${3:-}
[ -n "$main" ] && [ -n "$qrepo" ] || { echo "usage: tools/build-local.sh ATANIQ_REPO QARGI_REPO [OUT_DIR]" >&2; exit 2; }
for r in "$main" "$qrepo"; do
  git -C "$r" rev-parse --git-dir >/dev/null 2>&1 || { echo "build-local: $r is not a git repository" >&2; exit 2; }
done

pin=$(sed -n "s/^  QARGI_SITE_TAG: '\(.*\)'$/\1/p" "$here/.github/workflows/pages.yml")
qref=${QARGI_REF:-${pin:+refs/tags/$pin}}
[ -n "$qref" ] || { echo "build-local: the Qargi generator is not pinned yet; set QARGI_REF" >&2; exit 2; }
git -C "$qrepo" cat-file -e "$qref:lib/site.py" 2>/dev/null || { echo "build-local: $qref has no lib/site.py" >&2; exit 2; }

rel=$(python3 -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["release"])' "$here/site/site.json")
[[ "$rel" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "build-local: site.json release is not X.Y.Z: $rel" >&2; exit 2; }
flags=()
if [ -n "${ATANIQ_REF:-}" ]; then
  ref=$ATANIQ_REF; flags=(--allow-unreleased)
elif git -C "$main" rev-parse -q --verify "refs/tags/$rel" >/dev/null; then
  ref="refs/tags/$rel"
else
  echo "build-local: release $rel has no tag: building from develop, unreleased"
  ref=develop; flags=(--allow-unreleased)
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/ataniq-site.XXXXXX")
[ -n "$out" ] || out=$work/site
mkdir -p "$work/src" "$work/qargi"
git -C "$qrepo" archive "$qref" lib | tar -x -C "$work/qargi"
git -C "$main" archive "$ref" CHANGELOG.md VERSION LICENSE README.md | tar -x -C "$work/src"
echo "build-local: generator from Qargi $qref, sources from Ataniq $ref, release $rel"

cd "$here"
gen=(python3 -I "$work/qargi/lib/site.py")
args=(--release "$rel" --source "$work/src" --pages site/pages --config site/site.json "${flags[@]}")
"${gen[@]}" check "${args[@]}"
"${gen[@]}" build "${args[@]}" --out "$out"
"${gen[@]}" check-output "$out" --pages site/pages
echo "build-local: the site is in $out"
