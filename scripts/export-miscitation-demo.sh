#!/bin/sh
# End-to-end demonstration of the mis-citation rule using a synthetic show in
# which the target segment "main" has a German relay whose parent_id points at
# a handoff registered to ANOTHER original segment ("ghost").
#
# The exported pack must:
#   * preserve the mis-citation fact and the different_original breakpoint;
#   * reproduce that breakpoint from the redacted clean archive;
#   * contain NO file with the mis-cited segment's real speaker/content;
#   * import into a real LanguageRelay server, whose readback also redacts.
#
# Output: exports/self-test-mis-citation/
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo"
if [ -x /opt/go/bin/go ]; then PATH="/opt/go/bin:$PATH"; fi
export GOPROXY="${GOPROXY:-off}" GOFLAGS="${GOFLAGS:--mod=readonly}"

PACK_DIR="exports/self-test-mis-citation"
PORT=${MISCITE_PORT:-18093}
BASE="http://127.0.0.1:$PORT"
WORK=$(mktemp -d)
PID=""
cleanup() {
	if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
	rm -rf -- "$WORK"
}
trap cleanup EXIT INT TERM

echo ">> build relaypack and server"
go build -o bin/relaypack ./cmd/relaypack
go build -o "$WORK/languagerelay" ./cmd/languagerelay

# The synthetic source lives in its own temporary directory; only its path is
# passed to the exporter and server.
cat >"$WORK/source.json" <<'JSON'
{
  "id": "miscite-demo",
  "segments": [
    {"id": "main", "speaker": "chief-anchor", "language": "es", "at_ms": 1000},
    {"id": "ghost", "speaker": "ghost-speaker-9", "language": "ru", "at_ms": 4000}
  ],
  "demands": [
    {"id": "main-de", "segment_id": "main", "target": "de", "budget_ms": 2000}
  ],
  "windows": [
    {"id": "w-mesa-es-en", "booth": "mesa", "from": "es", "to": "en", "start_ms": 0, "end_ms": 20000},
    {"id": "w-bruecke-en-de", "booth": "bruecke", "from": "en", "to": "de", "start_ms": 0, "end_ms": 20000}
  ],
  "handoffs": [
    {"id": "main-pivot", "segment_id": "main", "booth": "mesa", "from": "es", "to": "en", "heard_ms": 1100, "voiced_ms": 1400},
    {"id": "main-relay-de", "segment_id": "main", "parent_id": "ghost-pivot", "booth": "bruecke", "from": "en", "to": "de", "heard_ms": 1500, "voiced_ms": 1800},
    {"id": "ghost-pivot", "segment_id": "ghost", "booth": "mesa", "from": "es", "to": "en", "heard_ms": 1100, "voiced_ms": 1400}
  ]
}
JSON

echo ">> export mis-citation pack"
rm -rf -- "$PACK_DIR"
./bin/relaypack export -show "$WORK/source.json" -segment main -out "$PACK_DIR" -at 1800 | sed -n '1,40p'

echo ">> pack verify.sh"
sh "$PACK_DIR/verify.sh" >"$WORK/verify.out"
grep -q "CONSISTENT" "$WORK/verify.out"
grep -q "different_original@main-relay-de->ghost-pivot" "$WORK/verify.out"
echo "   verifier reproduced different_original breakpoint"

echo ">> redaction scan over pack files (excluding the generic tool binary)"
if grep -RIl --exclude=relaypack "ghost-speaker-9" "$PACK_DIR" | grep -q .; then
	echo "!! real mis-cited speaker leaked into pack:" >&2
	grep -RIl --exclude=relaypack "ghost-speaker-9" "$PACK_DIR" >&2
	exit 1
fi
if grep -RIl --exclude=relaypack '"language": "ru"' "$PACK_DIR" | grep -q .; then
	echo "!! real mis-cited segment language leaked into pack" >&2
	exit 1
fi
echo "   no real speaker/content of the mis-cited segment in any pack text file"
grep -q '"cited_segment_id": "ghost"' "$PACK_DIR/mis-citations.json"
grep -q "different_original" "$PACK_DIR/mis-citations.json"
echo "   mis-citation fact preserved in mis-citations.json"

echo ">> open the pack archive in a real LanguageRelay server"
"$WORK/languagerelay" -addr "127.0.0.1:$PORT" -data "$WORK/shows" >"$WORK/server.log" 2>&1 &
PID=$!
i=0
until curl -fsS "$BASE/healthz" >/dev/null 2>&1; do
	i=$((i + 1)); [ "$i" -ge 60 ] && { cat "$WORK/server.log" >&2; exit 1; }; sleep 0.25
done
curl -fsS -H 'Content-Type: application/json' --data-binary @"$PACK_DIR/archive/clean-show.json" "$BASE/shows" >/dev/null
curl -fsS "$BASE/shows/miscite-demo" >"$WORK/readback.json"
if grep -q "ghost-speaker-9" "$WORK/readback.json"; then
	echo "!! server readback contains redacted segment speaker" >&2; exit 1
fi
grep -Eq '"speaker":"redacted"' "$WORK/readback.json" && echo "   server readback shows redaction tombstone"
curl -fsS "$BASE/shows/miscite-demo/replay?segment=main&at_ms=1800" >"$WORK/replay.json"
grep -Eq '"code":"?different_original"?' "$WORK/replay.json" || grep -q "different_original" "$WORK/replay.json"
grep -Eq '"status":"?broken"?' "$WORK/replay.json" || grep -q '"status": "broken"' "$WORK/replay.json"
echo "   HTTP replay from the clean archive returns broken/different_original"

echo
echo "MIS-CITATION DEMO PASS: fact and breakpoint preserved; mis-cited speaker/content excluded."
echo "Demo pack: $PACK_DIR"
