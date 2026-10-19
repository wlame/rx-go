#!/usr/bin/env bash
# Fail when a file of the repository names a file of the real-log
# playground or this host.
#
# The patterns live in a file outside the repository, named by
# RX_REAL_DATA_PATTERNS (default ../.claude/real-data-patterns.txt): one
# name per line, # for comments. That file is never committed — a list of
# real names in git would be the leak it guards against — so where it is
# absent, as in CI, the check skips with a notice.
#
# A pattern counts when it is at least 5 characters long and holds a
# character other than a letter (a digit, dot, dash or underscore), as a
# file name or a host name does. A shorter one, or one made of letters
# only, is an ordinary word that this repository may use in its own text;
# those are counted and left out.
#
# Every file git tracks or would add (untracked and not ignored) is
# searched, case-insensitively, by content and by path. The output names
# the repository files that match and never prints a matching line or a
# pattern, so a report can quote it.
#
# Run from the repository root. `just real-data-check` calls it.
set -euo pipefail

min_length=5
patterns_file="${RX_REAL_DATA_PATTERNS:-../.claude/real-data-patterns.txt}"

if [ ! -f "$patterns_file" ]; then
    echo "real-data-check: skipped, no pattern file at $patterns_file (set RX_REAL_DATA_PATTERNS to check)"
    exit 0
fi

scratch="$(mktemp -d "${TMPDIR:-/tmp}/rx-real-data.XXXXXX")"
trap 'rm -rf "$scratch"' EXIT
names="$scratch/names"
used="$scratch/used"

# Without comments and blank lines: an empty pattern matches every line.
grep -v -e '^#' -e '^[[:space:]]*$' "$patterns_file" > "$names" || true
awk -v min="$min_length" 'length($0) >= min && $0 ~ /[^A-Za-z]/' "$names" > "$used"
total=$(wc -l < "$names" | tr -d ' ')
kept=$(wc -l < "$used" | tr -d ' ')
if [ "$kept" -eq 0 ]; then
    echo "real-data-check: $patterns_file holds no usable pattern ($total lines)" >&2
    exit 1
fi

files="$scratch/files"
git ls-files -z --cached --others --exclude-standard > "$files"
file_count=$(tr -cd '\0' < "$files" | wc -c | tr -d ' ')

# -l lists file names only; -s hides files deleted from the work tree but
# still in the index. grep exits 1 when nothing matches, which is the
# clean case.
content_hits="$(xargs -0 grep -l -s -i -F -f "$used" -- < "$files" || true)"
path_hits=$(tr '\0' '\n' < "$files" | grep -c -i -F -f "$used" || true)

if [ -n "$content_hits" ] || [ "$path_hits" -gt 0 ]; then
    if [ -n "$content_hits" ]; then
        echo "real-data-check: these files contain a real file or host name:" >&2
        echo "$content_hits" >&2
    fi
    if [ "$path_hits" -gt 0 ]; then
        echo "real-data-check: $path_hits file paths contain a real file or host name;" >&2
        echo "list them with: git ls-files | grep -i -F -f $patterns_file" >&2
    fi
    echo "Replace them with invented names of the same shape." >&2
    exit 1
fi
echo "real-data-check: $file_count files clean against $kept patterns ($((total - kept)) ordinary words skipped)"
