package export_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"languagerelay/internal/export"
	"languagerelay/internal/ingest"
	"languagerelay/internal/model"
	"languagerelay/internal/replay"
)

func loadForum(t *testing.T) ([]byte, model.Show) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "forum.json"))
	if err != nil {
		t.Fatal(err)
	}
	show, err := ingest.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return raw, show
}

func fixedNow() time.Time {
	return time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
}

// TestIntroPackClosureAgainstFixture builds the pack for the canonical intro
// segment and checks the dependency closure, the verdict matrix at the
// documented observation points, and on-disk verification.
func TestIntroPackClosureAgainstFixture(t *testing.T) {
	raw, show := loadForum(t)
	cfg := export.Config{
		SegmentID:  "intro",
		Points:     []int64{1000, 1799, 1800, 1950},
		Now:        fixedNow(),
		SourcePath: "fixtures/forum.json",
	}
	bundle, err := export.Build(cfg, raw, show)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	m := bundle.Manifest

	if m.Source.ShowID != "harbor-forum" {
		t.Fatalf("show id = %q", m.Source.ShowID)
	}
	if m.Source.SnapshotSHA256 == "" || len(m.Source.SnapshotSHA256) != 64 {
		t.Fatalf("bad source fingerprint %q", m.Source.SnapshotSHA256)
	}
	if m.TargetSegment.ID != "intro" || m.TargetSegment.Speaker != "facilitator" ||
		m.TargetSegment.Language != "es" || m.TargetSegment.AtMS != 1000 {
		t.Fatalf("bad target ref: %+v", m.TargetSegment)
	}

	wantDemands := map[string]bool{"intro-de": true, "intro-it": true, "intro-fr": true}
	if len(m.Included.Demands) != 3 {
		t.Fatalf("included demands %v", m.Included.Demands)
	}
	for _, id := range m.Included.Demands {
		if !wantDemands[id] {
			t.Errorf("unexpected demand %q", id)
		}
	}
	wantHandoffs := map[string]bool{
		"intro-pivot": true, "intro-relay-de": true, "intro-early-de": true,
		"intro-relay-it": true, "intro-direct-fr": true,
	}
	if len(m.Included.Handoffs) != len(wantHandoffs) {
		t.Fatalf("included handoffs %v", m.Included.Handoffs)
	}
	for _, id := range m.Included.Handoffs {
		if !wantHandoffs[id] {
			t.Errorf("unexpected handoff %q", id)
		}
	}
	// Every window on a used direction is pulled in, including the overlapping
	// lex-adjudicated w-es-en-bis distractor.
	wantWindows := map[string]bool{
		"w-es-en": true, "w-en-de": true, "w-en-it": true, "w-es-fr": true, "w-es-en-bis": true,
	}
	if len(m.Included.Windows) != len(wantWindows) {
		t.Fatalf("included windows %v", m.Included.Windows)
	}
	for _, id := range m.Included.Windows {
		if !wantWindows[id] {
			t.Errorf("unexpected window %q", id)
		}
	}
	if len(m.MisCitations) != 0 {
		t.Fatalf("the shipped intro data has no cross-segment mis-citation, got %+v", m.MisCitations)
	}
	if len(m.Tombstones) != 0 {
		t.Fatalf("no tombstones expected for intro pack, got %+v", m.Tombstones)
	}
	if len(m.ObservationPoints) != 4 {
		t.Fatalf("points = %+v", m.ObservationPoints)
	}

	// Verdict matrix pinning the documented conclusions.
	checks := map[int64]map[string]string{
		1000: {"intro-de": replay.Missing, "intro-fr": replay.Missing, "intro-it": replay.Missing},
		1799: {"intro-de": replay.Broken, "intro-fr": replay.Covered, "intro-it": replay.Missing},
		1800: {"intro-de": replay.Covered, "intro-fr": replay.Covered, "intro-it": replay.Missing},
		1950: {"intro-de": replay.Covered, "intro-fr": replay.Covered, "intro-it": replay.Late},
	}
	for at, want := range checks {
		rep, ok := bundle.GoldenReport(at)
		if !ok {
			t.Fatalf("no golden report at %d", at)
		}
		if rep.AsOfMS != at || rep.SegmentID != "intro" {
			t.Fatalf("report scope wrong at %d: %+v", at, rep)
		}
		got := map[string]string{}
		var selectedDE string
		for _, r := range rep.Results {
			got[r.Demand.ID] = r.Status
			if r.Demand.ID == "intro-de" {
				selectedDE = r.SelectedID
			}
		}
		for demand, status := range want {
			if got[demand] != status {
				t.Errorf("at %d %s: status=%s want %s (all=%v)", at, demand, got[demand], status, got)
			}
		}
		if at == 1800 && selectedDE != "intro-relay-de" {
			t.Errorf("at 1800 intro-de selected=%q want intro-relay-de", selectedDE)
		}
		if at == 1799 {
			de := rep.Results[0]
			if de.Demand.ID != "intro-de" || len(de.Candidates) != 1 ||
				de.Candidates[0].Fault == nil || de.Candidates[0].Fault.Code != replay.FaultHeardBeforeReady {
				t.Fatalf("1799 German breakpoint not preserved: %+v", de)
			}
		}
		if at == 1950 {
			var it *replay.Result
			for i := range rep.Results {
				if rep.Results[i].Demand.ID == "intro-it" {
					it = &rep.Results[i]
				}
			}
			if it == nil || it.SelectedID != "intro-relay-it" || it.ElapsedMS == nil || *it.ElapsedMS != 950 {
				t.Fatalf("1950 Italian late chain wrong: %+v", it)
			}
		}
	}

	// Materialize and independently verify from disk.
	dir := t.TempDir()
	if err := bundle.WriteMaterialization(dir); err != nil {
		t.Fatal(err)
	}
	report, err := export.VerifyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK() {
		t.Fatalf("VerifyDir failed: %v", report.Errors)
	}
	if !report.ChecksumsOK || !report.ArchiveValid {
		t.Fatalf("checksums=%v archive=%v errors=%v", report.ChecksumsOK, report.ArchiveValid, report.Errors)
	}

	// The clean archive must be accepted by the strict importer.
	archiveBytes, err := os.ReadFile(filepath.Join(dir, "archive", "clean-show.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.Decode(bytes.NewReader(archiveBytes)); err != nil {
		t.Fatalf("pack archive not importable: %v", err)
	}

	// Ordinary excluded segments' full records (speaker+content) must not be
	// attached anywhere in the pack. The question speaker is unique; the
	// closing segment record is checked by its exact compact JSON.
	questionSpeaker := "visitor"
	closingRecord, _ := json.Marshal(model.Segment{ID: "closing", Speaker: "facilitator", Language: "es", AtMS: 9000})
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(path, "relaypack") && filepath.Base(filepath.Dir(path)) == "bin" {
			return nil // generic binary, no source data
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(questionSpeaker)) {
			t.Errorf("pack file %s contains excluded question speaker %q", rel(dir, path), questionSpeaker)
		}
		if bytes.Contains(data, closingRecord) {
			t.Errorf("pack file %s contains exact excluded closing segment record", rel(dir, path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestMisCitationPreservedButOtherSegmentRedacted builds a show where the
// target segment's German relay cites a parent handoff registered to another
// original segment. The pack must keep the different_original breakpoint and
// the citation ledger, reproduce the verdict from the redacted archive, pass
// strict import, and never contain the mis-cited segment's speaker/record.
func TestMisCitationPreservedButOtherSegmentRedacted(t *testing.T) {
	show := model.Show{
		ID: "miscite-demo",
		Segments: []model.Segment{
			{ID: "main", Speaker: "chief-anchor", Language: "es", AtMS: 1000},
			{ID: "ghost", Speaker: "ghost-speaker-9", Language: "ru", AtMS: 4000},
		},
		Demands: []model.Demand{
			{ID: "main-de", SegmentID: "main", Target: "de", BudgetMS: 2000},
		},
		Windows: []model.Window{
			{ID: "w-mesa-es-en", Booth: "mesa", From: "es", To: "en", StartMS: 0, EndMS: 20000},
			{ID: "w-bruecke-en-de", Booth: "bruecke", From: "en", To: "de", StartMS: 0, EndMS: 20000},
		},
		Handoffs: []model.Handoff{
			{ID: "main-pivot", SegmentID: "main", Booth: "mesa", From: "es", To: "en", HeardMS: 1100, VoicedMS: 1400},
			// The mis-citation: this relay's parent is a handoff tagged with
			// the OTHER original segment "ghost".
			{ID: "main-relay-de", SegmentID: "main", ParentID: "ghost-pivot", Booth: "bruecke", From: "en", To: "de", HeardMS: 1500, VoicedMS: 1800},
			{ID: "ghost-pivot", SegmentID: "ghost", Booth: "mesa", From: "es", To: "en", HeardMS: 1100, VoicedMS: 1400},
		},
	}
	raw, err := json.Marshal(show)
	if err != nil {
		t.Fatal(err)
	}
	cfg := export.Config{SegmentID: "main", Points: []int64{1800}, Now: fixedNow()}
	bundle, err := export.Build(cfg, raw, show)
	if err != nil {
		t.Fatalf("Build with mis-citation: %v", err)
	}
	if len(bundle.Manifest.MisCitations) != 1 {
		t.Fatalf("expected 1 citation, got %+v", bundle.Manifest.MisCitations)
	}
	c := bundle.Manifest.MisCitations[0]
	if c.CitingHandoffID != "main-relay-de" || c.CitedHandoffID != "ghost-pivot" ||
		c.CitedSegmentID != "ghost" || c.FaultCode != replay.FaultDifferentOriginal ||
		len(c.ObservableAtMS) != 1 || c.ObservableAtMS[0] != 1800 {
		t.Fatalf("citation ledger wrong: %+v", c)
	}
	if len(bundle.Manifest.Tombstones) != 1 || bundle.Manifest.Tombstones[0].SegmentID != "ghost" {
		t.Fatalf("expected ghost tombstone, got %+v", bundle.Manifest.Tombstones)
	}

	// The slice archive keeps the cited parent handoff (so the fault is
	// different_original, not upstream_unobserved) and a redaction tombstone.
	archiveJSON := bundle.Files["archive/clean-show.json"]
	var archived model.Show
	if err := json.Unmarshal(archiveJSON, &archived); err != nil {
		t.Fatal(err)
	}
	if _, ok := findHandoffTest(archived.Handoffs, "ghost-pivot"); !ok {
		t.Fatal("cited parent handoff must be retained for breakpoint fidelity")
	}
	ghostSeg, ok := findSegmentTest(archived.Segments, "ghost")
	if !ok {
		t.Fatal("ghost tombstone segment missing")
	}
	if ghostSeg.Speaker != export.TombstoneSpeaker || ghostSeg.Language != export.TombstoneLanguage || ghostSeg.AtMS != export.TombstoneAtMS {
		t.Fatalf("ghost must be a redaction tombstone, got %+v", ghostSeg)
	}
	if _, err := ingest.Decode(bytes.NewReader(archiveJSON)); err != nil {
		t.Fatalf("tombstone archive must pass strict import: %v", err)
	}

	// Golden verdict at 1800 must be broken/different_original.
	rep, ok := bundle.GoldenReport(1800)
	if !ok {
		t.Fatal("no golden report at 1800")
	}
	if len(rep.Results) != 1 || rep.Results[0].Status != replay.Broken {
		t.Fatalf("expected broken main-de, got %+v", rep.Results)
	}
	faults := rep.Results[0].Candidates[0].Fault
	if faults == nil || faults.Code != replay.FaultDifferentOriginal ||
		faults.AtHop != "main-relay-de" || faults.RelatedID != "ghost-pivot" {
		t.Fatalf("wrong mis-citation breakpoint: %+v", faults)
	}

	dir := t.TempDir()
	if err := bundle.WriteMaterialization(dir); err != nil {
		t.Fatal(err)
	}
	vr, err := export.VerifyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !vr.OK() {
		t.Fatalf("VerifyDir on mis-citation pack failed: %v", vr.Errors)
	}

	// Leak guard over every materialized file: the real ghost speaker and the
	// exact real ghost record must be absent; the citation fact ids must remain.
	realGhostCompact, _ := json.Marshal(show.Segments[1])
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if bytes.Contains(data, []byte("ghost-speaker-9")) {
			t.Errorf("real mis-cited speaker leaked into %s", rel(dir, path))
		}
		if bytes.Contains(data, realGhostCompact) {
			t.Errorf("real mis-cited segment record leaked into %s", rel(dir, path))
		}
		return nil
	})

	ledger, err := os.ReadFile(filepath.Join(dir, "mis-citations.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(ledger, []byte("ghost")) || !bytes.Contains(ledger, []byte("different_original")) ||
		bytes.Contains(ledger, []byte("ghost-speaker-9")) {
		t.Fatalf("mis-citation ledger content wrong:\n%s", ledger)
	}
}

// TestVerifyDetectsTampering ensures the independent verifier catches a changed
// report and a stale checksum.
func TestVerifyDetectsTampering(t *testing.T) {
	raw, show := loadForum(t)
	bundle, err := export.Build(export.Config{SegmentID: "intro", Points: []int64{1800}, Now: fixedNow()}, raw, show)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := bundle.WriteMaterialization(dir); err != nil {
		t.Fatal(err)
	}
	if vr, err := export.VerifyDir(dir); err != nil || !vr.OK() {
		t.Fatalf("fresh pack should verify: err=%v report=%+v", err, vr)
	}
	target := filepath.Join(dir, "reports", "full-at-1800.json")
	if err := os.WriteFile(target, append([]byte(`{"tampered":true}`), '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	vr, err := export.VerifyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if vr.OK() {
		t.Fatal("tampered pack must fail verification")
	}
	foundChecksum := false
	for _, e := range vr.Errors {
		if strings.Contains(e, "checksum mismatch") {
			foundChecksum = true
		}
	}
	if !foundChecksum {
		t.Fatalf("expected checksum mismatch error, got %v", vr.Errors)
	}
}

func rel(base, path string) string {
	r, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return r
}

func findSegmentTest(segments []model.Segment, id string) (model.Segment, bool) {
	for _, s := range segments {
		if s.ID == id {
			return s, true
		}
	}
	return model.Segment{}, false
}

func findHandoffTest(handoffs []model.Handoff, id string) (model.Handoff, bool) {
	for _, h := range handoffs {
		if h.ID == id {
			return h, true
		}
	}
	return model.Handoff{}, false
}
