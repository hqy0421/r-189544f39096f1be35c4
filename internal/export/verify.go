package export

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"languagerelay/internal/ingest"
	"languagerelay/internal/model"
	"languagerelay/internal/replay"
)

// PointVerdict is the human-readable outcome at one observation point.
type PointVerdict struct {
	AtMS       int64        `json:"at_ms"`
	Results    []RowVerdict `json:"results"`
	Consistent bool         `json:"consistent"`
}

// RowVerdict summarizes one demand's adjudication.
type RowVerdict struct {
	DemandID   string   `json:"demand_id"`
	Target     string   `json:"target"`
	Status     string   `json:"status"`
	SelectedID string   `json:"selected_id,omitempty"`
	ElapsedMS  *int64   `json:"elapsed_ms,omitempty"`
	Faults     []string `json:"faults,omitempty"`
}

// VerifyReport is the result of verifying a materialized pack directory.
type VerifyReport struct {
	PackDir      string         `json:"pack_dir"`
	Manifest     Manifest       `json:"manifest"`
	ChecksumsOK  bool           `json:"checksums_ok"`
	ArchiveValid bool           `json:"archive_valid"`
	Points       []PointVerdict `json:"points"`
	Errors       []string       `json:"errors"`
}

// OK reports whether every check passed.
func (r *VerifyReport) OK() bool {
	return r.ChecksumsOK && r.ArchiveValid && len(r.Errors) == 0
}

// VerifyDir independently reopens a pack directory: checksums, importability of
// the clean archive, and byte-structural equality between the bundled golden
// whole-show reports and fresh recomputation from the pack archive.
func VerifyDir(dir string) (*VerifyReport, error) {
	rep := &VerifyReport{PackDir: dir}

	manifestBytes, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if err := json.Unmarshal(manifestBytes, &rep.Manifest); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if rep.Manifest.Format != FormatName {
		return nil, fmt.Errorf("not a %s pack (format=%q)", FormatName, rep.Manifest.Format)
	}

	rep.ChecksumsOK, rep.Errors = verifyChecksums(dir, rep.Errors)

	archivePath := filepath.Join(dir, "archive", "clean-show.json")
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		rep.Errors = append(rep.Errors, "missing archive/clean-show.json: "+err.Error())
		return rep, nil
	}
	// The clean archive must be accepted by the same strict importer the
	// LanguageRelay HTTP API and browser use.
	packShow, err := ingest.Decode(bytes.NewReader(archiveBytes))
	if err != nil {
		rep.Errors = append(rep.Errors, "clean archive fails ingest validation: "+err.Error())
	} else {
		rep.ArchiveValid = true
	}
	// Also tolerate a plain model unmarshal for diagnostic completeness.
	var rawShow model.Show
	if err := json.Unmarshal(archiveBytes, &rawShow); err != nil {
		rep.Errors = append(rep.Errors, "clean archive is not a show document: "+err.Error())
	}

	targetID := rep.Manifest.TargetSegment.ID
	for _, point := range rep.Manifest.ObservationPoints {
		p := point.AtMS
		verdict := PointVerdict{AtMS: p, Consistent: true}
		at := p
		fresh := replay.Run(packShow, replay.Scope{SegmentID: targetID, AtMS: &at})

		goldenPath := filepath.Join(dir, fmt.Sprintf("reports/full-at-%d.json", p))
		golden, err := loadReport(goldenPath)
		if err != nil {
			verdict.Consistent = false
			rep.Errors = append(rep.Errors, err.Error())
		} else if !reportsEqual(fresh, golden) {
			verdict.Consistent = false
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"at %d ms: pack recomputation differs from bundled whole-show golden report", p))
		}

		packReportPath := filepath.Join(dir, fmt.Sprintf("reports/pack-at-%d.json", p))
		bundledPack, err := loadReport(packReportPath)
		if err != nil {
			verdict.Consistent = false
			rep.Errors = append(rep.Errors, err.Error())
		} else if !reportsEqual(fresh, bundledPack) {
			verdict.Consistent = false
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"at %d ms: fresh recomputation differs from bundled pack report", p))
		}

		for _, res := range fresh.Results {
			row := RowVerdict{
				DemandID: res.Demand.ID, Target: res.Demand.Target,
				Status: res.Status, SelectedID: res.SelectedID, ElapsedMS: res.ElapsedMS,
			}
			for _, cand := range res.Candidates {
				if cand.Fault != nil {
					row.Faults = append(row.Faults, fmt.Sprintf("%s:%s@%s->%s",
						cand.ID, cand.Fault.Code, cand.Fault.AtHop, cand.Fault.RelatedID))
				}
			}
			verdict.Results = append(verdict.Results, row)
		}
		rep.Points = append(rep.Points, verdict)
	}

	// Structural mis-citation checks: the preserved edge must be reconstructable
	// from the shipped archive and must surface as different_original in the
	// fresh verdict at a declared observable point.
	for _, c := range rep.Manifest.MisCitations {
		parent, ok := findHandoff(packShow.Handoffs, c.CitedHandoffID)
		if !ok {
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"mis-citation %s: cited handoff %s absent from archive", c.ID, c.CitedHandoffID))
			continue
		}
		if parent.SegmentID != c.CitedSegmentID {
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"mis-citation %s: cited handoff segment %q does not match ledger %q",
				c.ID, parent.SegmentID, c.CitedSegmentID))
		}
		if c.CitedSegmentID == targetID {
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"mis-citation %s: cited segment is the target itself", c.ID))
		}
		seg, segOK := findSegment(packShow.Segments, c.CitedSegmentID)
		if !segOK {
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"mis-citation %s: no tombstone for cited segment %s", c.ID, c.CitedSegmentID))
		} else if seg.Speaker != TombstoneSpeaker || seg.Language != TombstoneLanguage || seg.AtMS != TombstoneAtMS {
			rep.Errors = append(rep.Errors, fmt.Sprintf(
				"mis-citation %s: segment %s is not a redaction tombstone", c.ID, c.CitedSegmentID))
		}
		if c.FaultCode == replay.DifferentOriginal {
			found := false
			for _, pv := range rep.Points {
				for _, row := range pv.Results {
					for _, f := range row.Faults {
						if strings.Contains(f, replay.DifferentOriginal+"@"+c.CitingHandoffID) {
							found = true
						}
					}
				}
			}
			if !found {
				rep.Errors = append(rep.Errors, fmt.Sprintf(
					"mis-citation %s: different_original breakpoint not reproduced in any verified point", c.ID))
			}
		}
	}

	return rep, nil
}

