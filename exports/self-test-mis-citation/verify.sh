#!/bin/sh
# LanguageRelay 段交接包：离线复算与完整性校验。
# 优先使用包内自带的 linux/amd64 校验工具；无需启动服务、无需联网。
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN="$DIR/bin/relaypack"
if [ -x "$BIN" ]; then
	exec "$BIN" verify --pack "$DIR"
fi
if command -v relaypack >/dev/null 2>&1; then
	exec relaypack verify --pack "$DIR"
fi
echo "未找到可执行的包内校验工具 bin/relaypack（本包内置 linux/amd64 版本）。" >&2
echo "替代方式一：在 LanguageRelay 源码仓根目录执行  go run ./cmd/relaypack verify --pack \"$DIR\"" >&2
echo "替代方式二：启动服务并导入 archive/clean-show.json，然后访问" >&2
echo "  /shows/<show_id>/replay?segment=<segment>&at_ms=<观察时点>" >&2
exit 127
