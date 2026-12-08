# 段交接复算包：miscite-demo-main-pack

> 本包由 LanguageRelay 段导出工具从整场档案 `/tmp/tmp.f3pw2UYSFz/source.json` 切出，只包含目标原讲段 **main** 真正依赖的交接、需求、许可窗与观察时点。
>
> 包内 `archive/clean-show.json` 是一份可直接导入 LanguageRelay 的干净档案；
> 用它独立复算得到的选择结果、未满足需求与断点，与整场查看（同一时点、segment 范围）逐字段一致。

## 1. 来源与指纹

| 项 | 值 |
| --- | --- |
| 整场场次 ID | `miscite-demo` |
| 源文件 | `/tmp/tmp.f3pw2UYSFz/source.json` |
| 源场次重编码 SHA-256（与服务端 `X-Snapshot-SHA256` 同口径） | `7af82c7e423698f4cc6adae2f7ec4ec91c27ab679c86de0cfee753615c7dba63` |
| 源文件字节 SHA-256 | `b8d5ef8e68a7fc595cac88d0870e137e68ae687cfc75449b9eed27b02b2aab4e` |
| 目标原讲段 | `main`（讲者代号 `chief-anchor`，语言 `es`，可听起点 1000 ms） |
| 导出时间（UTC） | 2026-12-08T08:43:49Z |
| 包格式 | `languagerelay-segment-pack/v1` |

## 2. 包内依赖（真正进入裁决闭包的记录）

| 类别 | 编号 |
| --- | --- |
| 原讲段 | `main`, `ghost` |
| 需求（demands） | `main-de` |
| 交接（handoffs，含父链） | `main-pivot`, `main-relay-de`, `ghost-pivot` |
| 许可窗（windows，按译台/方向匹配） | `w-mesa-es-en`, `w-bruecke-en-de` |

闭包口径：目标段的全部需求；登记在该段名下的全部交接；沿 `parent_id` 递归可达的上游交接（计划口径只允许一跳直听原讲或两跳接力）；以及闭包交接所用 `(booth, from, to)` 方向上的全部许可窗（重叠窗中按字典序最先的合规窗号中选）。时点截断包含恰好在该时点完成的输出。

### 观察时点

| at_ms | 性质 | 说明 / 出处 |
| --- | --- | --- |
| 1800 | `settled` | 目标段最后一条译出 main-relay-de 完成，本段结论落定（`handoff:main-relay-de.voiced_ms`） |

各记录自身的接听/译出时刻见 `manifest.json` 的 `event_timeline`。

## 3. 复算结论对照表（包内干净档案 vs 整场查看）

下表由与服务端相同的 `internal/replay` 引擎分别对**整场源档案**和**包内干净档案**在每个观察时点运行后比对生成；`reports/full-at-<ms>.json` 是整场金标准，`reports/pack-at-<ms>.json` 是包内复算，二者结构完全相等（`verify.sh` 会再次独立校验）。

### 观察时点 1800 ms — 目标段最后一条译出 main-relay-de 完成，本段结论落定

| 需求 | 目标语 | 状态 | 获选交接 | 总耗时 | 保留的候选裁决 / 断点 |
| --- | --- | --- | --- | --- | --- |
| `main-de` | `de` | **断开** (`broken`) | `—` | — | `main-relay-de`@1800ms 裁决 `different_original`（at_hop=`main-relay-de`，related=`ghost-pivot`） |

状态口径：`covered` 按时（最早完成的可核验候选胜出，同刻按交接编号排序）；`late` 译通但超过需求总时限；`broken` 出现了目标语输出但所有候选链都有断点；`missing` 观察范围内没有该段目标语输出。断点码含义见仓库 `internal/webui/pages/data/reading.js` 的中文对照（如 `heard_before_ready` 在上游可听前接听、`different_original` 上游来自其他原讲段、`direction_not_covered` 译台未许可该方向、`upstream_unobserved` 上游缺失或尚未译出）。

## 4. 如何独立打开与复算

### 方式 A：包内一键校验（推荐，离线）

```sh
sh verify.sh
```

脚本调用 `bin/relaypack`（linux/amd64，由本仓 `cmd/relaypack` 编译，内含与服务端一致的 replay/evidence 代码），依次校验 `checksums.txt`、`archive/clean-show.json` 能否通过严格导入、并在每个观察时点重放并与 `reports/full-*.json` 金标准逐字段比对。

### 方式 B：导入另一份 LanguageRelay 干净档案（与整场查看同一服务）

在 LanguageRelay 源码仓根目录启动一个**新的**数据目录：

```sh
go run ./cmd/languagerelay -addr 127.0.0.1:8090 -data ./var/pack-recheck
```

另开终端，把本包干净档案作为新场次导入并逐时点复算（把 `<PACK_DIR>` 换成本包目录）：

```sh
curl -fsS -H 'Content-Type: application/json' --data-binary @<PACK_DIR>/archive/clean-show.json \
  http://127.0.0.1:8090/shows
curl -fsS 'http://127.0.0.1:8090/shows/miscite-demo/replay?segment=main&at_ms=1800'
```

也可打开浏览器操作台 http://127.0.0.1:8090/ ，导入 `archive/clean-show.json` 发布后，在开场段选择上述任一观察时点核对状态、获选链与时间轴；`evidence/full-<segment>-at-<ms>.csv` 是整场 `/evidence` 端点同口径下载的原始证据。

## 5. 误引另一个原讲段的处理

本包检出 **1 处跨段误引**，台账见 `mis-citations.json`：

| 引用方交接 | 字段 | 被引父交接 | 被引段编号 | 断点 | 可观察时点 |
| --- | --- | --- | --- | --- | --- |
| `main-relay-de` | `parent_id` | `ghost-pivot` | `ghost` | `different_original` | [1800] |

按任务要求，误引事实（上表与断点）完整保留；被误引段的讲者与内容未随包附上，`archive/clean-show.json` 中对应位置只有 `redacted/xx/0` 墓碑。`verify.sh` 会确认该断点在复算中原样重现。

## 6. 文件清单

完整性校验：`sha256sum -c checksums.txt`（或直接运行 `sh verify.sh`）。

- `README.md` — 中文交接说明、结论对照表与复算步骤
- `manifest.json` — 包清单：源指纹、观察时点、依赖闭包与误引台账
- `mis-citations.json` — 误引事实台账（本次无误引时为空列表）
- `verify.sh` — 离线一键复算与完整性校验入口
- `bin/relaypack` — linux/amd64 独立复算/校验工具（与服务端同一 replay 引擎）
- `archive/clean-show.json` — 干净档案：可直接导入 LanguageRelay 的场次文档
- `reports/full-at-<ms>.json` — 整场档案在各观察时点、目标段范围的 replay 金标准报告
- `reports/pack-at-<ms>.json` — 用包内干净档案经同一引擎复算的报告
- `evidence/full-<segment>-at-<ms>.csv` — 整场 /evidence 同口径原始证据 CSV
- `checksums.txt` — 包内全部文件的 SHA-256