func loadReport(path string) (replay.Report, error) {
	var rep replay.Report
	data, err := os.ReadFile(path)
	if err != nil {
		return rep, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if err := json.Unmarshal(data, &rep); err != nil {
		return rep, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return rep, nil
}

func findHandoff(handoffs []model.Handoff, id string) (model.Handoff, bool) {
	for _, h := range handoffs {
		if h.ID == id {
			return h, true
		}
	}
	return model.Handoff{}, false
}

// verifyChecksums validates checksums.txt and enforces that the manifest of
// files is complete (no unlisted regular files except checksums.txt itself).
func verifyChecksums(dir string, errs []string) (bool, []string) {
	file, err := os.Open(filepath.Join(dir, "checksums.txt"))
	if err != nil {
		return false, append(errs, "missing checksums.txt: "+err.Error())
	}
	defer file.Close()

	listed := map[string]string{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			parts = strings.Fields(line)
			if len(parts) != 2 {
				errs = append(errs, fmt.Sprintf("checksums.txt line %d: malformed", lineNo))
				continue
			}
		}
		sum, name := parts[0], strings.TrimPrefix(parts[1], "*")
		if _, err := hex.DecodeString(sum); err != nil || len(sum) != 64 {
			errs = append(errs, fmt.Sprintf("checksums.txt line %d: bad sha256", lineNo))
			continue
		}
		listed[filepath.ToSlash(filepath.Clean(name))] = strings.ToLower(sum)
	}
	if err := scanner.Err(); err != nil {
		return false, append(errs, "read checksums.txt: "+err.Error())
	}

	walked := map[string]bool{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "checksums.txt" {
			return nil
		}
		walked[rel] = true
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, "unreadable "+rel+": "+err.Error())
			return nil
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		want, ok := listed[rel]
		if !ok {
			errs = append(errs, "file not listed in checksums.txt: "+rel)
			return nil
		}
		if actual != want {
			errs = append(errs, fmt.Sprintf("checksum mismatch for %s: want %s got %s", rel, want, actual))
		}
		return nil
	})
	if err != nil {
		return false, append(errs, "walk pack dir: "+err.Error())
	}
	for name := range listed {
		if !walked[name] {
			errs = append(errs, "checksums.txt lists missing file: "+name)
		}
	}
	return len(errs) == 0, errs
}

