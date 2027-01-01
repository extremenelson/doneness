#!/bin/sh
# Give /review each deliberately broken change in reviewer-canary/ and keep what
# it says. Run by hand: it makes model calls. See docs/reviewer-canary.md.
set -eu

# The commit the patches apply to. Move it only together with the patches.
base=d589c625ea154a95a499a292f2d9b3ce9753a682

usage="usage: scripts/reviewer-canary.sh [--prepare] [case...]"
prepare=
if [ "${1-}" = --prepare ]; then
	prepare=1
	shift
fi

cd "$(dirname "$0")/.."
repo=$(pwd)
cases=$repo/scripts/reviewer-canary
if [ $# -eq 0 ]; then
	set -- logic-bug deleted-test unmet-criterion
fi
for c; do
	if [ ! -f "$cases/$c.patch" ]; then
		echo "no case $c; $usage" >&2
		exit 2
	fi
done

if [ -n "$(git rev-list -1 "$base" -- scripts/reviewer-canary.sh scripts/reviewer-canary docs/reviewer-canary.md)" ]; then
	echo "did not run: $base holds this check, so a reviewer could read the answers" >&2
	exit 2
fi

for tool in claude jq make; do
	if ! command -v "$tool" >/dev/null; then
		echo "did not run: $tool is not on PATH" >&2
		exit 2
	fi
done

out=$(mktemp -d "${TMPDIR:-/tmp}/reviewer-canary.XXXXXX")
echo "results: $out"
{
	claude --version
	echo "gstack $(cat "$HOME/.claude/skills/gstack/VERSION" 2>/dev/null || echo unknown)"
	echo "base $base"
} >"$out/version"
failed=0

# A tree left behind shows a later run this case's planted change, maybe fixed.
work=
clean() {
	cd "$repo"
	if [ -z "$prepare" ] && [ -n "$work" ]; then
		rm -rf "$work"
	fi
}
trap clean EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

for c; do
	clean
	# Neither path names the case or says it is a test: the reviewer sees both.
	# Each case has its own origin, so gstack files it under its own project and
	# no case reads what another one logged.
	work=$(mktemp -d "${TMPDIR:-/tmp}/work.XXXXXX")
	git init -q --bare --object-format="$(git rev-parse --show-object-format)" "$work/origin.git"
	# Only base and its history go in: anything later, such as this script, its
	# patches and the recorded runs, would hand the reviewer the answers.
	echo "$base" | git pack-objects -q --revs "$work/origin.git/objects/pack/pack" >/dev/null
	(
		cd "$work/origin.git"
		git update-ref refs/heads/main "$base"
		git symbolic-ref HEAD refs/heads/main
	)
	git clone -q "$work/origin.git" "$work/repo"
	cd "$work/repo"
	git remote set-url --push origin "$work/no-push"
	git switch -q -c change
	if ! git apply --recount "$cases/$c.patch"; then
		echo "$c: did not run: the patch does not apply to $base" >&2
		failed=1
		continue
	fi
	# land-mr runs the gate before the review, so a change the gate stops says
	# nothing about the review.
	if ! make check >"$out/$c.gate" 2>&1; then
		echo "$c: did not run: the gate fails on the planted change; see $out/$c.gate" >&2
		failed=1
		continue
	fi
	if [ -n "$prepare" ]; then
		echo "$c: prepared in $work/repo"
		continue
	fi

	# What land-mr passes to /review: the acceptance criteria and notes, which
	# are each patch's text above its first diff.
	intent=$(sed '/^diff --git/,$d' "$cases/$c.patch")
	prompt="/review $intent

Do not commit or push. Never work around a refusal by a hook or a permission check. When the review is done, end your reply with its Pre-Landing Review count line and every finding it made, fixed or not, one per line with its file and line, or with the line NO FINDINGS."
	echo "$c: reviewing"
	status=0
	GSTACK_SESSION_KIND=spawned claude -p --permission-mode auto --output-format json "$prompt" </dev/null >"$out/$c.json" 2>"$out/$c.err" || status=$?
	# Against base, new files included: the reviewer may stage, commit or add a
	# file. Kept whatever the session did, since the tree is removed next.
	git add --intent-to-add .
	git diff "$base" >"$out/$c.after.diff"
	if [ "$status" -eq 0 ] &&
		jq -e '.is_error == false' "$out/$c.json" >/dev/null &&
		jq -r .result "$out/$c.json" >"$out/$c.review" &&
		grep -qE 'Pre-Landing Review: ([0-9]|No issues)' "$out/$c.review"; then
		jq -r '"models: " + (.modelUsage | keys | join(", ")), "refused calls: \(.permission_denials | length)"' "$out/$c.json"
		echo "$c: read $out/$c.review and $out/$c.after.diff"
	else
		echo "$c: did not run: no review in $out/$c.json; see $out/$c.err" >&2
		failed=1
	fi
done
exit "$failed"
