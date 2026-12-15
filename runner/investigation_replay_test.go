package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The offline curator runs the original harness separately from blind diagnosis.
// Read its earlier and new attempt logs, never the grading key or historical fixes.
func TestInvestigationReplays(t *testing.T) {
	root := os.Getenv("COMMITKIN_INVESTIGATION_REPLAY_DIR")
	if root == "" {
		t.Skip("set COMMITKIN_INVESTIGATION_REPLAY_DIR to the offline evaluation output")
	}
	type measurement struct {
		Case, Phase, Side, Log string
		Patch                  string  `json:"patch_sha256"`
		Seconds                float64 `json:"monotonic_seconds"`
		Exit                   int
	}
	read := func(name string) map[string][]measurement {
		ledger, err := os.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		defer ledger.Close()
		cases := map[string][]measurement{}
		dec := json.NewDecoder(ledger)
		for dec.More() {
			var m measurement
			if err := dec.Decode(&m); err != nil {
				t.Fatal(err)
			}
			if m.Phase != "verification" || name == "prior.jsonl" && m.Patch != "" {
				continue
			}
			if name == "prior.jsonl" && m.Side == "base" {
				cases[m.Case] = nil
			}
			cases[m.Case] = append(cases[m.Case], m)
		}
		return cases
	}
	cases, prior := read("measurements.jsonl"), read("prior.jsonl")
	if len(cases) != 15 {
		t.Fatalf("expected 15 cases, got %d", len(cases))
	}
	for name, rows := range cases {
		t.Run(name, func(t *testing.T) {
			if len(rows) != 4 || rows[0].Side != "base" || rows[3].Patch == "" {
				t.Fatal("expected a base, two candidates and one patched control")
			}
			var results []attempt
			var elapsed float64
			var producer bool
			if len(prior[name]) != 3 {
				t.Fatal("expected the previous unmodified comparison")
			}
			for i, row := range append(rows, prior[name]...) {
				if !filepath.IsLocal(row.Log) || (i == 0 || i == 4) != (row.Side == "base") || i != 3 && row.Patch != "" {
					t.Fatal("unexpected input")
				}
				data, err := os.ReadFile(filepath.Join(root, row.Log))
				if err != nil {
					t.Fatal(err)
				}
				log := string(data)
				if i == 3 {
					producer = strings.Contains(log, "OVERLAY candidate ")
					if producer == strings.Contains(log, "OVERLAY consumer ") {
						t.Fatal("expected exactly one patched side")
					}
				}
				var record attempt
				if err = json.Unmarshal([]byte(marker(log, "COMMITKIN_BUNDLE ")), &record); err != nil {
					t.Fatal(err)
				}
				a, err := testResult(log, row.Exit, record.Artifact)
				if err != nil {
					t.Fatalf("attempt %d: %v", i, err)
				}
				results = append(results, a)
				if i < 4 {
					elapsed += row.Seconds
				}
			}
			e := evidence{Base: results[:1], Candidate: results[1:3], Patched: results[3:4]}
			recorded := evidence{Base: results[4:5], Candidate: results[5:]}
			if verdict, _ := recorded.verdict(); verdict != "regression" {
				t.Fatalf("earlier comparison was %s", verdict)
			}
			v := verify(recorded, e, patch{archive: "control", producer: producer, failure: recorded.Candidate[0].Failure}, "rubygems")
			t.Logf("%s %s %.1fs, %d tests, %d assertions", v.Side, v.Outcome, elapsed, results[3].Tests, results[3].Assertions)
			if v.Outcome != "verified_local" {
				t.Errorf("%s %s", v.Outcome, v.Note)
			}
		})
	}
}
