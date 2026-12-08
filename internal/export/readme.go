package export

import (
	"fmt"
	"strings"
)

// renderREADME builds the Chinese handover guide embedded in every pack.
func (b *Bundle) renderREADME() string {
	m := b.Manifest
	var sb strings.Builder
	w := &sb

	w.WriteString("# 段交接复算包：" + m.PackID + "\n\n")
	w.WriteString("> 本包由 LanguageRelay 段导出工具从整场档案 `")
	w.WriteString(m.Source.Path)
	w.WriteString("` 切出，只包含目标原讲段 **")
	w.WriteString(m.TargetSegment.ID)
	w.WriteString("** 真正依赖的交接、需求、许可窗与观察时点。\n>\n")
	w.WriteString("> 包内 `archive/clean-show.json` 是一份可直接导入 LanguageRelay 的干净档案；\n")
	w.WriteString("> 用它独立复算得到的选择结果、未满足需求与断点，与整场查看（同一时点、segment 范围）逐字段一致。\n\n")

	w.WriteString("## 1. 来源与指纹\n\n")
	w.WriteString("| 项 | 值 |\n| --- | --- |\n")
	w.WriteString("| 整场场次 ID | `" + m.Source.ShowID + "` |\n")
	if m.Source.Path != "" {
		w.WriteString("| 源文件 | `" + m.Source.Path + "` |\n")
	}
	w.WriteString("| 源场次重编码 SHA-256（与服务端 `X-Snapshot-SHA256` 同口径） | `" + m.Source.SnapshotSHA256 + "` |\n")
	if m.Source.SourceBytesSHA256 != "" {
		w.WriteString("| 源文件字节 SHA-256 | `" + m.Source.SourceBytesSHA256 + "` |\n")
	}
	w.WriteString("| 目标原讲段 | `" + m.TargetSegment.ID + "`（讲者代号 `" + m.TargetSegment.Speaker +
		"`，语言 `" + m.TargetSegment.Language + "`，可听起点 " + fmtInt(m.TargetSegment.AtMS) + " ms） |\n")
	w.WriteString("| 导出时间（UTC） | " + m.CreatedAt + " |\n")
	w.WriteString("| 包格式 | `" + m.Format + "/v" + m.FormatVersion + "` |\n\n")

	w.WriteString("## 2. 包内依赖（真正进入裁决闭包的记录）\n\n")
	w.WriteString("| 类别 | 编号 |\n| --- | --- |\n")
	w.WriteString("| 原讲段 | " + joinBackticks(m.Included.Segments) + " |\n")
	w.WriteString("| 需求（demands） | " + joinBackticks(m.Included.Demands) + " |\n")
	w.WriteString("| 交接（handoffs，含父链） | " + joinBackticks(m.Included.Handoffs) + " |\n")
	w.WriteString("| 许可窗（windows，按译台/方向匹配） | " + joinBackticks(m.Included.Windows) + " |\n\n")
	w.WriteString("闭包口径：目标段的全部需求；登记在该段名下的全部交接；沿 `parent_id` 递归可达的上游交接" +
		"（计划口径只允许一跳直听原讲或两跳接力）；以及闭包交接所用 `(booth, from, to)` 方向上的全部许可窗" +
		"（重叠窗中按字典序最先的合规窗号中选）。时点截断包含恰好在该时点完成的输出。\n\n")

	w.WriteString("### 观察时点\n\n")
	w.WriteString("| at_ms | 性质 | 说明 / 出处 |\n| --- | --- | --- |\n")
	for _, p := range m.ObservationPoints {
		w.WriteString("| " + fmtInt(p.AtMS) + " | `" + p.Kind + "` | " + p.Label)
		if p.Source != "" {
			w.WriteString("（`" + p.Source + "`）")
		}
		w.WriteString(" |\n")
	}
	w.WriteString("\n各记录自身的接听/译出时刻见 `manifest.json` 的 `event_timeline`。\n\n")

	w.WriteString("## 3. 复算结论对照表（包内干净档案 vs 整场查看）\n\n")
	w.WriteString("下表由与服务端相同的 `internal/replay` 引擎分别对**整场源档案**和**包内干净档案**在每个观察时点运行后比对生成；" +
		"`reports/full-at-<ms>.json` 是整场金标准，`reports/pack-at-<ms>.json` 是包内复算，二者结构完全相等（`verify.sh` 会再次独立校验）。\n\n")

	for _, p := range m.ObservationPoints {
		rep := b.golden[p.AtMS]
		w.WriteString(fmt.Sprintf("### 观察时点 %d ms — %s\n\n", p.AtMS, p.Label))
		w.WriteString("| 需求 | 目标语 | 状态 | 获选交接 | 总耗时 | 保留的候选裁决 / 断点 |\n")
		w.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, r := range rep.Results {
			selected := r.SelectedID
			if selected == "" {
				selected = "—"
			}
			elapsed := "—"
			if r.ElapsedMS != nil {
				elapsed = fmtInt(*r.ElapsedMS) + " ms"
			}
			faults := make([]string, 0)
			for _, c := range r.Candidates {
				if c.Fault != nil {
					related := c.Fault.RelatedID
					if related == "" {
						related = "—"
					}
					faults = append(faults, fmt.Sprintf("`%s`@%dms 裁决 `%s`（at_hop=`%s`，related=`%s`）",
						c.ID, c.VoicedMS, c.Fault.Code, c.Fault.AtHop, related))
				} else {
					faults = append(faults, fmt.Sprintf("`%s`@%dms 可核验", c.ID, c.VoicedMS))
				}
			}
			w.WriteString("| `" + r.Demand.ID + "` | `" + r.Demand.Target + "` | **" + statusZh(r.Status) +
				"** (`" + r.Status + "`) | `" + selected + "` | " + elapsed + " | " + strings.Join(faults, "<br>") + " |\n")
		}
		w.WriteString("\n")
	}

	w.WriteString("状态口径：`covered` 按时（最早完成的可核验候选胜出，同刻按交接编号排序）；`late` 译通但超过需求总时限；" +
		"`broken` 出现了目标语输出但所有候选链都有断点；`missing` 观察范围内没有该段目标语输出。" +
		"断点码含义见仓库 `internal/webui/pages/data/reading.js` 的中文对照（如 `heard_before_ready` 在上游可听前接听、" +
		"`different_original` 上游来自其他原讲段、`direction_not_covered` 译台未许可该方向、`upstream_unobserved` 上游缺失或尚未译出）。\n\n")

	w.WriteString("## 4. 如何独立打开与复算\n\n")
	w.WriteString("### 方式 A：包内一键校验（推荐，离线）\n\n")
	w.WriteString("```sh\n")
	w.WriteString("sh verify.sh\n")
	w.WriteString("```\n\n")
	w.WriteString("脚本调用 `bin/relaypack`（linux/amd64，由本仓 `cmd/relaypack` 编译，内含与服务端一致的 replay/evidence 代码），" +
		"依次校验 `checksums.txt`、`archive/clean-show.json` 能否通过严格导入、并在每个观察时点重放并与 `reports/full-*.json` 金标准逐字段比对。\n\n")
	w.WriteString("### 方式 B：导入另一份 LanguageRelay 干净档案（与整场查看同一服务）\n\n")
	w.WriteString("在 LanguageRelay 源码仓根目录启动一个**新的**数据目录：\n\n")
	w.WriteString("```sh\n")
	w.WriteString("go run ./cmd/languagerelay -addr 127.0.0.1:8090 -data ./var/pack-recheck\n")
	w.WriteString("```\n\n")
	w.WriteString("另开终端，把本包干净档案作为新场次导入并逐时点复算（把 `<PACK_DIR>` 换成本包目录）：\n\n")
	w.WriteString("```sh\n")
	w.WriteString("curl -fsS -H 'Content-Type: application/json' --data-binary @<PACK_DIR>/archive/clean-show.json \\\n")
	w.WriteString("  http://127.0.0.1:8090/shows\n")
	for _, p := range m.ObservationPoints {
		w.WriteString(fmt.Sprintf("curl -fsS 'http://127.0.0.1:8090/shows/%s/replay?segment=%s&at_ms=%d'\n",
			m.Source.ShowID, m.TargetSegment.ID, p.AtMS))
	}
	w.WriteString("```\n\n")
	w.WriteString("也可打开浏览器操作台 http://127.0.0.1:8090/ ，导入 `archive/clean-show.json` 发布后，" +
		"在开场段选择上述任一观察时点核对状态、获选链与时间轴；`evidence/full-<segment>-at-<ms>.csv` 是整场 `/evidence` 端点同口径下载的原始证据。\n\n")

	w.WriteString("## 5. 误引另一个原讲段的处理\n\n")
	if len(m.MisCitations) == 0 {
		w.WriteString("**本次导出的目标段 `" + m.TargetSegment.ID + "` 闭包内没有发现跨原讲段的 `parent_id` 误引**，" +
			"`mis-citations.json` 为空列表。包内仍内置了该情形的完整处理规则与回归测试：\n\n")
		w.WriteString("- 若目标段交接的父交接登记在**另一个原讲段**名下，回放会给出断点 `different_original`（“上游来自其他原讲段”）；\n")
		w.WriteString("- 导出器在 `mis-citations.json` 与 `manifest.json` 中保留误引事实：引用方交接、引用字段、被引父交接、被引段稳定编号、" +
			"产生的断点码与可观察时点；\n")
		w.WriteString("- 被引父交接记录随包保留（否则断点会变成 `upstream_unobserved`，结论就不一致了）；\n")
		w.WriteString("- 但**被误引段自身的讲者代号与原讲记录内容不进入包内任何文件**；`archive/clean-show.json` 仅写入一个 " +
			"`speaker=\"redacted\"、language=\"xx\"、at_ms=0` 的墓碑段（见 `manifest.json` 的 `redaction_tombstones`），" +
			"使档案仍能通过严格导入、且回放断点码与整场完全一致。导出时另有泄密守卫扫描，发现真实讲者或原段记录字节即中止导出。\n\n")
		w.WriteString("该规则由仓库 `internal/export/pack_test.go` 中的跨段误引用回归用例覆盖，" +
			"并可通过 `sh scripts/export-miscitation-demo.sh` 用合成误引档案端到端复现（生成 `exports/self-test-mis-citation/` 演示包）。\n\n")
	} else {
		w.WriteString("本包检出 **" + fmtInt(int64(len(m.MisCitations))) + " 处跨段误引**，台账见 `mis-citations.json`：\n\n")
		w.WriteString("| 引用方交接 | 字段 | 被引父交接 | 被引段编号 | 断点 | 可观察时点 |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, c := range m.MisCitations {
			w.WriteString("| `" + c.CitingHandoffID + "` | `" + c.CitingField + "` | `" + c.CitedHandoffID +
				"` | `" + c.CitedSegmentID + "` | `" + c.FaultCode + "` | " + formatInt64s(c.ObservableAtMS) + " |\n")
		}
		w.WriteString("\n按任务要求，误引事实（上表与断点）完整保留；被误引段的讲者与内容未随包附上，" +
			"`archive/clean-show.json` 中对应位置只有 `redacted/xx/0` 墓碑。`verify.sh` 会确认该断点在复算中原样重现。\n\n")
	}

	w.WriteString("## 6. 文件清单\n\n")
	w.WriteString("完整性校验：`sha256sum -c checksums.txt`（或直接运行 `sh verify.sh`）。\n\n")
	for _, a := range m.Artifacts {
		w.WriteString("- `" + a.Path + "` — " + a.Role + "\n")
	}
	return w.String()
}

func joinBackticks(xs []string) string {
	if len(xs) == 0 {
		return "（无）"
	}
	quoted := make([]string, 0, len(xs))
	for _, x := range xs {
		quoted = append(quoted, "`"+x+"`")
	}
	return strings.Join(quoted, ", ")
}

func fmtInt(v int64) string {
	return fmt.Sprintf("%d", v)
}
