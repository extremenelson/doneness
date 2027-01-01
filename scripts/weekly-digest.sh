#!/bin/sh
# Print one week's merges to main, and pick the pull requests a person reviews in
# depth (docs/merge-review.md). Fetches origin's main, writes no file and
# publishes nothing.
# Usage: scripts/weekly-digest.sh [<weeks ago>]
#   A week runs Monday to Sunday, UTC. 1, the default, is the last one that
#   ended; 0 is the running one, which gets no picks.
set -eu

ago=${1-1}
case $#:$ago in
[01]:0 | [01]:[1-9] | [01]:[1-9][0-9]) ;;
*)
	echo "usage: $0 [<weeks ago, 0 to 99>]" >&2
	exit 2
	;;
esac

# A shallow clone lacks merges, so its list would be short without saying so.
shallow=$(git rev-parse --is-shallow-repository)
if [ "$shallow" != false ]; then
	echo "$0: this clone is shallow; run: git fetch --unshallow origin" >&2
	exit 1
fi

# Both the fetch and the read name the full ref: a narrow refspec would leave
# origin/main as it was, and a tag or branch called origin/main would shadow it.
main=refs/remotes/origin/main
git fetch -q origin "+refs/heads/main:$main"

now=${DIGEST_NOW:-$(date +%s)} # DIGEST_NOW is for the test
day=$((now / 86400))
# Day 0, 1 January 1970, was a Thursday.
start=$(((day - (day + 3) % 7 - 7 * ago) * 86400))
end=$((start + 7 * 86400))

# BSD date takes the time with -r, GNU date with -d @.
date_of() {
	date -u -r "$1" +%F 2>/dev/null || date -u -d "@$1" +%F
}

# The first-parent chain is what landed on main, one commit for each merge. A
# merge commit's committer time is when it was merged.
log=$(git log --first-parent --no-show-signature --format='%ct %H' "$main")
shas=$(printf '%s\n' "$log" |
	awk -v start="$start" -v end="$end" '$1 >= start && $1 < end { print $2 }')

merges=0
prs=0
list=
candidates= # one "<commit> #<pr>  <title>" line for each pull request
for sha in $shas; do
	merges=$((merges + 1))
	title=$(git log -1 --no-show-signature --format=%s "$sha")
	pr=
	case $title in
	"Merge pull request #"*)
		pr=${title#"Merge pull request #"}
		pr=${pr%% *}
		title=$(git log -1 --no-show-signature --format=%b "$sha" | LC_ALL=C sed -n '/./{p;q;}')
		;;
	*" (#"*")")
		pr=${title##*" (#"}
		pr=${pr%")"}
		;;
	esac
	# A title is someone else's text, so only printable ASCII reaches the
	# terminal: no escape sequences, and nothing that reorders the line.
	title=$(printf '%s' "$title" | LC_ALL=C tr -c '\040-\176' '?')
	# Count the patch's lines: --shortstat counts a path marked "-diff" as
	# nothing, even with --text. Only the lines inside a hunk are changes.
	# A pipeline's status is awk's, so a failed diff passes the marker to it: a
	# change git cannot read must not be listed as +0 -0.
	size=$({ git diff --text --no-textconv --no-ext-diff --no-color "$sha^1" "$sha" ||
		printf '\ngit failed\n'; } | LC_ALL=C awk '
		/^git failed$/ { exit 1 }
		/^diff --git / { hunk = 0 }
		/^@@ / { hunk = 1 }
		hunk && /^\+/ { added++ }
		hunk && /^-/ { removed++ }
		END { printf "+%d -%d", added, removed }')
	case $pr in
	'' | *[!0-9]*)
		line="(no pull request, $(git rev-parse --short "$sha"))  $size  $title"
		;;
	*)
		prs=$((prs + 1))
		line="#$pr  $size  $title"
		candidates="$candidates$sha #$pr  $title
"
		;;
	esac
	list="$list  $line
"
done

printf 'Merges to origin/main, %s to %s (UTC): %d merges, %d of them pull requests\n\n' \
	"$(date_of "$start")" "$(date_of $((end - 1)))" "$merges" "$prs"
printf '%s' "$list"
printf '\nDeep review by a person (1 in 10, rounded up):\n'
if [ "$ago" -eq 0 ]; then
	echo '  No picks: the week has not ended.'
elif [ "$prs" -eq 0 ]; then
	echo '  No pull requests to pick from.'
else
	# Lowest merge commit IDs first: as good as random, and the same on every
	# run, so the picks cannot be drawn again.
	printf '%s' "$candidates" | sort | head -n $(((prs + 9) / 10)) |
		while read -r _ line; do
			printf '  %s\n' "$line"
		done
fi
