#!/bin/sh
# Fold the changelog fragments in changelog.d into the [Unreleased] section of
# CHANGELOG.md, or into the dated section of a release, or check that none are
# left.
#
#   sh scripts/changelog-fold.sh [--dry-run] [--into VERSION] [--root DIR]
#   sh scripts/changelog-fold.sh --check [--root DIR]
#
# A fragment is changelog.d/<section>-<slug>.md, where <section> is one of
# added, changed, deprecated, removed, fixed, security and <slug> is lowercase
# letters, digits and hyphens. Its content is the entry text, written as in
# CHANGELOG.md: a list item starting with "- " and wrapped continuation lines,
# with no blank line and no heading. No line may start with "<" after its
# leading white space and any list or quote markers ("-", "*", "+", "1." or
# "1)" followed by white space, and ">"): the project's site renders
# CHANGELOG.md with Kramdown, where a wrapped placeholder such as <file> first
# in a line (or after such a marker) can begin a raw HTML block and make the
# site check fail. This rule refuses every such line, which is stricter than
# the site's own check (that one lets some through, such as a comment or a
# line in a code fence) and so simple and always safe; wrap the line so that
# another word comes first. changelog.d/README.md is not a fragment.
#
# Folding appends each fragment to the end of its section in [Unreleased]
# (the heading is created in the Keep a Changelog order when the section is
# missing), fragments in a section sorted by file name, and removes the folded
# fragments. A fragment whose whole text (every line) is already an entry in
# that section is not added again but is removed, so a run that stopped between
# writing CHANGELOG.md and removing the fragments can be repeated. A fragment
# that only starts like an existing entry is folded. Nothing is changed unless
# every fragment is valid. CHANGELOG.md is replaced by one rename of a
# temporary file made beside it (a name that exists in any form, a file, a
# symbolic link, a FIFO or a device, is refused and left alone, never written
# through or removed; the rename is atomic and the file mode is kept), so an
# interrupted run leaves it intact. --dry-run only reports what would happen: it writes no file at all.
#
# --into VERSION folds into the section "## [VERSION] - DATE" instead, the
# release section that "qargi release start VERSION" makes when it dates the
# changelog, with a new empty [Unreleased] above it; a fold into [Unreleased]
# at that point would put the entries above the release. The heading must
# exist, with a date, exactly once; otherwise the run is refused (exit 2) and
# nothing is changed. Everything else, the headings, the order, the refusals,
# the repeat and --dry-run, is as for [Unreleased]. A section ends at the next
# "## [" heading or at the link reference definitions ("[1.0.0]: URL") that
# close a changelog.
#
# --check changes nothing and fails while any fragment is left, and while a
# line of CHANGELOG.md starts with "<" after its leading white space and any
# list or quote markers, naming each such line as CHANGELOG.md:N: the
# fragments' rule, applied to the whole file because an entry already in it is
# edited by hand. It is refused (exit 2) when CHANGELOG.md is missing or is not
# a regular file. The release flow runs it after the fold and before the push,
# so such a line is found before the tag.
#
# Exit status: 0 success; 1 --check found fragments or a line starting with
# "<", or a file could not be written (CHANGELOG.md is then unchanged); 2
# refused (invalid fragment, missing CHANGELOG.md, [Unreleased] or the --into
# section) or usage error; 129, 130 or 143 when interrupted by HUP, INT or
# TERM, with CHANGELOG.md unchanged.
# Uses only POSIX shell and utilities that are always present with it.
#
# Test hook: when CHANGELOG_FOLD_TEST_HOLD names an existing file, a fold
# waits while that file exists, before it renders, so a test can interrupt it.

set -eu
LC_ALL=C
export LC_ALL

SECTIONS="Added Changed Deprecated Removed Fixed Security"

