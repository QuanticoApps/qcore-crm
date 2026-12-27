#!/usr/bin/env bash
# Fails when the program differs from the main line on GitHub, as last fetched,
# and the version number is not higher than the one there. See docs/change-it.md.
#   OWN_COPY=1   leaves the check out, for a copy that is changed for its owner only
set -euo pipefail
cd "$(dirname "$0")/.."
LIST=internal/modules/version/versions.txt

[ -z "${OWN_COPY:-}" ] || { echo "SKIPPED: the version number, because OWN_COPY is set"; exit 0; }
base=$(git merge-base HEAD origin/main 2>/dev/null) ||
  { echo "SKIPPED: the version number, because git or its origin/main is not here to compare with"; exit 0; }

# Everything counts but what is not in the CRM that runs. Edits not yet committed count too.
program=(. ':!*.md' ':!docs' ':!scripts' ':!relay' ':!collector' ':!*_test.go' ':!LICENSE' ':!.gitignore')
changed=$(git diff --name-only "$base" -- "${program[@]}"; git ls-files --others --exclude-standard -- "${program[@]}")
[ -n "$changed" ] || { echo "the program is as on the main line, so its version number may stay"; exit 0; }

first() { sed -n '1s/ .*//p'; }
here=$(first <"$LIST")
there=$(git show "origin/main:$LIST" 2>/dev/null | first) || there=0 # the main line had no number yet
case "$here" in ''|*[!0-9]*) echo "FAIL: the first line of $LIST does not start with a number and a space"; exit 1 ;; esac
if [ "$here" -le "$there" ]; then
  echo "FAIL: the program changed, but its version number is $here and the main line has $there."
  echo "Add a line with the number $((there + 1)) and what changed at the top of $LIST. Changed:"
  echo "$changed" | sed 's/^/  /'
  exit 1
fi
echo "version $here is higher than $there on the main line ($(git log -1 --format=%h origin/main))"
