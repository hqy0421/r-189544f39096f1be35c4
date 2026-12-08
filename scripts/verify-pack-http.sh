#!/bin/sh
# End-to-end proof that the pack's clean archive reproduces the whole-show
# conclusions through the REAL LanguageRelay HTTP service:
#
#   * server A imports the full fixtures/forum.json
#   * server B imports <pack>/archive/clean-show.json (the sliced pack)
#   * for every observation point the segment=intro replay JSON is compared
#     byte-for-byte between the two independent archives/processes
#   * the full-archive /evidence CSV at 1800 ms is compared with the CSV
#     bundled in the pack
#
#   sh scripts/verify-pack-http.sh [pack-dir]
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo"
if [ -x /opt/go/bin/go ]; then PATH="/opt/go/bin:$PATH"; fi
export GOPROXY="${GOPROXY:-off}" GOFLAGS="${GOFLAGS:--mod=readonly}"

PACK_DIR=${1:-exports/harbor-forum-intro-pack}
[ -f "$PACK_DIR/archive/clean-show.json" ] || { echo "pack archive missing: $PACK_DIR" >&2; exit 2; }

PORT_FULL=${PORT_FULL:-18091}
PORT_PACK=${PORT_PACK:-18092}
BASE_FULL="http://127.0.0.1:$PORT_FULL"
BASE_PACK="http://127.0.0.1:$PORT_PACK"
WORK=$(mktemp -d)
PIDS=""
cleanup() {
	for pid in $PIDS; do kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; done
	rm -rf -- "$WORK"
}
trap cleanup EXIT INT TERM

echo ">> build server"
go build -o "$WORK/languagerelay" ./cmd/languagerelay

echo ">> start full-show server on $PORT_FULL"
"$WORK/languagerelay" -addr "127.0.0.1:$PORT_FULL" -data "$WORK/data-full" >"$WORK/full.log" 2>&1 &
PID_FULL=$!
PIDS="$PIDS $PID_FULL"
echo ">> start pack-archive server on $PORT_PACK"
"$WORK/languagerelay" -addr "127.0.0.1:$PORT_PACK" -data "$WORK/data-pack" >"$WORK/pack.log" 2>&1 &
PID_PACK=$!
PIDS="$PIDS $PID_PACK"

wait_health() {
	base=$1
	i=0
	until curl -fsS "$base/healthz" >/dev/null 2>&1; do
		i=$((i + 1))
		if [ "$i" -ge 60 ]; then
			echo "server did not become healthy: $base" >&2
			cat "$WORK"/*.log >&2 || true
			exit 1
		fi
		sleep 0.25
	done
}
wait_health "$BASE_FULL"
wait_health "$BASE_PACK"

echo ">> import full fixture"
curl -fsS -H 'Content-Type: application/json' --data-binary @fixtures/forum.json "$BASE_FULL/shows" >"$WORK/import-full.json"
cat "$WORK/import-full.json"; echo
echo ">> import pack clean archive"
curl -fsS -H 'Content-Type: application/json' --data-binary @"$PACK_DIR/archive/clean-show.json" "$BASE_PACK/shows" >"$WORK/import-pack.json"
cat "$WORK/import-pack.json"; echo

# Fingerprint agreement between the manifest and the live full archive.
MANIFEST_SHA=$(sed -n 's/.*"snapshot_sha256": "\([0-9a-f]*\)".*/\1/p' "$PACK_DIR/manifest.json" | head -1)
LIVE_SHA=$(curl -fsS -D - -o /dev/null "$BASE_FULL/shows/harbor-forum" | tr -d '\r' | awk -F': ' 'tolower($1)=="x-snapshot-sha256"{print $2}')
echo ">> snapshot sha manifest=$MANIFEST_SHA live=$LIVE_SHA"
[ "$MANIFEST_SHA" = "$LIVE_SHA" ] || { echo "snapshot fingerprint mismatch" >&2; exit 1; }

FAIL=0
for at in 1000 1799 1800 1950; do
	curl -fsS "$BASE_FULL/shows/harbor-forum/replay?segment=intro&at_ms=$at" >"$WORK/full-$at.json"
	curl -fsS "$BASE_PACK/shows/harbor-forum/replay?segment=intro&at_ms=$at" >"$WORK/pack-$at.json"
	if cmp -s "$WORK/full-$at.json" "$WORK/pack-$at.json"; then
		echo ">> at_ms=$at replay JSON byte-identical between full archive and pack archive"
	else
		echo "!! at_ms=$at replay diverges" >&2
		diff -u "$WORK/full-$at.json" "$WORK/pack-$at.json" >&2 || true
		FAIL=1
	fi
done

echo ">> compare full-archive evidence CSV at 1800 with pack-bundled CSV"
curl -fsS "$BASE_FULL/shows/harbor-forum/evidence?segment=intro&at_ms=1800" >"$WORK/evidence-1800.csv"
if cmp -s "$WORK/evidence-1800.csv" "$PACK_DIR/evidence/full-intro-at-1800.csv"; then
	echo ">> evidence CSV byte-identical to pack artifact"
else
	echo "!! evidence CSV differs from bundled artifact" >&2
	diff -u "$PACK_DIR/evidence/full-intro-at-1800.csv" "$WORK/evidence-1800.csv" | head -40 >&2 || true
	FAIL=1
fi

if [ "$FAIL" -ne 0 ]; then
	echo "HTTP CROSS-CHECK FAILED" >&2
	exit 1
fi
echo "HTTP CROSS-CHECK PASS: independent pack archive reproduces whole-show replay and evidence."
