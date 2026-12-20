#!/usr/bin/env bash
# Drives the bot built from this checkout and saves evidence in .verify/<run>/.
# Usage: verify.sh <config-check|launch|doctor|seed|links|digest|logs|cleanup>
set -euo pipefail

SKILL_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(git -C "$SKILL_DIR" rev-parse --show-toplevel)"
RUN="${VERIFY_RUN:-local}"
OUT="$ROOT/.verify/$RUN"
export VERIFY_PORT="${VERIFY_PORT:-18080}"
VERIFY_VERSION="$(git -C "$ROOT" rev-parse --short HEAD)"
[ -z "$(git -C "$ROOT" status --porcelain)" ] || VERIFY_VERSION="$VERIFY_VERSION-dirty"
export VERIFY_VERSION

mkdir -p "$OUT"

compose() {
	docker compose -p "verify-lastfm-bot-$RUN" \
		-f "$ROOT/compose.local.yaml" -f "$SKILL_DIR/compose.verify.yaml" "$@"
}

die() { echo "verify: $*" >&2; exit 1; }

env_value() { sed -n "s/^$1=//p" "$ROOT/.env" 2>/dev/null | tail -1; }

need_env() {
	[ -f "$ROOT/.env" ] || die ".env is missing. Copy .env.example to .env and set DISCORD_TOKEN and CHANNEL_ID for a test bot."
	[ -n "$(env_value DISCORD_TOKEN)" ] || die "DISCORD_TOKEN is empty in .env"
	[ -n "$(env_value CHANNEL_ID)" ] || die "CHANNEL_ID is empty in .env"
}

aws_local() { compose run --rm -T --entrypoint aws dynamodb-init "$@"; }

wait_for_log() { # wait_for_log <seconds> <since> <pattern>
	local deadline=$(( $(date +%s) + $1 ))
	while [ "$(date +%s)" -lt "$deadline" ]; do
		if compose logs --no-log-prefix --since "$2" bot 2>/dev/null | grep -E "$3"; then return 0; fi
		[ -n "$(compose ps -q --status running bot)" ] || return 1
		sleep 3
	done
	return 1
}

cmd_config_check() {
	local bin="$OUT/bin/discord-bot" log="$OUT/config-check.txt" cwd fail=0
	(cd "$ROOT" && go build -o "$bin" .)
	cwd="$(mktemp -d)"
	: > "$log"
	run_case() { # run_case <name> <want-exit> <want-lines, | separated> -- <env assignments and args>
		local name="$1" want="$2" lines="$3"; shift 4
		local code=0 out
		out="$(cd "$cwd" && env -i PATH="$PATH" HOME="$cwd" ENV_FILE=/nonexistent "$@" 2>&1)" || code=$?
		{ echo "## $name"; echo "\$ $*"; echo "$out"; echo "exit=$code"; echo; } >> "$log"
		[ "$code" = "$want" ] || { echo "FAIL $name: exit $code, want $want"; fail=1; }
		local IFS='|'
		for line in $lines; do
			echo "$out" | grep -qF "$line" || { echo "FAIL $name: output lacks '$line'"; fail=1; }
		done
		[ "$fail" = 1 ] || echo "ok   $name"
	}
	run_case "missing required variables" 2 \
		"DISCORD_TOKEN is required|CHANNEL_ID is required|TABLE_NAME is required" -- "$bin"
	run_case "every invalid value is reported at once" 2 \
		"DIGEST_SCHEDULE|DIGEST_TIMEZONE|HEALTH_PORT|SPOTIFY_ID and SPOTIFY_SECRET must be set together" -- \
		DISCORD_TOKEN=x CHANNEL_ID=1 TABLE_NAME=t DIGEST_SCHEDULE=nope DIGEST_TIMEZONE=Mars/Phobos \
		HEALTH_PORT=99999 SPOTIFY_ID=a "$bin"
	run_case "healthcheck fails when no bot is running" 1 "" -- HEALTH_PORT=1 "$bin" healthcheck
	rm -rf "$cwd"
	echo "evidence: $log"
	return "$fail"
}

