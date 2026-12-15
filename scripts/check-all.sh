#!/usr/bin/env bash
# check-all.sh runs every check the plugin has, as CI does: formatting, vet
# and the race tests of the plugin and its demo, and scripts/check-serve.sh
# against a freshly built demo. The driver's Postgres suites run too when
# LARAVELDRIVER_POSTGRES_URL is set; testbench/ runs all of it in Docker,
# with a Postgres of its own.
#
# It leaves the demo's .env, database and app binary alone: the demo runs on
# environment variables, which win over .env, and a database and binary in a
# directory of its own.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
step() { printf '\n== %s\n' "$*"; }

step "formatting"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "Not formatted with gofmt:"
	echo "$unformatted"
	exit 1
fi

step "plugin: vet and race tests"
if [ -z "${LARAVELDRIVER_POSTGRES_URL:-}" ]; then
	echo "LARAVELDRIVER_POSTGRES_URL isn't set: the driver's Postgres suites skip."
fi
go vet ./...
go test -count=1 -race ./...

step "demo: vet and race tests"
(cd demo && DATABASE_URL="sqlite:$tmp/test.sqlite" go vet ./... && DATABASE_URL="sqlite:$tmp/test.sqlite" go test -count=1 -race ./...)

step "demo: serving"
(cd demo && go build -o "$tmp/app" .)
export APP="$tmp/app" APP_ENV=local DATABASE_URL="sqlite:$tmp/serve.sqlite"
APP_KEY="base64:$(head -c 32 /dev/urandom | base64)"
export APP_KEY
(cd demo && "$APP" migrate --force >/dev/null)
scripts/check-serve.sh

printf '\nAll checks passed.\n'
