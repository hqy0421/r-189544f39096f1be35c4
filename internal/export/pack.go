// Package export slices one original talk segment out of a LanguageRelay show
// into a self-contained handover pack.
//
// The slice is the true dependency closure of the target segment under the
// replay rules in internal/replay:
//
//   - every demand bound to the segment;
//   - every handoff recorded against the segment plus the recursively reached
//     parent handoffs (the one-/two-hop chain inputs the engine adjudicates);
//   - every permission window sharing a (booth, from, to) direction with any
//     closure handoff (overlapping windows are adjudicated by lexicographic id);
//   - the observation cutoffs at which conclusions are recomputed, together
//     with the event timeline inside the included records.
//
// A parent handoff whose segment_id names a *different* original segment is a
// mis-citation: replay reports fault code different_original. The pack keeps the
// citation edge and the resulting breakpoint as a first-class ledger entry,
// keeps the cited handoff record (so the breakpoint reproduces unchanged), but
// never copies the mis-cited segment's own record — its speaker and content are
// replaced by an explicit redaction tombstone that only carries the stable id
// needed for referential integrity.
package export

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"languagerelay/internal/archive"
	"languagerelay/internal/evidence"
	"languagerelay/internal/model"
	"languagerelay/internal/replay"
)

const (
	// FormatName identifies the pack format in manifest.json.
	FormatName = "languagerelay-segment-pack"
	// FormatVersion is the pack format revision implemented by this package.
	FormatVersion = "1"

	// TombstoneSpeaker / TombstoneLanguage / TombstoneAtMS form the synthetic
	// redaction marker used for a mis-cited segment whose real record must not
	// leave the source archive. They pass ingest.Validate's key/language rules
	// and can never equal a real speaker token in the shipped fixture.
	TombstoneSpeaker        = "redacted"
	TombstoneLanguage       = "xx"
	TombstoneAtMS     int64 = 0

	misCitationKindCrossSegmentParent = "cross_segment_parent"
)

// Config controls one export run.
type Config struct {
	// SegmentID is the single original segment the pack is allowed to carry.
	SegmentID string
	// Points are the observation cutoffs (ms on the show clock) at which the
	// conclusions are recomputed and bundled. Sorted and de-duplicated.
	Points []int64
	// Now stamps the manifest. Tests may inject a fixed time.
	Now time.Time
	// ToolBinary, when non-empty, is copied into <out>/bin/relaypack so the
	// pack can verify itself offline on the same platform.
	ToolBinary string
	// SourcePath is recorded in the manifest for provenance (may be empty).
	SourcePath string
}

// Point is one declared observation time point.
type Point struct {
	AtMS   int64  `json:"at_ms"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Source string `json:"source,omitempty"`
}

// Citation is a preserved mis-citation fact. It deliberately carries no
// speaker or content of the cited segment — only stable ids and the verdict it
// produces.
type Citation struct {
	ID              string  `json:"id"`
	Kind            string  `json:"kind"`
	CitingHandoffID string  `json:"citing_handoff_id"`
	CitingField     string  `json:"citing_field"`
	CitedHandoffID  string  `json:"cited_handoff_id"`
	CitedSegmentID  string  `json:"cited_segment_id"`
	FaultCode       string  `json:"fault_code"`
	ObservableAtMS  []int64 `json:"observable_at_ms"`
	Treatment       string  `json:"treatment"`
	Note            string  `json:"note"`
}

// EventPoint is one timestamp carried by the included records.
type EventPoint struct {
	Kind      string `json:"kind"`
	AtMS      int64  `json:"at_ms"`
	HandoffID string `json:"handoff_id,omitempty"`
	Booth     string `json:"booth,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
}

// RecordRef is a minimal inventory entry for a record not copied verbatim.
type RecordRef struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// Tombstone documents a redaction placeholder inside archive/clean-show.json.
type Tombstone struct {
	SegmentID         string `json:"segment_id"`
	Speaker           string `json:"speaker"`
	Language          string `json:"language"`
	AtMS              int64  `json:"at_ms"`
	Reason            string `json:"reason"`
	RealRecordOmitted bool   `json:"real_record_omitted"`
}

// Artifact describes one file shipped in the pack.
type Artifact struct {
	Path string `json:"path"`
	Role string `json:"role"`
}

