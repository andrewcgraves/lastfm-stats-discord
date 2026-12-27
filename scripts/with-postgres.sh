#!/bin/sh
# Runs a command with TEST_DATABASE_URL set. Uses the caller's database when the
# variable is already set, and otherwise a throwaway container that is removed
# when the command ends.
#
#   scripts/with-postgres.sh go test ./internal/store
set -eu

if [ -n "${TEST_DATABASE_URL:-}" ]; then
	exec "$@"
fi

if ! docker info >/dev/null 2>&1; then
	echo "with-postgres: the store tests need Postgres. Start Docker, or set TEST_DATABASE_URL to a postgres:// URL." >&2
	exit 1
fi

# Durability is off: the data does not outlive the run.
id=$(docker run -d --rm -e POSTGRES_PASSWORD=test -p 127.0.0.1::5432 --tmpfs /var/lib/postgresql/data \
	postgres:17-alpine -c fsync=off -c full_page_writes=off)
trap 'docker rm -f "$id" >/dev/null' EXIT
trap 'exit 130' INT TERM

port=$(docker port "$id" 5432/tcp | sed 's/.*://')
# The image starts a temporary server on its socket first, so ask over TCP.
tries=0
until docker exec "$id" pg_isready -q -h 127.0.0.1 -U postgres; do
	tries=$((tries + 1))
	if [ "$tries" -gt 150 ]; then
		echo "with-postgres: Postgres was not ready after 30s" >&2
		docker logs --tail 20 "$id" >&2
		exit 1
	fi
	sleep 0.2
done

TEST_DATABASE_URL="postgres://postgres:test@127.0.0.1:$port/postgres?sslmode=disable" "$@"
