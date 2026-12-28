#!/bin/sh
# Runs the clean-up of old images in deploy/autoupdate.sh against a real Docker, with images made
# for it. The test of the script itself has only a stand-in for Docker.
set -eu
repo=kura-cleanup-test/img
other=kura-cleanup-test/other
dir=$(mktemp -d)
container=""
clean() {
	[ -z "$container" ] || docker rm "$container" >/dev/null 2>&1 || :
	docker image ls --all --format '{{.Repository}}:{{.Tag}}' | grep '^kura-cleanup-test/' | xargs docker image rm >/dev/null 2>&1 || :
	rm -rf "$dir"
}
trap clean EXIT

warn() { echo "warning: $*"; }
log() { echo "$*"; }
awk '/^prune_old_images\(\) \{/ { on = 1 } on { print } on && /^}/ { exit }' "$(dirname "$0")/../deploy/autoupdate.sh" >"$dir/function.sh"
. "$dir/function.sh"

for n in 1 2 3 4 5; do
	echo "$n" >"$dir/file"
	printf 'FROM scratch\nLABEL n=%s\nCOPY file /file\n' "$n" >"$dir/Dockerfile"
	docker build -q -t "$repo:$n" "$dir" >/dev/null
	# The order is that of the second in which an image was made.
	sleep 1.1
done
docker tag "$repo:1" "$other:1"
container=$(docker create "$repo:2" /file)

prune_old_images "$repo"

left=$(docker image ls --all --format '{{.Repository}}:{{.Tag}}' | grep '^kura-cleanup-test/' | sort | tr '\n' ' ')
want="$repo:2 $repo:4 $repo:5 $other:1 "
if [ "$left" != "$want" ]; then
	echo "left: $left" >&2
	echo "want: $want(the two newest, the one of a stopped container, and the other repository)" >&2
	exit 1
fi
echo "ok"