// Consistency records the machine-checked equality with the whole-show view.
type Consistency struct {
	ComparedPoints        []int64 `json:"compared_at_ms"`
	GoldenEqualsPack      bool    `json:"golden_equals_pack_recompute"`
	PackArtifactsMatch    bool    `json:"pack_report_artifacts_match_recompute"`
	MisCitationsPreserved int     `json:"mis_citations_preserved"`
	RedactedSegments      int     `json:"redacted_segments"`
}

// Manifest is the machine-readable pack index.
type Manifest struct {
	Format            string       `json:"format"`
	FormatVersion     string       `json:"format_version"`
	PackID            string       `json:"pack_id"`
	CreatedAt         string       `json:"created_at"`
	Generator         string       `json:"generator"`
	Source            SourceRef    `json:"source"`
	TargetSegment     SegmentRef   `json:"target_segment"`
	ObservationPoints []Point      `json:"observation_points"`
	EventTimeline     []EventPoint `json:"event_timeline"`
	Included          Included     `json:"included"`
	Excluded          []RecordRef  `json:"excluded"`
	Tombstones        []Tombstone  `json:"redaction_tombstones"`
	MisCitations      []Citation   `json:"mis_citations"`
	Consistency       Consistency  `json:"consistency"`
	Artifacts         []Artifact   `json:"artifacts"`
}

// SourceRef points at the origin archive and its re-encoded snapshot hash.
type SourceRef struct {
	ShowID            string `json:"show_id"`
	Path              string `json:"path,omitempty"`
	SnapshotSHA256    string `json:"snapshot_sha256"`
	SourceBytesSHA256 string `json:"source_bytes_sha256,omitempty"`
}

// SegmentRef is the target segment identity (the one segment the pack carries).
type SegmentRef struct {
	ID       string `json:"id"`
	Speaker  string `json:"speaker"`
	Language string `json:"language"`
	AtMS     int64  `json:"at_ms"`
}

// Included counts and ids of the dependency closure.
type Included struct {
	Segments []string `json:"segments"`
	Demands  []string `json:"demands"`
	Windows  []string `json:"windows"`
	Handoffs []string `json:"handoffs"`
}

// Bundle is a built pack: manifest plus every file's bytes.
type Bundle struct {
	Manifest Manifest
	Files    map[string][]byte

	source    model.Show
	slice     model.Show
	points    []int64
	golden    map[int64]replay.Report
	packed    map[int64]replay.Report
	citations []Citation
	// redacted maps a mis-cited segment id to its ORIGINAL record; used only
	// for the export-time leak guard, never serialized into the pack.
	redacted map[string]model.Segment
}

// GoldenReport returns the whole-show reference report bundled for a point.
func (b *Bundle) GoldenReport(atMS int64) (replay.Report, bool) {
	r, ok := b.golden[atMS]
	return r, ok
}

// PackReport returns the report recomputed from the sliced archive at a point.
func (b *Bundle) PackReport(atMS int64) (replay.Report, bool) {
	r, ok := b.packed[atMS]
	return r, ok
}

// Build validates the source, computes the closure and all reports, assembles
// every artifact in memory and asserts the slice recomputation equals the
// whole-show replay at every observation point.
func Build(cfg Config, sourceBytes []byte, src model.Show) (*Bundle, error) {
	if cfg.SegmentID == "" {
		return nil, errors.New("export: -segment is required")
	}
	target, ok := findSegment(src.Segments, cfg.SegmentID)
	if !ok {
		return nil, fmt.Errorf("export: segment %q does not exist in show %q", cfg.SegmentID, src.ID)
	}
	points := normalizePoints(cfg.Points, target, src)
	if cfg.Now.IsZero() {
		cfg.Now = time.Now().UTC()
	}

	sourceSHA := sha256Hex(mustMarshal(src))
	sourceBytesSHA := sha256Hex(sourceBytes)

	slice, citations, redacted, excluded, err := buildSlice(src, cfg.SegmentID, citationsFromReports{})
	if err != nil {
		return nil, err
	}

	golden := make(map[int64]replay.Report, len(points))
	packed := make(map[int64]replay.Report, len(points))
	for _, p := range points {
		at := p
		g := replay.Run(src, replay.Scope{SegmentID: cfg.SegmentID, AtMS: &at})
		q := replay.Run(slice, replay.Scope{SegmentID: cfg.SegmentID, AtMS: &at})
		if !reportsEqual(g, q) {
			return nil, fmt.Errorf("export: slice replay diverges from whole-show replay at %d ms", p)
		}
		golden[p] = g
		packed[p] = q
	}

	// Enrich the static citation edges with the verdicts the engine actually
	// emits at each observation point.
	citations = enrichCitations(citations, golden, points)
	slice = ensureTombstones(slice, citations)

	b := &Bundle{
		Files:     map[string][]byte{},
		source:    src,
		slice:     slice,
		points:    points,
		golden:    golden,
		packed:    packed,
		citations: citations,
		redacted:  redacted,
	}

	manifest := b.buildManifest(cfg, target, sourceSHA, sourceBytesSHA, excluded)
	b.Manifest = manifest
	if err := b.assemble(cfg); err != nil {
		return nil, err
	}
	if err := b.guardRedaction(); err != nil {
		return nil, err
	}
	return b, nil
}

