#!/bin/sh
# Fail unless the release tag is v plus the version in plugin.json: one tag
# covers both the plugin and the binary. Needs jq.
# Usage: scripts/check-release-tag.sh <tag>
set -eu
manifest="$(dirname "$0")/../plugins/doneness/.claude-plugin/plugin.json"
want="v$(jq -er .version "$manifest")"
if [ "${1-}" != "$want" ]; then
	echo "release tag is '${1-}', but plugin.json's version makes it $want" >&2
	exit 1
fi
