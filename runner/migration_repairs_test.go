package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReleaseRepairAuthorization(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	config := releaseConfig{Version: 1, Ecosystem: "npm", Package: "library", To: "2.0.0", Apps: []releaseApp{{Name: "missing"}}}
	if err := saveJSON("release.json", config); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--agent", "codex"}, {"--allow-ai"}, {"--attempts", "1"}, {"--variation", "guide.md"},
		{"--agent", "other", "--allow-ai"}, {"--agent", "codex", "--allow-ai", "--attempts", "0"},
		{"--agent", "codex", "--allow-ai", "--attempts", "21"},
		{"--agent", "codex", "--allow-ai", "--variation", "a", "--replacement", "b"},
		{"--agent", "codex", "--allow-ai", "--replacement", "missing.md"},
	} {
		code, out, log := cliOutput(t, append([]string{"migrate", "release", "run"}, args...)...)
		if code != 2 || !strings.Contains(out, `"error"`) || strings.Contains(log, "Checking") {
			t.Fatal(args, code, out, log)
		}
	}
	code, out, log := cliOutput(t, "migrate", "release", "run", "--agent", "codex", "--allow-ai")
	var r releaseReport
	if code != 2 || json.Unmarshal([]byte(out), &r) != nil || r.Plan == nil || r.Plan.Attempts != 1 || r.Plan.Mode != "original" ||
		!strings.Contains(log, "Maximum Codex attempts: 0") || len(r.Totals) != 0 {
		t.Fatal(code, out, log)
	}
}

const rackCodex = `#!/bin/sh
set -eu
if [ "$1" = "--version" ]; then
  echo version >> "$0.calls"
  echo "codex fixture"
  exit 0
fi
test "$1" = exec
test ! -e .git && test ! -e workflow.rb && test ! -e .commitkin-target/workflow.rb || exit 3
cat >/dev/null
cp .commitkin-target/Gemfile .commitkin-target/Gemfile.lock .
if [ ! -f .commitkin-target/variation.md ]; then
  grep -q original .commitkin-target/guide.md
  echo "original $PWD" >> "$0.calls"
  echo '{"type":"turn.completed","model":"fixture"}'
  exit 0
fi
if grep -q supplement .commitkin-target/variation.md; then
  grep -q original .commitkin-target/guide.md
elif grep -q interrupt .commitkin-target/variation.md; then
  echo '{"type":"turn.failed"}'
  exit 7
else
  test ! -e .commitkin-target/guide.md
fi
echo "revised $PWD" >> "$0.calls"
sed 's/headers.to_h\["X-Order-ID"\]/headers.to_h.transform_keys(\&:downcase)["x-order-id"]/' lib/order.rb > updated
mv updated lib/order.rb
if grep -q replacement .commitkin-target/variation.md; then
  echo '{"type":"turn.completed","model":"different"}'
else
  echo '{"type":"turn.completed","model":"fixture"}'
fi
`

func prepareRepairRelease(t *testing.T) (string, string, releaseConfig) {
	t.Helper()
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	t.Setenv("COMMITKIN_TOKEN", "")
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte(rackCodex), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	setup := exec.CommandContext(t.Context(), "testdata/migration/rack/prepare")
	setup.Env = append(os.Environ(), "TMPDIR="+dir)
	output, err := setup.Output()
	if err != nil {
		t.Fatal(err)
	}
	work := strings.TrimSpace(string(output))
	var s migrationScenario
	if err := loadJSON(filepath.Join(work, "scenario.json"), &s); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(filepath.Join(work, "no-model.json"), s); err != nil {
		t.Fatal(err)
	}
	s.Guidance = []string{"guide.md"}
	s.Model = "fixture"
	if err := saveJSON(filepath.Join(work, "scenario.json"), s); err != nil {
		t.Fatal(err)
	}
	s.Expected = observations{"status": float64(200)}
	s.Probe = "status.rb"
	if err := saveJSON(filepath.Join(work, "passing.json"), s); err != nil {
		t.Fatal(err)
	}
	if err := (tree{
		"status.rb": regularFile([]byte("require 'json'\nrequire_relative 'lib/order'\nFile.write('/tmp/observations.json', JSON.generate(Order.new('A123').export.slice(:status)))\n")),
		"guide.md":  regularFile([]byte("original")),
	}).write(work); err != nil {
		t.Fatal(err)
	}
	config := releaseConfig{Version: 1, Ecosystem: s.Ecosystem, Package: s.Package, To: s.To, Apps: []releaseApp{
		{Name: "exporter", App: "app", Scenario: "scenario.json"},
		{Name: "checkout", App: "app", Scenario: "passing.json"},
		{Name: "missing"},
	}}
	return bin, filepath.Join(work, "release.json"), config
}

