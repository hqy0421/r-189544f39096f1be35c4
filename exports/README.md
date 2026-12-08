# 段交接包导出产物

本目录存放按任务要求导出的**单原讲段交接包**，由仓内 `internal/export`
（CLI：`cmd/relaypack`）从 `fixtures/forum.json` 切出，复算口径与服务端
`internal/replay` 完全一致。

## 主交付物：`harbor-forum-intro-pack/`

目标原讲段为整场论坛的开场段 `intro`（讲者代号 `facilitator`，西语 `es`，
1000 ms 可听）。包内只含该段真正依赖的：

- **需求**：`intro-de`、`intro-it`、`intro-fr`；
- **交接**：`intro-pivot`（西→英一跳）、`intro-relay-de` / `intro-early-de`
  （英→德两跳，含 1799 ms 时的过早开始候选）、`intro-relay-it`（英→意）、
  `intro-direct-fr`（西→法直听）；
- **许可窗**：上述方向匹配到的全部 5 个窗（含重叠的 `w-es-en-bis`）；
- **观察时点**：1000 / 1799 / 1800 / 1950 ms，每个时点附整场金标准报告、
  包内复算报告与同口径证据 CSV。

独立打开后的结论与整场查看逐字段一致（已用两个独立服务进程做 HTTP 字节比对）：

| 时点 | intro-de | intro-fr | intro-it |
| --- | --- | --- | --- |
| 1000 | 未观察 missing | 未观察 missing | 未观察 missing |
| 1799 | 断开 broken（`intro-early-de` 过早接听 `heard_before_ready`） | 按时 covered（`intro-direct-fr`，700 ms） | 未观察 missing |
| 1800 | 按时 covered（`intro-relay-de`，800 ms；早候选断点保留） | 按时 covered（700 ms） | 未观察 missing |
| 1950 | 按时 covered（800 ms；早候选断点保留） | 按时 covered（700 ms） | 超时 late（`intro-relay-it`，950 ms > 预算 450） |

复验方式：

```sh
sh harbor-forum-intro-pack/verify.sh          # 包内自带 linux/amd64 校验工具
sha256sum -c harbor-forum-intro-pack/checksums.txt
sh scripts/verify-pack-http.sh               # 双服务 HTTP 字节级交叉核对
sh scripts/export-intro-pack.sh               # 重新生成包与 tar.gz
```

传输归档：`harbor-forum-intro-pack.tar.gz`（目录的 gzip tar，解压后 `sh verify.sh` 即可）。

## 误引规则自测：`self-test-mis-citation/`

仓内真实 `forum.json` 的 `intro` 闭包**没有**跨段误引，因此主包的
`mis-citations.json` 为空。为证明“遇到误引另一个原讲段时保留误引事实、
但不附上被误引段讲者和内容”的规则，`scripts/export-miscitation-demo.sh`
用合成档案构造了 `main-relay-de.parent_id -> ghost-pivot`
（父交接登记在另一原讲段 `ghost` 名下）的情形并导出本演示包：

- `mis-citations.json` 完整保留引用关系、断点码 `different_original` 与可观察时点；
- `archive/clean-show.json` 保留被引父交接（断点才能原样复现），但被误引段
  `ghost` 的真实讲者 `ghost-speaker-9` 与 `ru`/`4000` 记录被替换为
  `redacted/xx/0` 墓碑；全包文本扫描不到真实讲者；
- 包校验与真实服务 HTTP 复算均返回 `broken / different_original`。

对应回归测试：`go test ./internal/export/`（含正常切片、误引脱敏、篡改检测）。