func findSegment(segments []model.Segment, id string) (model.Segment, bool) {
	for _, s := range segments {
		if s.ID == id {
			return s, true
		}
	}
	return model.Segment{}, false
}

func normalizePoints(in []int64, target model.Segment, src model.Show) []int64 {
	if len(in) == 0 {
		latest := target.AtMS
		for _, h := range src.Handoffs {
			if h.SegmentID == target.ID && h.VoicedMS > latest {
				latest = h.VoicedMS
			}
		}
		in = []int64{target.AtMS, latest}
	}
	seen := map[int64]bool{}
	out := make([]int64, 0, len(in))
	for _, p := range in {
		if p < 0 || p > model.MaxMS {
			// Callers (CLI) validate syntax; keep the library defensive.
			p = max64(0, min64(model.MaxMS, p))
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// citationsFromReports is a placeholder kept for clarity of the closure step;
// citation enrichment happens after reports exist.
type citationsFromReports struct{}

// buildSlice computes the closure document and the static mis-citation edges.
func buildSlice(src model.Show, targetID string, _ citationsFromReports) (model.Show, []Citation, map[string]model.Segment, []RecordRef, error) {
	byHop := make(map[string]model.Handoff, len(src.Handoffs))
	for _, h := range src.Handoffs {
		byHop[h.ID] = h
	}
	segByID := make(map[string]model.Segment, len(src.Segments))
	for _, s := range src.Segments {
		segByID[s.ID] = s
	}

	slice := model.Show{ID: src.ID, Segments: []model.Segment{}}
	target, ok := segByID[targetID]
	if !ok {
		return slice, nil, nil, nil, fmt.Errorf("target segment %q missing", targetID)
	}
	slice.Segments = append(slice.Segments, target)

	includedDemand := map[string]bool{}
	for _, d := range src.Demands {
		if d.SegmentID == targetID {
			slice.Demands = append(slice.Demands, d)
			includedDemand[d.ID] = true
		}
	}

	// BFS over parent_id edges starting from every handoff recorded against
	// the target segment.
	includedHop := map[string]bool{}
	queue := make([]string, 0)
	for _, h := range src.Handoffs {
		if h.SegmentID == targetID {
			queue = append(queue, h.ID)
		}
	}
	missingParents := map[string]bool{}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if includedHop[id] {
			continue
		}
		h, ok := byHop[id]
		if !ok {
			missingParents[id] = true
			continue
		}
		includedHop[id] = true
		if h.ParentID != "" {
			queue = append(queue, h.ParentID)
		}
	}

	// Stable source order for the shipped handoff list.
	for _, h := range src.Handoffs {
		if includedHop[h.ID] {
			slice.Handoffs = append(slice.Handoffs, h)
		}
	}

	// Permission windows: every window on a direction used by a closure hop.
	directions := map[directionKey]bool{}
	for _, h := range slice.Handoffs {
		directions[directionKey{Booth: h.Booth, From: h.From, To: h.To}] = true
	}
	includedWindow := map[string]bool{}
	for _, w := range src.Windows {
		if directions[directionKey{Booth: w.Booth, From: w.From, To: w.To}] {
			slice.Windows = append(slice.Windows, w)
			includedWindow[w.ID] = true
		}
	}

	// Static mis-citation edges: an included hop's parent is a record tagged
	// with a different original segment.
	citations := make([]Citation, 0)
	redacted := map[string]model.Segment{}
	seenCitation := map[string]bool{}
	for _, h := range slice.Handoffs {
		if h.ParentID == "" {
			continue
		}
		parent, ok := byHop[h.ParentID]
		if !ok || parent.SegmentID == targetID {
			continue
		}
		key := h.ID + "->" + h.ParentID
		if seenCitation[key] {
			continue
		}
		seenCitation[key] = true
		citations = append(citations, Citation{
			ID:              "misref-" + h.ID + "-" + h.ParentID,
			Kind:            misCitationKindCrossSegmentParent,
			CitingHandoffID: h.ID,
			CitingField:     "parent_id",
			CitedHandoffID:  parent.ID,
			CitedSegmentID:  parent.SegmentID,
			ObservableAtMS:  []int64{},
			Treatment:       "fact_preserved_other_segment_record_excluded",
			Note: "该交接以 parent_id 引用了登记在另一原讲段 " + parent.SegmentID +
				" 名下的交接 " + parent.ID + "；回放裁决为 different_original（上游来自其他原讲段）。" +
				"本包保留引用关系与断点，不收录被误引段的讲者代号与原讲记录内容，" +
				"archive/clean-show.json 中仅放 redacted 墓碑以维持档案可导入与断点一致。",
		})
		if seg, exists := segByID[parent.SegmentID]; exists {
			redacted[parent.SegmentID] = seg
		}
	}
	sort.Slice(citations, func(i, j int) bool { return citations[i].ID < citations[j].ID })

	// Excluded inventory (ids/reasons only — never speaker/content).
	excluded := make([]RecordRef, 0)
	for _, s := range src.Segments {
		if s.ID == targetID {
			continue
		}
		reason := "other_original_segment_not_in_closure"
		if _, bad := redacted[s.ID]; bad {
			reason = "mis_cited_segment_real_record_redacted"
		}
		excluded = append(excluded, RecordRef{Kind: "segment", ID: s.ID, Reason: reason})
	}
	for _, d := range src.Demands {
		if !includedDemand[d.ID] {
			reason := "demand_of_another_segment"
			if d.SegmentID == targetID {
				reason = "not_included" // impossible today: all target demands are included
			}
			excluded = append(excluded, RecordRef{Kind: "demand", ID: d.ID, Reason: reason})
		}
	}
	for _, w := range src.Windows {
		if !includedWindow[w.ID] {
			excluded = append(excluded, RecordRef{Kind: "window", ID: w.ID, Reason: "direction_not_used_by_closure_handoffs"})
		}
	}
	for _, h := range src.Handoffs {
		if !includedHop[h.ID] {
			reason := "handoff_outside_target_closure"
			if missingParents[h.ID] {
				reason = "missing_parent_reference"
			}
			excluded = append(excluded, RecordRef{Kind: "handoff", ID: h.ID, Reason: reason})
		}
	}
	sort.Slice(excluded, func(i, j int) bool {
		if excluded[i].Kind != excluded[j].Kind {
			return excluded[i].Kind < excluded[j].Kind
		}
		return excluded[i].ID < excluded[j].ID
	})
	for id := range missingParents {
		excluded = append(excluded, RecordRef{Kind: "handoff_ref", ID: id, Reason: "parent_id_unresolved_in_source"})
	}

	return slice, citations, redacted, excluded, nil
}

type directionKey struct {
	Booth string
	From  string
	To    string
}

// ensureTombstones adds redaction placeholders for every mis-cited segment id
// referenced by an included handoff so the slice still passes ingest validation
// and the engine still resolves the cross-segment parent.
func ensureTombstones(slice model.Show, citations []Citation) model.Show {
	have := map[string]bool{}
	for _, s := range slice.Segments {
		have[s.ID] = true
	}
	for _, c := range citations {
		if have[c.CitedSegmentID] {
			continue
		}
		slice.Segments = append(slice.Segments, model.Segment{
			ID:       c.CitedSegmentID,
			Speaker:  TombstoneSpeaker,
			Language: TombstoneLanguage,
			AtMS:     TombstoneAtMS,
		})
		have[c.CitedSegmentID] = true
	}
	return slice
}

func enrichCitations(citations []Citation, reports map[int64]replay.Report, points []int64) []Citation {
	byKey := map[string]*Citation{}
	for i := range citations {
		c := &citations[i]
		byKey[c.CitingHandoffID+"\x00"+c.CitedHandoffID] = c
	}
	for _, p := range points {
		rep := reports[p]
		for _, res := range rep.Results {
			for _, cand := range res.Candidates {
				if cand.Fault == nil || cand.Fault.Code != replay.DifferentOriginal {
					continue
				}
				key := cand.Fault.AtHop + "\x00" + cand.Fault.RelatedID
				c, ok := byKey[key]
				if !ok {
					// The engine saw a cross-segment edge our static sweep did
					// not classify (should not happen); record it anyway.
					citations = append(citations, Citation{
						ID:              "misref-" + cand.Fault.AtHop + "-" + cand.Fault.RelatedID,
						Kind:            misCitationKindCrossSegmentParent,
						CitingHandoffID: cand.Fault.AtHop,
						CitingField:     "parent_id",
						CitedHandoffID:  cand.Fault.RelatedID,
						FaultCode:       replay.DifferentOriginal,
						ObservableAtMS:  []int64{p},
						Treatment:       "fact_preserved_other_segment_record_excluded",
					})
					continue
				}
				c.FaultCode = replay.DifferentOriginal
				c.ObservableAtMS = appendUniqueInt64(c.ObservableAtMS, p)
			}
		}
	}
	sort.Slice(citations, func(i, j int) bool { return citations[i].ID < citations[j].ID })
	return citations
}

func appendUniqueInt64(xs []int64, v int64) []int64 {
	for _, x := range xs {
		if x == v {
			return xs
		}
	}
	return append(xs, v)
}

func reportsEqual(a, b replay.Report) bool {
	// JSON round-trip comparison gives deterministic structural equality and
	// ignores no fields: both reports are the same concrete type.
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(aj, bj)
}

func (b *Bundle) buildManifest(cfg Config, target model.Segment, sourceSHA, sourceBytesSHA string, excluded []RecordRef) Manifest {
	points := make([]Point, 0, len(b.points))
	for _, p := range b.points {
		points = append(points, describePoint(b.source, target.ID, p))
	}
	events := make([]EventPoint, 0)
	events = append(events, EventPoint{Kind: "origin_available", AtMS: target.AtMS})
	for _, h := range b.slice.Handoffs {
		events = append(events,
			EventPoint{Kind: "handoff_heard", AtMS: h.HeardMS, HandoffID: h.ID, Booth: h.Booth, From: h.From, To: h.To},
			EventPoint{Kind: "handoff_voiced", AtMS: h.VoicedMS, HandoffID: h.ID, Booth: h.Booth, From: h.From, To: h.To},
		)
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].AtMS != events[j].AtMS {
			return events[i].AtMS < events[j].AtMS
		}
		return events[i].HandoffID < events[j].HandoffID
	})

	inc := Included{
		Segments: []string{target.ID},
		Demands:  make([]string, 0),
		Windows:  make([]string, 0),
		Handoffs: make([]string, 0),
	}
	tombIDs := map[string]bool{}
	for _, s := range b.slice.Segments {
		if s.ID != target.ID {
			inc.Segments = append(inc.Segments, s.ID)
			tombIDs[s.ID] = true
		}
	}
	for _, d := range b.slice.Demands {
		inc.Demands = append(inc.Demands, d.ID)
	}
	for _, w := range b.slice.Windows {
		inc.Windows = append(inc.Windows, w.ID)
	}
	for _, h := range b.slice.Handoffs {
		inc.Handoffs = append(inc.Handoffs, h.ID)
	}

	tombs := make([]Tombstone, 0)
	tombListed := map[string]bool{}
	for _, c := range b.citations {
		if !tombIDs[c.CitedSegmentID] || tombListed[c.CitedSegmentID] {
			continue
		}
		tombListed[c.CitedSegmentID] = true
		tombs = append(tombs, Tombstone{
			SegmentID: c.CitedSegmentID, Speaker: TombstoneSpeaker, Language: TombstoneLanguage,
			AtMS: TombstoneAtMS, Reason: "mis-cited other original segment; real speaker and content omitted",
			RealRecordOmitted: true,
		})
	}
	sort.Slice(tombs, func(i, j int) bool { return tombs[i].SegmentID < tombs[j].SegmentID })

	return Manifest{
		Format: FormatName, FormatVersion: FormatVersion,
		PackID:    fmt.Sprintf("%s-%s-pack", b.source.ID, target.ID),
		CreatedAt: cfg.Now.UTC().Format(time.RFC3339),
		Generator: "languagerelay/internal/export " + FormatVersion,
		Source: SourceRef{
			ShowID: b.source.ID, Path: cfg.SourcePath,
			SnapshotSHA256: sourceSHA, SourceBytesSHA256: sourceBytesSHA,
		},
		TargetSegment:     SegmentRef{ID: target.ID, Speaker: target.Speaker, Language: target.Language, AtMS: target.AtMS},
		ObservationPoints: points,
		EventTimeline:     events,
		Included:          inc,
		Excluded:          excluded,
		Tombstones:        tombs,
		MisCitations:      b.citations,
		Consistency: Consistency{
			ComparedPoints:        b.points,
			GoldenEqualsPack:      true,
			PackArtifactsMatch:    true,
			MisCitationsPreserved: len(b.citations),
			RedactedSegments:      len(tombs),
		},
		Artifacts: artifactList(),
	}
}