cmd_launch() {
	need_env
	local since; since="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	compose up --build -d
	if ! wait_for_log 120 "$since" 'connected to discord'; then
		compose logs --no-log-prefix --tail 30 bot >&2 || true
		die "the bot did not connect to Discord. Read the log above, then run 'verify.sh cleanup'."
	fi
	cmd_doctor
}

cmd_doctor() {
	local fail=0 health
	[ -n "$(compose ps -q --status running bot)" ] || die "no bot container is running for run '$RUN'. Run 'verify.sh launch'."
	compose port bot 8080 | grep -q ":$VERIFY_PORT\$" || { echo "FAIL port $VERIFY_PORT is not mapped to this run's bot"; fail=1; }
	if compose logs --no-log-prefix bot | grep -q "starting lastfm-stats-discord.*version=$VERIFY_VERSION\$"; then
		echo "ok   build $VERIFY_VERSION"
	else
		echo "FAIL the running bot was not built from $VERIFY_VERSION. Run 'verify.sh launch' again."; fail=1
	fi
	health="$(curl -s -m 5 -w '\n%{http_code}' "http://127.0.0.1:$VERIFY_PORT/healthz" || true)"
	echo "$health" > "$OUT/healthz.txt"
	if [ "$(echo "$health" | tail -1)" = 200 ]; then echo "ok   healthz $(echo "$health" | head -1)"; else echo "FAIL healthz: $health"; fail=1; fi
	return "$fail"
}

cmd_seed() { # seed <discord-id> <lastfm|listenbrainz> <name>
	[ $# = 3 ] || die "usage: verify.sh seed <discord-id> <lastfm|listenbrainz> <name>"
	local attr
	case "$2" in
		lastfm) attr=lastFMName ;;
		listenbrainz) attr=listenBrainzName ;;
		*) die "service must be lastfm or listenbrainz" ;;
	esac
	aws_local dynamodb put-item --table-name links \
		--item "{\"discordID\":{\"N\":\"$1\"},\"$attr\":{\"S\":\"$3\"}}"
	cmd_links
}

cmd_links() {
	aws_local dynamodb scan --table-name links --output json | tee "$OUT/links.json" | jq -c '.Items[]'
	echo "evidence: $OUT/links.json"
}

cmd_digest() {
	need_env
	local since result
	since="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	VERIFY_DIGEST_SCHEDULE='* * * * *' compose up -d bot
	result="$(wait_for_log 300 "$since" 'weekly digest (posted|failed)|posting weekly digest' | tail -1)" || true
	compose up -d bot # back to the default schedule so the channel gets one digest, not one a minute
	compose logs --no-log-prefix --since "$since" bot > "$OUT/digest.log"
	printf 'header = "Authorization: Bot %s"\nurl = "https://discord.com/api/v10/channels/%s/messages?limit=10"\n' \
		"$(env_value DISCORD_TOKEN | sed 's/^Bot //')" "$(env_value CHANNEL_ID)" |
		curl -s -m 15 -K - | jq '[.[]? | {id, timestamp, author: .author.username, content, embeds: [.embeds[]? | {title, url, description, color, image: .image.url}], attachments: [.attachments[]?.filename]}]' \
		> "$OUT/channel-messages.json" || echo "warning: could not read the channel through the Discord API"
	echo "evidence: $OUT/digest.log $OUT/channel-messages.json"
	echo "$result" | grep -q 'weekly digest posted' || die "the digest was not posted: ${result:-no digest log line within 300s}"
	echo "ok   $result"
}

cmd_logs() { compose logs --no-log-prefix --tail "${1:-100}" bot | tee "$OUT/bot.log"; }

cmd_cleanup() {
	compose logs --no-log-prefix bot > "$OUT/bot.log" 2>/dev/null || true
	compose down -v --remove-orphans
	rm -rf "$OUT/bin"
	echo "evidence kept in $OUT"
}

case "${1:-}" in
	config-check) cmd_config_check ;;
	launch) cmd_launch ;;
	doctor) cmd_doctor ;;
	seed) shift; cmd_seed "$@" ;;
	links) cmd_links ;;
	digest) cmd_digest ;;
	logs) shift; cmd_logs "$@" ;;
	cleanup) cmd_cleanup ;;
	*) sed -n '2,3p' "$0" | sed 's/^# //'; exit 64 ;;
esac
