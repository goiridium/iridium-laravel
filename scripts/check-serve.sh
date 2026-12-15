#!/usr/bin/env bash
# check-serve.sh checks, against the demo's built binary, what the package
# tests can't, since they serve no real connections:
#
#   1. `./app list` builds Iridium without showing its startup notices.
#   2. The server logs Iridium's startup notices once, through Laravel's log.
#   3. An Iridium event stream outlives Laravel's 30 s route timeout.
#   4. A stalled request body is cut off by Iridium's 30 s read timeout. The
#      body is JSON: Laravel's SpoofMethods reads up to 64 KiB of a form body
#      before routing, with no deadline, so a stalled form never reaches the
#      plugin (an upstream gap; see INTEGRATION-PLAN.md section 8).
#   5. Stopping the server with a stream open takes under 2 s.
#
# That building Iridium opens no database connection is a package test
# (TestBuildingOpensNoConnection), since the demo has no Postgres driver.
#
# Build the demo first:
#
#   (cd demo && go build -o app .) && scripts/check-serve.sh
#
# It serves on PORT (8419 by default), so a demo server already running on
# its usual port can stay up. APP names another binary of the demo to check
# than demo/app, as scripts/check-all.sh does.
set -euo pipefail
cd "$(dirname "$0")/../demo"
app=${APP:-./app}
port=${PORT:-8419}
base="http://127.0.0.1:$port"
failed=0
pass() { echo "  ok: $*"; }
fail() { echo "  FAIL: $*"; failed=1; }
now() { python3 -c 'import time; print(time.time())'; }
elapsed() { python3 -c "import sys; print(f'{float(sys.argv[2]) - float(sys.argv[1]):.1f}')" "$1" "$2"; }

echo "1. ./app list"
if out=$("$app" list 2>&1); then
	pass "./app list succeeded"
else
	fail "./app list failed:"$'\n'"$out"
fi
if grep -q "development settings" <<<"$out"; then
	fail "./app list printed Iridium's development notice"
else
	pass "no Iridium notice in ./app list"
fi

echo "2. serving on $port"
log=$(mktemp)
SERVER_PORT=$port "$app" serve >"$log" 2>&1 &
server=$!
stream=""
trap 'kill $server ${stream:-} 2>/dev/null || true; rm -f "$log"' EXIT
for _ in $(seq 100); do
	curl -fs -o /dev/null "$base/up" && break
	sleep 0.1
done
curl -fs -o /dev/null "$base/up" || { cat "$log"; echo "FAIL: the server didn't start"; exit 1; }
sleep 1
count=$(grep -c "development settings" "$log" || true)
if [ "$count" = 1 ]; then
	pass "Iridium's development notice logged once: $(grep "development settings" "$log" | cut -c1-90)..."
else
	fail "Iridium's development notice logged $count times"
fi

echo "3 and 4. an event stream and a stalled body, for 35 s"
curl -sN -o /dev/null -H "Accept: text/event-stream" "$base/admin/ir/sse" &
stream=$!
# A JSON POST promising 100 bytes that sends 2, then waits for the server to
# end the connection, for up to 45 s. It goes to an Iridium route: the demo's
# /admin/login is the plugin's sign-in page, a Laravel route (SignInWithLaravel),
# which Iridium's read timeout doesn't cover.
python3 - "$port" >"$log.body" <<'EOF' &
import socket, sys, time
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])))
s.sendall(b"POST /admin/post/create/form/action HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\nab")
start = time.time()
s.settimeout(45)
try:
    while s.recv(4096):
        pass
    print(f"closed {time.time() - start:.1f}")
except socket.timeout:
    print("open")
EOF
body=$!
sleep 35
if kill -0 $stream 2>/dev/null; then
	pass "the event stream is still open after 35 s"
else
	fail "the event stream ended within 35 s"
fi
wait $body || true
result=$(cat "$log.body"); rm -f "$log.body"
case $result in
closed*) pass "the server ended the stalled body's connection after ${result#closed }s" ;;
*) fail "the stalled body's connection was still open after 45 s" ;;
esac

echo "5. stopping with the stream open"
start=$(now)
kill -TERM $server
wait $server || true
took=$(elapsed "$start" "$(now)")
if python3 -c "import sys; sys.exit(0 if float(sys.argv[1]) < 2 else 1)" "$took"; then
	pass "stopped in ${took}s"
else
	fail "stopping took ${took}s"
fi
kill -0 $stream 2>/dev/null && fail "the event stream is still open after the server stopped"

[ $failed = 0 ] && echo "all checks passed" || { echo "some checks failed; the server's log:"; cat "$log"; exit 1; }