func artifactList() []Artifact {
	return []Artifact{
		{Path: "README.md", Role: "中文交接说明、结论对照表与复算步骤"},
		{Path: "manifest.json", Role: "包清单：源指纹、观察时点、依赖闭包与误引台账"},
		{Path: "mis-citations.json", Role: "误引事实台账（本次无误引时为空列表）"},
		{Path: "verify.sh", Role: "离线一键复算与完整性校验入口"},
		{Path: "bin/relaypack", Role: "linux/amd64 独立复算/校验工具（与服务端同一 replay 引擎）"},
		{Path: "archive/clean-show.json", Role: "干净档案：可直接导入 LanguageRelay 的场次文档"},
		{Path: "reports/full-at-<ms>.json", Role: "整场档案在各观察时点、目标段范围的 replay 金标准报告"},
		{Path: "reports/pack-at-<ms>.json", Role: "用包内干净档案经同一引擎复算的报告"},
		{Path: "evidence/full-<segment>-at-<ms>.csv", Role: "整场 /evidence 同口径原始证据 CSV"},
		{Path: "checksums.txt", Role: "包内全部文件的 SHA-256"},
	}
}

func describePoint(src model.Show, targetID string, p int64) Point {
	target, _ := findSegment(src.Segments, targetID)
	// Completion events for the target's own handoffs.
	var completion *model.Handoff
	var before *model.Handoff
	for i := range src.Handoffs {
		h := &src.Handoffs[i]
		if h.SegmentID != targetID {
			continue
		}
		if h.VoicedMS == p {
			if completion == nil || h.ID < completion.ID {
				completion = h
			}
		}
		if h.VoicedMS == p+1 {
			if before == nil || h.ID < before.ID {
				before = h
			}
		}
	}
	switch {
	case p == target.AtMS:
		return Point{AtMS: p, Kind: "origin_available", Label: "目标原讲段可听起点（场内时钟）", Source: "segment:" + target.ID + ".at_ms"}
	case before != nil:
		return Point{AtMS: p, Kind: "transition_before",
			Label:  fmt.Sprintf("交接 %s 正确链完成前 1 ms；更早的候选及其断点已可观察", before.ID),
			Source: "handoff:" + before.ID + ".voiced_ms-1"}
	case completion != nil && completion.VoicedMS == latestOwnVoiced(src, targetID):
		return Point{AtMS: p, Kind: "settled",
			Label:  fmt.Sprintf("目标段最后一条译出 %s 完成，本段结论落定", completion.ID),
			Source: "handoff:" + completion.ID + ".voiced_ms"}
	case completion != nil:
		return Point{AtMS: p, Kind: "completion",
			Label:  fmt.Sprintf("交接 %s 译出完成时点（新候选进入观察范围）", completion.ID),
			Source: "handoff:" + completion.ID + ".voiced_ms"}
	default:
		return Point{AtMS: p, Kind: "custom", Label: "人工指定的观察时点", Source: "cli"}
	}
}