// FormatVerdictTable renders the per-point adjudication table for the CLI.
func FormatVerdictTable(r *VerifyReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Pack: %s\n", r.PackDir)
	fmt.Fprintf(&b, "Show: %s  Target segment: %s (speaker %s, %s @ %d ms)\n",
		r.Manifest.Source.ShowID, r.Manifest.TargetSegment.ID,
		r.Manifest.TargetSegment.Speaker, r.Manifest.TargetSegment.Language,
		r.Manifest.TargetSegment.AtMS)
	fmt.Fprintf(&b, "Source snapshot SHA-256: %s\n", r.Manifest.Source.SnapshotSHA256)
	fmt.Fprintf(&b, "Checksums: %v   Clean archive importable: %v\n", r.ChecksumsOK, r.ArchiveValid)
	if len(r.Manifest.MisCitations) > 0 {
		fmt.Fprintf(&b, "Mis-citations preserved: %d\n", len(r.Manifest.MisCitations))
		for _, c := range r.Manifest.MisCitations {
			fmt.Fprintf(&b, "  - %s: %s -> %s (segment %s, fault %s, observed at %v ms)\n",
				c.CitingHandoffID, c.CitingField, c.CitedHandoffID, c.CitedSegmentID, c.FaultCode,
				formatInt64s(c.ObservableAtMS))
		}
	}
	for _, pv := range r.Points {
		fmt.Fprintf(&b, "\n== observation at %d ms %s ==\n", pv.AtMS, consistencyMark(pv.Consistent))
		for _, row := range pv.Results {
			elapsed := "-"
			if row.ElapsedMS != nil {
				elapsed = strconv.FormatInt(*row.ElapsedMS, 10) + " ms"
			}
			selected := row.SelectedID
			if selected == "" {
				selected = "-"
			}
			fmt.Fprintf(&b, "  %-14s -> %-4s target=%-3s selected=%-20s elapsed=%s\n",
				row.DemandID, statusZh(row.Status), row.Target, selected, elapsed)
			for _, f := range row.Faults {
				fmt.Fprintf(&b, "      breakpoint: %s\n", f)
			}
		}
	}
	if len(r.Errors) > 0 {
		fmt.Fprintf(&b, "\nVERIFICATION FAILED (%d problem(s)):\n", len(r.Errors))
		for _, e := range r.Errors {
			fmt.Fprintf(&b, "  ! %s\n", e)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "\nCONSISTENT: pack recomputation matches the whole-show view at every observation point.\n")
	return b.String()
}

func consistencyMark(ok bool) string {
	if ok {
		return "[matches whole-show]"
	}
	return "[DIVERGES]"
}

func statusZh(status string) string {
	switch status {
	case replay.Covered:
		return "按时"
	case replay.Late:
		return "超时"
	case replay.Broken:
		return "断开"
	case replay.Missing:
		return "未观察"
	default:
		return status
	}
}

func formatInt64s(xs []int64) string {
	parts := make([]string, 0, len(xs))
	for _, x := range xs {
		parts = append(parts, strconv.FormatInt(x, 10))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// SortedPointValues returns the manifest points sorted (helper for tests).
func SortedPointValues(m Manifest) []int64 {
	out := make([]int64, 0, len(m.ObservationPoints))
	for _, p := range m.ObservationPoints {
		out = append(out, p.AtMS)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