func TestReleaseProtectsEveryProbeBeforeEvaluation(t *testing.T) {
	bin, path, config := prepareRepairRelease(t)
	if err := saveJSON(path, config); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	probe, err := os.ReadFile(filepath.Join(dir, "status.rb"))
	if err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(dir, "shared.md")
	if err := os.WriteFile(guide, probe, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := []string{"migrate", "release", "run", "--config", path, "--agent", "codex", "--allow-ai"}
	for _, flag := range []string{"--variation", "--replacement"} {
		code, out, log := cliOutput(t, append(cmd, flag, guide)...)
		if code != 2 || !strings.Contains(out, "protected probe for checkout") || strings.Contains(log, "Checking exporter") {
			t.Fatal(flag, code, out, log)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "guide.md"), probe, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, log := cliOutput(t, cmd...)
	if code != 2 || !strings.Contains(out, "protected probe for checkout") || strings.Contains(log, "Checking exporter") {
		t.Fatal(code, out, log)
	}
	if _, err := os.Stat(bin + ".calls"); !os.IsNotExist(err) {
		t.Fatal("Codex was invoked before validating protected probes")
	}
}

func TestMigrationRejectsGuidanceAliases(t *testing.T) {
	bin, path, _ := prepareRepairRelease(t)
	dir := filepath.Dir(path)
	scenario := filepath.Join(dir, "scenario.json")
	var s migrationScenario
	if err := loadJSON(scenario, &s); err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{
		{"Variation.md"}, {"GEMFILE"}, {"gemFILE.lock"}, {"guide.md", "notes/Guide.MD"},
	} {
		s.Guidance = names
		if err := saveJSON(scenario, s); err != nil {
			t.Fatal(err)
		}
		code, out, _ := cliOutput(t, "migrate", "run", "--app", filepath.Join(dir, "app"), "--scenario", scenario, "--agent", "codex", "--allow-ai")
		if code != 2 || !strings.Contains(out, "unique guidance filenames") {
			t.Fatal(names, code, out)
		}
	}
	if _, err := os.Stat(bin + ".calls"); !os.IsNotExist(err) {
		t.Fatal("Codex was invoked for ambiguous guidance")
	}
}

func TestReleaseRepairDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_RELEASE") != "1" {
		t.Skip("set COMMITKIN_RELEASE=1 for Docker and RubyGems.org access")
	}
	bin, path, config := prepareRepairRelease(t)
	run := func(mode, guide, count string) releaseReport {
		t.Helper()
		if err := saveJSON(path, config); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(filepath.Dir(path), "revised.md")
		if err := os.WriteFile(file, []byte(guide), 0600); err != nil {
			t.Fatal(err)
		}
		code, out, log := cliOutput(t, "migrate", "release", "run", "--config", path, "--agent", "codex", "--allow-ai", "--attempts", count, mode, file)
		var r releaseReport
		if code != 1 || json.Unmarshal([]byte(out), &r) != nil || r.Verdict != "behavior_changed" || r.Results[0].Repairs == nil ||
			r.Results[0].Passed != 1 || r.Counts["not_configured"] != 1 {
			t.Fatal(code, out, log)
		}
		preview, _, found := strings.Cut(log, "Checking exporter")
		if !found || !strings.Contains(preview, "exporter · requested model fixture") || !strings.Contains(preview, "Maximum Codex attempts:") {
			t.Fatal(log)
		}
		return r
	}
	// Change the file on the first Docker call, after release preflight but
	// before the upgrade control. The stand-in requires the original contents.
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(filepath.Dir(path), "guide.md")
	t.Setenv("TEST_GUIDE", guide)
	t.Setenv("TEST_DOCKER", docker)
	wrapper := filepath.Join(filepath.Dir(bin), "docker")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
set -eu
echo edited > "$TEST_GUIDE"
exec "$TEST_DOCKER" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	first := run("--variation", "supplement", "3")
	if data, err := os.ReadFile(guide); err != nil || string(data) != "edited\n" {
		t.Fatal("expected the guide to change during evaluation", err)
	}
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	x := first.Results[0].Repairs
	if first.Results[1].Status != "verified" || first.Results[1].Repairs != nil || len(x.Warnings) != 0 ||
		first.Totals["original"] != (repairCounts{Requested: 3, Attempted: 3}) ||
		first.Totals["revised"] != (repairCounts{Requested: 3, Attempted: 3, Verified: 3}) {
		t.Fatalf("unexpected release results: %+v, %+v", first, x)
	}
	if x.Guidance["guide.md"] != checksum([]byte("original")) {
		t.Fatal("the release did not freeze the reviewed guide")
	}
	checkRepairEvidence(t, bin, first)
	if err := os.WriteFile(guide, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	config.Apps = []releaseApp{config.Apps[0], config.Apps[2]}
	second := run("--replacement", "replacement", "1")
	if second.Totals["revised"].Verified != 1 || len(second.Results[0].Repairs.Warnings) == 0 {
		t.Fatal(second.Results[0].Repairs)
	}
	code, out, _ := cliOutput(t, "migrate", "release", "compare", first.ID, second.ID)
	if code != 0 || !strings.Contains(out, `"replacement"`) || !strings.Contains(out, `"actual_models"`) || !strings.Contains(out, "cannot isolate") {
		t.Fatal(code, out)
	}
	config.Apps = append(config.Apps, releaseApp{Name: "unconfigured", App: "app", Scenario: "no-model.json"})
	third := run("--variation", "interrupt", "2")
	code, out, _ = cliOutput(t, "migrate", "release", "report", third.ID)
	var saved releaseReport
	if code != 1 || json.Unmarshal([]byte(out), &saved) != nil || saved.Totals["original"].Incomplete != 3 ||
		saved.Totals["revised"] != (repairCounts{Requested: 4, Attempted: 1, Incomplete: 4}) || saved.Results[0].Repairs.Error == "" ||
		saved.Results[2].Status != "behavior_changed" || !strings.Contains(saved.Results[2].Repairs.Error, "set the requested Codex model") {
		t.Fatal(code, out)
	}
	code, out, _ = cliOutput(t, "migrate", "release", "report", third.ID, "--human")
	if code != 1 || !strings.Contains(out, "unreported") || !strings.Contains(out, "2 incomplete") {
		t.Fatal(code, out)
	}
}

func checkRepairEvidence(t *testing.T, bin string, first releaseReport) {
	t.Helper()
	x := first.Results[0].Repairs
	calls, err := os.ReadFile(bin + ".calls")
	if err != nil || bytes.Count(calls, []byte("version")) != 1 {
		t.Fatal("Codex invoked for a passing upgrade", string(calls), err)
	}
	var order []string
	spaces := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n")[1:] {
		condition, path, _ := strings.Cut(line, " ")
		order = append(order, condition)
		spaces[path] = true
	}
	if len(spaces) != 6 || !slices.Equal(order, []string{"original", "revised", "revised", "original", "original", "revised"}) {
		t.Fatal(string(calls))
	}
	code, out, _ := cliOutput(t, "migrate", "report", first.Results[0].RunID)
	var report migrationReport
	if code != 1 || json.Unmarshal([]byte(out), &report) != nil || len(report.Baselines) != 2 || len(report.Attempts) != 6 ||
		report.Attempts[0].Evidence.Verdict != "behavior_changed" || len(report.Attempts[0].Evidence.Passed) != 1 ||
		report.Attempts[1].Evidence.Observed["order_id"] != "A123" {
		t.Fatal(code, out)
	}
	html, err := os.ReadFile(first.HTML)
	if err != nil || !bytes.Contains(html, []byte("#"+x.Attempts[1].ID)) || !bytes.Contains(html, []byte("3/3 verified")) {
		t.Fatal("missing repair evidence", err)
	}
	code, out, _ = cliOutput(t, "migrate", "verify", x.Attempts[1].ID)
	if code != 0 || !strings.Contains(out, `"verified"`) {
		t.Fatal(code, out)
	}
}
