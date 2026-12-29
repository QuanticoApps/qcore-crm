#!/usr/bin/env bash
# Fails when the program differs from the main line on GitHub, as last fetched,
# and the version number is not higher than any it has had. The one way back to a
# lower number is to be exactly the program that had it. See docs/change-it.md.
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
case "$here" in ''|*[!0-9]*) echo "FAIL: the first line of $LIST does not start with a number and a space"; exit 1 ;; esac
# The highest number the main line ever had, and the last change there that had the number here.
top=0 same=""
for change in $(git log --full-history --format=%H origin/main -- "$LIST"); do
  there=$(git show "$change:$LIST" 2>/dev/null | first) || there=""
  case "$there" in ''|*[!0-9]*) continue ;; esac
  [ "$there" -le "$top" ] || top=$there
  [ "$there" != "$here" ] || same=${same:-$change}
done
[ "$here" -le "$top" ] || { echo "version $here is higher than $top, the highest the main line has had ($(git log -1 --format=%h origin/main))"; exit 0; }
if [ -n "$same" ] && git diff --quiet "$same" -- "${program[@]}" && [ -z "$(git ls-files --others --exclude-standard -- "${program[@]}")" ]; then
  echo "the program is exactly version $here again ($(git log -1 --format=%h "$same")), so it has that number"
  exit 0
fi
echo "FAIL: the program changed, but its version number is $here and the main line has had $top."
echo "Add a line with the number $((top + 1)) and what changed at the top of $LIST."
echo "The list has no gaps: a number that was taken back gets its line again, saying so. Changed:"
echo "$changed" | sed 's/^/  /'
exit 1
