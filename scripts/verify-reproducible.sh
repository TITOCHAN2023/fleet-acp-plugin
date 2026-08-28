#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
first=$(mktemp -d "${TMPDIR:-/tmp}/fleet-acp-build-a.XXXXXX")
second=$(mktemp -d "${TMPDIR:-/tmp}/fleet-acp-build-b.XXXXXX")
trap 'rm -rf "$first" "$second"' EXIT HUP INT TERM

FLEET_PLUGIN_DIST="$first" sh "$root/scripts/build.sh"
FLEET_PLUGIN_DIST="$second" sh "$root/scripts/build.sh"

cmp "$first/checksums.txt" "$second/checksums.txt"
for artifact in "$first"/fleet-acp-plugin-*; do
  name=${artifact##*/}
  cmp "$artifact" "$second/$name"
done

echo "two clean six-platform builds are byte-for-byte identical"