usage() {
	cat <<'EOF'
usage: changelog-fold.sh [--dry-run] [--into VERSION] [--root DIR]
       changelog-fold.sh --check [--root DIR]

Fold changelog.d/<section>-<slug>.md into [Unreleased] in CHANGELOG.md and
remove them. --into VERSION folds into the dated "## [VERSION] - DATE" section
instead and refuses when it does not exist. --dry-run reports without
changing anything. --check fails when any fragment is left or a line of
CHANGELOG.md starts with "<" after its leading white space and any list or
quote markers (a placeholder such as <file> there can begin a raw HTML block
and make the site check fail; this rule refuses every such line, stricter
than the site's own check), and is refused when CHANGELOG.md is missing.
--root DIR selects the repository root (default: the parent of this script's
directory).
EOF
}

mode='fold'
root=''
into=''
while [ $# -gt 0 ]; do
	case $1 in
	--dry-run) mode=dry ;;
	--check) mode=check ;;
	--into)
		[ $# -ge 2 ] || { echo "error: --into needs a version" >&2; exit 2; }
		into=$2
		case $into in
		'' | *[!0-9A-Za-z.+-]*)
			echo "error: --into needs a version of letters, digits, dots, hyphens and plus signs: $into" >&2
			exit 2
			;;
		esac
		shift
		;;
	--root)
		[ $# -ge 2 ] || { echo "error: --root needs a directory" >&2; exit 2; }
		root=$2
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "error: unknown argument: $1" >&2
		usage >&2
		exit 2
		;;
	esac
	shift
done

if [ "$mode" = check ] && [ -n "$into" ]; then
	echo "error: --into does not apply to --check" >&2
	exit 2
fi

if [ -z "$root" ]; then
	root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
fi
changelog=$root/CHANGELOG.md
fragdir=$root/changelog.d

failed=0
err() {
	printf 'error: %s\n' "$*" >&2
	failed=1
}

rank() {
	case $1 in
	Added) echo 1 ;;
	Changed) echo 2 ;;
	Deprecated) echo 3 ;;
	Removed) echo 4 ;;
	Fixed) echo 5 ;;
	Security) echo 6 ;;
	*) echo 99 ;;
	esac
}

lowercase() {
	case $1 in
	Added) echo added ;;
	Changed) echo changed ;;
	Deprecated) echo deprecated ;;
	Removed) echo removed ;;
	Fixed) echo fixed ;;
	Security) echo security ;;
	esac
}

# Every file in the fragment directory except the README, one per line, by
# name. A name that is not a valid fragment is still listed so --check and the
# fold both see it.
list_entries() {
	[ -d "$fragdir" ] || return 0
	for f in "$fragdir"/* "$fragdir"/.[!.]* "$fragdir"/..?*; do
		if [ -e "$f" ] || [ -L "$f" ]; then
			[ "${f##*/}" = README.md ] || printf '%s\n' "${f##*/}"
		fi
	done
}

# True when the line starts with "<" after its leading white space and any
# Markdown block markers, stripped repeatedly: a quote marker ">" and a list
# marker ("-", "*", "+", or digits and "." or ")") followed by white space.
# Such a "<" can begin a raw HTML block in the site's Markdown (Kramdown). The
# rule is stricter than the site's check, which has exceptions (code fences,
# comments, some inline tags): every such line is refused.
angle_why="starts with < (after any list or quote marker), which can begin a raw HTML block and make the site check fail; the changelog refuses every such line, stricter than the site's own check, so wrap it so that another word comes first"
starts_with_angle() {
	rest=$1
	while :; do
		lead=${rest%%[![:space:]]*}
		rest=${rest#"$lead"}
		case $rest in
		"<"*) return 0 ;;
		">"*) rest=${rest#">"} ;;
		[-*+][[:space:]]*) rest=${rest#?} ;;
		[0-9]*)
			digits=${rest%%[!0-9]*}
			rest=${rest#"$digits"}
			case $rest in
			"."[[:space:]]* | ")"[[:space:]]*) rest=${rest#?} ;;
			*) return 1 ;;
			esac
			;;
		*) return 1 ;;
		esac
	done
}

entries=$(list_entries)
set -f

if [ "$mode" = check ]; then
	if [ ! -f "$changelog" ]; then
		printf 'error: %s is missing or is not a regular file\n' "$changelog" >&2
		exit 2
	fi
	status=0
	if [ -n "$entries" ]; then
		echo "error: unfolded changelog fragments (run scripts/changelog-fold.sh):" >&2
		printf '%s\n' "$entries" | while IFS= read -r leftover; do
			printf '  changelog.d/%s\n' "$leftover" >&2
		done
		status=1
	fi
	n=0
	while IFS= read -r line || [ -n "$line" ]; do
		n=$((n + 1))
		if starts_with_angle "$line"; then
			printf 'error: CHANGELOG.md:%d: the line %s\n' "$n" "$angle_why" >&2
			status=1
		fi
	done <"$changelog"
	[ "$status" -eq 0 ] || exit 1
	echo "changelog fragments: none unfolded"
	echo "CHANGELOG.md: no line starts with <"
	exit 0
fi

if [ -z "$entries" ]; then
	echo "changelog fragments: nothing to fold"
	exit 0
fi