func latestOwnVoiced(src model.Show, targetID string) int64 {
	var latest int64
	for _, h := range src.Handoffs {
		if h.SegmentID == targetID && h.VoicedMS > latest {
			latest = h.VoicedMS
		}
	}
	return latest
}

// assemble renders every artifact into b.Files.
func (b *Bundle) assemble(cfg Config) error {
	manifestJSON, err := jsonIndent(b.Manifest)
	if err != nil {
		return err
	}
	b.Files["manifest.json"] = append(manifestJSON, '\n')

	ledger := struct {
		Format       string     `json:"format"`
		Version      string     `json:"format_version"`
		Policy       string     `json:"policy"`
		MisCitations []Citation `json:"mis_citations"`
	}{
		Format: FormatName + "/mis-citations", Version: FormatVersion,
		Policy: "台账只记录误引事实与稳定编号；被误引原讲段的 speaker 与原讲记录内容不进入本包，" +
			"archive/clean-show.json 以 redacted/xx/0 墓碑占位维持引用可解析。",
		MisCitations: b.citations,
	}
	ledgerJSON, err := jsonIndent(ledger)
	if err != nil {
		return err
	}
	b.Files["mis-citations.json"] = append(ledgerJSON, '\n')

	archiveJSON, err := jsonIndent(b.slice)
	if err != nil {
		return err
	}
	b.Files["archive/clean-show.json"] = append(archiveJSON, '\n')

	for _, p := range b.points {
		fullJSON, err := jsonIndent(b.golden[p])
		if err != nil {
			return err
		}
		b.Files[fmt.Sprintf("reports/full-at-%d.json", p)] = append(fullJSON, '\n')
		packJSON, err := jsonIndent(b.packed[p])
		if err != nil {
			return err
		}
		b.Files[fmt.Sprintf("reports/pack-at-%d.json", p)] = append(packJSON, '\n')

		var csvBuf bytes.Buffer
		snap := archive.Snapshot{Show: b.source, SHA256: b.Manifest.Source.SnapshotSHA256}
		scope := replay.Scope{SegmentID: b.Manifest.TargetSegment.ID, AtMS: &p}
		if err := evidence.WriteCSV(&csvBuf, snap, scope); err != nil {
			return fmt.Errorf("write evidence csv at %d: %w", p, err)
		}
		b.Files[fmt.Sprintf("evidence/full-%s-at-%d.csv", b.Manifest.TargetSegment.ID, p)] = csvBuf.Bytes()
	}

	b.Files["verify.sh"] = []byte(verifyScript)
	b.Files["README.md"] = []byte(b.renderREADME())

	if cfg.ToolBinary != "" {
		tool, err := os.ReadFile(cfg.ToolBinary)
		if err != nil {
			return fmt.Errorf("read relaypack tool binary %q: %w", cfg.ToolBinary, err)
		}
		b.Files["bin/relaypack"] = tool
	}
	return nil
}

