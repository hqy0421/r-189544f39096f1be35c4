// Command relaypack exports one original segment's dependency closure into a
// self-contained, independently re-checkable handover pack and verifies packs
// produced by the export subcommand.
//
//	relaypack export -show fixtures/forum.json -segment intro -out dist/intro-pack \
//	    -at 1000,1799,1800,1950
//	relaypack verify -pack dist/intro-pack
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"languagerelay/internal/export"
	"languagerelay/internal/ingest"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "export":
		err = runExport(os.Args[2:])
	case "verify":
		err = runVerify(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "relaypack:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  relaypack export -show <show.json> -segment <id> -out <pack-dir> [-at ms,ms,...] [-now RFC3339]
  relaypack verify -pack <pack-dir>

The export subcommand reads a LanguageRelay show document (same strict decode
as the HTTP API), slices the target segment's true dependency closure
(demands, handoffs with parent chains, direction-matched windows and
observation points), writes a pack with golden and recomputed reports and
evidence CSVs, bundles this executable as bin/relaypack, and verifies the
result on disk.`)
}

func runExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	showPath := fs.String("show", "", "path to the source show JSON (required)")
	segment := fs.String("segment", "", "target original segment id (required)")
	out := fs.String("out", "", "output pack directory (required)")
	at := fs.String("at", "", "comma-separated observation cutoffs in ms (default: origin and last completion)")
	nowFlag := fs.String("now", "", "fixed export timestamp in RFC3339 (tests/reproducibility)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showPath == "" || *segment == "" || *out == "" {
		return errors.New("-show, -segment and -out are required")
	}
	raw, err := os.ReadFile(*showPath)
	if err != nil {
		return fmt.Errorf("read show: %w", err)
	}
	show, err := ingest.Decode(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Errorf("source show invalid: %w", err)
	}
	points, err := parsePoints(*at)
	if err != nil {
		return err
	}
	cfg := export.Config{
		SegmentID:  *segment,
		Points:     points,
		SourcePath: *showPath,
	}
	if *nowFlag != "" {
		now, err := time.Parse(time.RFC3339, *nowFlag)
		if err != nil {
			return fmt.Errorf("invalid -now: %w", err)
		}
		cfg.Now = now
	}
	if exe, err := os.Executable(); err == nil {
		cfg.ToolBinary = exe
	}

	bundle, err := export.Build(cfg, raw, show)
	if err != nil {
		return err
	}
	if err := bundle.WriteMaterialization(*out); err != nil {
		return fmt.Errorf("write pack: %w", err)
	}
	report, err := export.VerifyDir(*out)
	if err != nil {
		return err
	}
	fmt.Print(export.FormatVerdictTable(report))
	if !report.OK() {
		return errors.New("exported pack failed self-verification")
	}
	abs, _ := filepath.Abs(*out)
	fmt.Printf("\nPack written and verified: %s\n", abs)
	return nil
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	packDir := fs.String("pack", "", "pack directory to verify (required)")
	jsonOut := fs.Bool("json", false, "emit the verification report as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *packDir == "" {
		return errors.New("-pack is required")
	}
	report, err := export.VerifyDir(*packDir)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		fmt.Print(export.FormatVerdictTable(report))
	}
	if !report.OK() {
		os.Exit(1)
	}
	return nil
}

func parsePoints(s string) ([]int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]int64, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("invalid -at list %q: empty value", s)
		}
		v, err := strconv.ParseInt(part, 10, 64)
		if err != nil || v < 0 || v > 86400000 {
			return nil, fmt.Errorf("invalid observation point %q (must be 0..86400000 ms)", part)
		}
		out = append(out, v)
	}
	return out, nil
}