# Validate every entry before anything is read for folding or changed.
valid=
nl='
'
cr=$(printf '\r')
oldifs=$IFS
IFS=$nl
# The list is split at newlines only, once; the body runs with the usual IFS.
for name in $entries; do
	IFS=$oldifs
	path=$fragdir/$name
	case $name in
	added-*.md | changed-*.md | deprecated-*.md | removed-*.md | fixed-*.md | security-*.md) ;;
	*)
		err "changelog.d/$name: the name must start with a section (added, changed, deprecated, removed, fixed, security) and a hyphen, and end in .md"
		continue
		;;
	esac
	slug=${name#*-}
	slug=${slug%.md}
	case $slug in
	'' | -* | *[!a-z0-9-]*)
		err "changelog.d/$name: the slug must be lowercase letters, digits and hyphens, not starting with a hyphen"
		continue
		;;
	esac
	if [ ! -f "$path" ] || [ -L "$path" ]; then
		err "changelog.d/$name: not a regular file"
		continue
	fi
	first=
	bad=
	n=0
	while IFS= read -r line || [ -n "$line" ]; do
		n=$((n + 1))
		[ "$n" -ne 1 ] || first=$line
		case $line in
		"")
			bad="line $n is empty"
			break
			;;
		"#"*)
			bad="line $n starts with #, headings are added by the fold"
			break
			;;
		*"$cr"*)
			bad="line $n has a carriage return, use Unix line ends"
			break
			;;
		esac
		if starts_with_angle "$line"; then
			bad="line $n $angle_why"
			break
		fi
	done <"$path"
	if [ -n "$bad" ]; then
		err "changelog.d/$name: $bad"
		continue
	fi
	if [ "$n" -eq 0 ]; then
		err "changelog.d/$name: empty"
		continue
	fi
	case $first in
	"- "?*) ;;
	*)
		err "changelog.d/$name: the first line must start with \"- \" and have text"
		continue
		;;
	esac
	valid="$valid $name"
done
if [ "$failed" -ne 0 ]; then
	echo "refused: nothing was changed" >&2
	exit 2
fi

[ -f "$changelog" ] || { echo "error: $changelog not found" >&2; exit 2; }

# The section the fragments go into: [Unreleased], or with --into the one
# dated heading of that version.
target='## [Unreleased]'
label='[Unreleased]'
if [ -n "$into" ]; then
	label="[$into]"
	target=
	found=0
	while IFS= read -r line || [ -n "$line" ]; do
		case $line in
		"## [$into] - "[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] | "## [$into] - "[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]" "*)
			found=$((found + 1))
			target=$line
			;;
		esac
	done <"$changelog"
	if [ "$found" -eq 0 ]; then
		echo "error: CHANGELOG.md has no dated \"## [$into] - DATE\" section" >&2
		echo "refused: nothing was changed" >&2
		exit 2
	fi
	if [ "$found" -gt 1 ]; then
		echo "error: CHANGELOG.md has $found \"## [$into] - DATE\" sections" >&2
		echo "refused: nothing was changed" >&2
		exit 2
	fi
fi

# What the section already holds, to recognise a fragment that is folded.
unrel=
state=before
while IFS= read -r line || [ -n "$line" ]; do
	case $state in
	before) [ "$line" != "$target" ] || state=in ;;
	in)
		case $line in
		"## ["* | "["*"]: "*) break ;;
		esac
		unrel="$unrel
$line"
		;;
	esac
done <"$changelog"
if [ "$state" = before ]; then
	echo "error: CHANGELOG.md has no \"$target\" section" >&2
	exit 2
fi
unrel="$unrel
"

b_Added=''
b_Changed=''
b_Deprecated=''
b_Removed=''
b_Fixed=''
b_Security=''
block_of() {
	case $1 in
	Added) printf '%s' "$b_Added" ;;
	Changed) printf '%s' "$b_Changed" ;;
	Deprecated) printf '%s' "$b_Deprecated" ;;
	Removed) printf '%s' "$b_Removed" ;;
	Fixed) printf '%s' "$b_Fixed" ;;
	Security) printf '%s' "$b_Security" ;;
	esac
}
add_block() {
	case $1 in
	Added) b_Added=$b_Added$2 ;;
	Changed) b_Changed=$b_Changed$2 ;;
	Deprecated) b_Deprecated=$b_Deprecated$2 ;;
	Removed) b_Removed=$b_Removed$2 ;;
	Fixed) b_Fixed=$b_Fixed$2 ;;
	Security) b_Security=$b_Security$2 ;;
	esac
}