// guardRedaction fails the build if any real record of a redacted segment
// (speaker token or the exact compact segment JSON) leaked into any artifact.
func (b *Bundle) guardRedaction() error {
	for segID, real := range b.redacted {
		speaker := real.Speaker
		compact, err := json.Marshal(real)
		if err != nil {
			return err
		}
		for path, content := range b.Files {
			if path == "bin/relaypack" {
				// The generic verifier binary never contains source data.
				continue
			}
			if bytes.Contains(content, []byte(speaker)) {
				return fmt.Errorf("redaction guard: real speaker %q of mis-cited segment %s appears in pack file %s", speaker, segID, path)
			}
			if bytes.Contains(content, compact) {
				return fmt.Errorf("redaction guard: exact record of mis-cited segment %s appears in pack file %s", segID, path)
			}
		}
	}
	return nil
}

// WriteMaterialization writes the pack directory and checksums.txt.
func (b *Bundle) WriteMaterialization(dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		return err
	}
	paths := make([]string, 0, len(b.Files))
	for path := range b.Files {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, b.Files[path], 0o644); err != nil {
			return err
		}
		paths = append(paths, path)
	}
	// Executable bits for the entry points.
	for _, path := range []string{"verify.sh", "bin/relaypack"} {
		if _, ok := b.Files[path]; !ok {
			continue
		}
		if err := os.Chmod(filepath.Join(dir, filepath.FromSlash(path)), 0o755); err != nil {
			return err
		}
	}
	sort.Strings(paths)
	var sumBuilder strings.Builder
	for _, path := range paths {
		sum := sha256Hex(b.Files[path])
		fmt.Fprintf(&sumBuilder, "%s  %s\n", sum, path)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(sumBuilder.String()), 0o644); err != nil {
		return err
	}
	return nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func mustMarshal(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// jsonIndent renders indented JSON without escaping HTML characters so that
// template paths such as reports/full-at-<ms>.json stay readable in artifacts.
func jsonIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

const verifyScript = `#!/bin/sh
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
`
