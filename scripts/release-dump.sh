#!/bin/sh
# Writes the data of a released version for TestUpgrade, once for each database.
# Run it after a release and add the version to that test:
#
#   KURA_DUMP_POSTGRES_URL=<an empty database> scripts/release-dump.sh v1.4.0 1.4
#
# The released server is built from its tag and filled by its own test/seed, so
# everything in the files is invented.
set -eu
[ $# = 2 ] && [ -n "${KURA_DUMP_POSTGRES_URL:-}" ] || { sed -n '2,8p' "$0"; exit 2; }
tag=$1 version=$2
root=$(cd "$(dirname "$0")/.." && pwd)
out=$root/internal/store/testdata
address=127.0.0.1:${KURA_DUMP_PORT:-18973}
work=$(mktemp -d)
server=
trap '[ -z "$server" ] || kill "$server" 2>/dev/null || :; rm -rf "$work"' EXIT
trap 'exit 1' INT TERM

mkdir -p "$out" "$work/source"
git -C "$root" archive -o "$work/source.tar" "$tag"
tar -xf "$work/source.tar" -C "$work/source"
(cd "$work/source" && go build -o ../kura ./cmd/kura && go build -o ../seed ./test/seed)

# dump DATABASE URL FILE takes FILE out of a backup of a filled server.
dump() {
	mkdir "$work/$1"
	cd "$work/$1"
	export KURA_ADDR="$address" KURA_DATA_DIR="$work/$1/data" KURA_DATABASE_URL="$2"
	"$work/kura" serve 2>log &
	server=$!
	until "$work/kura" health 2>/dev/null; do
		kill -0 "$server" || { cat log; exit 1; }
		sleep 1
	done
	KURA_SEED_PASSWORD=made-up-password-1 "$work/seed" -small -url "http://$address"
	kill "$server"
	wait "$server" || :
	server=
	"$work/kura" backup backup.tar.gz
	tar -xzf backup.tar.gz
	gzip -9n <"$3" >"$out/$version.$1.${3##*.}.gz"
	cd "$root"
}
dump sqlite "" kura.db
dump postgres "$KURA_DUMP_POSTGRES_URL" database.jsonl
ls -l "$out"