# Sections in Keep a Changelog order, then fragments by name within each.
actions=
for sec in $SECTIONS; do
	lower=$(lowercase "$sec")
	for name in $valid; do
		case $name in
		"$lower"-*) ;;
		*) continue ;;
		esac
		path=$fragdir/$name
		text=
		while IFS= read -r line || [ -n "$line" ]; do
			text="$text$line$nl"
		done <"$path"
		# Already folded: every line is there as consecutive lines, and the
		# entry there does not go on with a continuation line.
		case $unrel in
		*"$nl$text" | *"$nl$text"[!\ ]*)
			actions="$actions${actions:+$nl}skip changelog.d/$name: already in $label"
			continue
			;;
		esac
		add_block "$sec" "$text"
		actions="$actions${actions:+$nl}fold changelog.d/$name into $sec"
	done
done

if [ "$mode" = dry ]; then
	printf '%s\n' "$actions" | while IFS= read -r line; do
		printf 'would %s\n' "$line"
	done
	exit 0
fi

# A signal ends the script (the handler must exit, or the run would go on after
# the temporary file is removed); the EXIT trap removes the temporary file.
#
# The name is recorded in tmp only after the file was made here and is a
# regular file, so the EXIT trap never removes an object that was already
# there. While the file is made the signal traps only set a flag, which is
# acted on once the name is recorded, so a signal cannot end the run between
# the create and the record. A name that exists in any form (a file, a
# symbolic link even a dangling one, a FIFO, a device) is refused and left
# alone: noclobber alone does not refuse a FIFO, a device or a link to one, so
# the name is checked first and noclobber makes the create exclusive for the
# rest.
tmp=
trap '[ -z "$tmp" ] || rm -f "$tmp"' EXIT
sig=
trap 'sig=129' HUP
trap 'sig=130' INT
trap 'sig=143' TERM
new=$changelog.fold.$$
if [ ! -e "$new" ] && [ ! -L "$new" ] &&
	( set -C; : >"$new" ) 2>/dev/null &&
	[ -f "$new" ] && [ ! -L "$new" ]; then
	tmp=$new
fi
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
[ -z "$sig" ] || exit "$sig"
[ -n "$tmp" ] || {
	echo "error: cannot create a temporary file beside CHANGELOG.md" >&2
	exit 1
}
# The new file starts from CHANGELOG.md's mode, which the rename keeps.
cp -p "$changelog" "$tmp"

emitted=" "
pend=0
lastins=0
cur=
content=0

flush_pend() {
	while [ "$pend" -gt 0 ]; do
		printf '\n'
		pend=$((pend - 1))
	done
}
out() {
	flush_pend
	printf '%s\n' "$1"
	lastins=0
}
# End of the current section: its block goes after its last entry.
close_cur() {
	[ -n "$cur" ] || return 0
	blk=$(block_of "$cur"; echo x)
	blk=${blk%x}
	[ -n "$blk" ] || return 0
	case $emitted in *" $cur "*) return 0 ;; esac
	if [ "$content" -eq 0 ]; then pend=1; else pend=0; fi
	flush_pend
	printf '%s' "$blk"
	pend=1
	lastins=1
	emitted="$emitted$cur "
}
# Sections that have entries but no heading yet, ranked before $1.
flush_before() {
	for s in $SECTIONS; do
		[ "$(rank "$s")" -lt "$1" ] || continue
		case $emitted in *" $s "*) continue ;; esac
		blk=$(block_of "$s"; echo x)
		blk=${blk%x}
		[ -n "$blk" ] || continue
		[ "$pend" -ge 1 ] || pend=1
		flush_pend
		printf '### %s\n\n%s' "$s" "$blk"
		pend=1
		lastins=1
		emitted="$emitted$s "
	done
}

{
	while [ -n "${CHANGELOG_FOLD_TEST_HOLD:-}" ] && [ -e "$CHANGELOG_FOLD_TEST_HOLD" ]; do
		sleep 1
	done
	state=before
	while IFS= read -r line || [ -n "$line" ]; do
		case $state in
		before)
			printf '%s\n' "$line"
			[ "$line" != "$target" ] || state=in
			;;
		in)
			case $line in
			"## ["* | "["*"]: "*)
				close_cur
				flush_before 100
				state=after
				out "$line"
				;;
			"### "*)
				name=${line#"### "}
				close_cur
				flush_before "$(rank "$name")"
				out "$line"
				cur=$name
				content=0
				;;
			"") pend=$((pend + 1)) ;;
			*)
				out "$line"
				content=1
				;;
			esac
			;;
		after) printf '%s\n' "$line" ;;
		esac
	done <"$changelog"
	if [ "$state" = in ]; then
		close_cur
		flush_before 100
		[ "$lastins" -eq 1 ] || flush_pend
	fi
} >"$tmp"

mv -f "$tmp" "$changelog"
tmp=
for name in $valid; do
	rm -f -- "$fragdir/$name"
done
printf '%s\n' "$actions"
