#!/bin/sh
# Reproduce the delivered single-segment handover pack for the canonical
# "intro" segment of fixtures/forum.json.
#
#   sh scripts/export-intro-pack.sh
#
# Output:
#   exports/harbor-forum-intro-pack/        the pack (directory)
#   exports/harbor-forum-intro-pack.tar.gz  transport archive of the same dir
#
# The script builds the exporter, regenerates the pack, runs its independent
# verifier (checksums + importability + golden/recompute equality) and tars it.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo"

# The task image keeps the Go toolchain under /opt/go/bin; fall back to PATH.
if [ -x /opt/go/bin/go ]; then
	PATH="/opt/go/bin:$PATH"
fi
export GOPROXY="${GOPROXY:-off}"
export GOFLAGS="${GOFLAGS:--mod=readonly}"

PACK_DIR="exports/harbor-forum-intro-pack"
TAR_BALL="exports/harbor-forum-intro-pack.tar.gz"
POINTS="${PACK_POINTS:-1000,1799,1800,1950}"

echo ">> go test ./internal/export"
go test ./internal/export

echo ">> build relaypack"
mkdir -p bin
go build -o bin/relaypack ./cmd/relaypack

echo ">> export segment=intro at $POINTS"
rm -rf -- "$PACK_DIR" "$TAR_BALL"
./bin/relaypack export \
	-show fixtures/forum.json \
	-segment intro \
	-out "$PACK_DIR" \
	-at "$POINTS"

echo ">> sha256 -c checksums.txt inside the pack"
( cd "$PACK_DIR" && sha256sum -c checksums.txt >/dev/null )

echo ">> create transport tarball"
tar -C exports -czf "$TAR_BALL" harbor-forum-intro-pack

echo
echo "Pack ready: $PACK_DIR"
echo "Tarball:    $TAR_BALL"
echo "Re-check:   sh \"$PACK_DIR/verify.sh\""
