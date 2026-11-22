#!/bin/sh
# Verify that compacting the repository's markdown docs did not drop the
# facts they record.
#
# Compaction may shorten prose but must keep every factual anchor alive:
# commit hashes, file:line citations, hex opcode literals, repository file
# paths, and relative markdown links. For each tracked markdown file, this
# compares the working tree against its BASE_REF version and reports any
# anchor from the base version that no longer appears verbatim. It also
# checks that relative links resolve and that referenced markdown files
# still exist somewhere in the tree.
#
# Usage: scripts/check-docs.sh [BASE_REF]
# BASE_REF defaults to origin/main. Files absent from BASE_REF are new, so
# they have no anchors to compare yet; their links are still checked.
# Exit 0 when there are no MISSING, BROKENLINK, or DEADREF findings.

set -eu

base_ref="${1:-origin/main}"
root="$(unset CDPATH; cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$root"

git rev-parse --verify --quiet "${base_ref}^{commit}" >/dev/null \
	|| { echo "check-docs: base ref not found: $base_ref" >&2; exit 2; }

ext='go|md|sh|yml|yaml|sql|js|ts|json|xml|proto'

# Emit the sorted, unique anchor set of a markdown stream on stdin.
anchors_from() {
	# A URL is not a repository path; drop URLs before path-like matches.
	text="$(sed -E 's#https?://[^ )>]*##g')"
	{
		# 1. Commit hashes: 7+ lowercase hex, but not pure decimals
		#    (20250604 is a PACKETVER, not a hash).
		printf '%s\n' "$text" | grep -oE '\b[0-9a-f]{7,}\b' \
			| grep -vE '^[0-9]+$' || true
		# 2. Code citations: path:line and path:start-end.
		printf '%s\n' "$text" \
			| grep -oE "[A-Za-z0-9_./-]+\.(${ext}):[0-9]+(-[0-9]+)?" || true
		# 3. Hex opcode literals: 3-4 lowercase hex digits.
		printf '%s\n' "$text" | grep -oE '\b0x[0-9a-f]{3,4}\b' || true
		# 4. Repository file paths ending in a known extension.
		printf '%s\n' "$text" \
			| grep -oE "[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*\.(${ext})" || true
	} | sort -u
}

# Emit relative link targets sitting between ]( and ).
links_from() {
	grep -oE '\]\([^)]*\)' -- "$1" | sed -E 's/^\]\(//; s/\)$//' || true
}

# Emit basenames of markdown files referenced in a working-tree doc.
md_refs_from() {
	sed -E 's#https?://[^ )>]*##g' "$1" \
		| grep -oE '[A-Za-z0-9_.-]+\.md' || true
}

# Every markdown basename present in the working tree, tracked or not.
md_names="$(git ls-files --cached --others --exclude-standard -- '*.md' \
	| sed 's#.*/##' | sort -u)"

files_n=0 anchors_n=0 missing_n=0 broken_n=0 dead_n=0

files="$(git ls-files -- '*.md')"
while IFS= read -r file; do
	[ -f "$file" ] || continue
	files_n=$((files_n + 1))

	if git cat-file -e "${base_ref}:${file}" 2>/dev/null; then
		anchors="$(git show "${base_ref}:${file}" | anchors_from)"
		checked=0 missing=0 missing_lines=''
		while IFS= read -r anchor; do
			[ -n "$anchor" ] || continue
			checked=$((checked + 1))
			if ! grep -Fq -- "$anchor" "$file"; then
				missing=$((missing + 1))
				missing_lines="${missing_lines}MISSING ${file}: ${anchor}
"
			fi
		done <<ANCHORS
$anchors
ANCHORS
		anchors_n=$((anchors_n + checked))
		missing_n=$((missing_n + missing))
		if [ "$missing" -eq 0 ]; then
			printf 'OK   %s: %s anchors\n' "$file" "$checked"
		else
			printf 'FAIL %s: %s anchors, %s missing\n' \
				"$file" "$checked" "$missing"
			printf '%s' "$missing_lines"
		fi
	else
		printf 'NEW  %s: no version at %s, anchors skipped\n' \
			"$file" "$base_ref"
	fi

	while IFS= read -r target; do
		[ -n "$target" ] || continue
		case "$target" in
			\#*|http://*|https://*|mailto:*|//*) continue ;;
		esac
		target="${target#<}"
		target="${target%>}"
		target="${target%%[[:space:]]*}"
		path="${target%%#*}"
		[ -n "$path" ] || continue
		case "$path" in
			/*) check="${path#/}" ;;
			*) check="$(dirname -- "$file")/${path}" ;;
		esac
		if [ ! -e "$check" ]; then
			printf 'BROKENLINK %s: %s\n' "$file" "$target"
			broken_n=$((broken_n + 1))
		fi
	done <<LINKS
$(links_from "$file")
LINKS

	while IFS= read -r name; do
		[ -n "$name" ] || continue
		if ! printf '%s\n' "$md_names" | grep -Fxq -- "$name"; then
			printf 'DEADREF %s: %s\n' "$file" "$name"
			dead_n=$((dead_n + 1))
		fi
	done <<REFS
$(md_refs_from "$file")
REFS
done <<FILES
$files
FILES

printf 'check-docs: %s markdown file(s), %s anchor(s) checked, %s missing, %s broken link(s), %s dead ref(s)\n' \
	"$files_n" "$anchors_n" "$missing_n" "$broken_n" "$dead_n"

if [ "$missing_n" -ne 0 ] || [ "$broken_n" -ne 0 ] || [ "$dead_n" -ne 0 ]; then
	exit 1
fi
exit 0
