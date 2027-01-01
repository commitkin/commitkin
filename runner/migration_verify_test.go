package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMigrationMountPermissions(t *testing.T) {
	root := t.TempDir()
	private, mount := filepath.Join(root, "private"), filepath.Join(root, "work")
	files := tree{"src/app": regularFile([]byte("code")), "bin/run": sourceFile{[]byte("#!/bin/sh\n"), true}}
	if err := files.write(private); err != nil {
		t.Fatal(err)
	}
	if _, err := installGoSuite(mount); err != nil {
		t.Fatal(err)
	}
	if err := (npmMigration{}).config().writeMount(mount, files); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		"private": 0700, "private/src": 0700, "private/src/app": 0600, "private/bin/run": 0700,
		"work": 0755, "work/src": 0755, "work/node_modules": 0755, "work/src/app": 0444, "work/bin/run": 0555,
		"work/gosuite": 0755, "work/gosuite/go.mod": 0444,
	} {
		info, err := os.Stat(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode %o, want %o", path, got, want)
		}
	}
}

func TestMigrationRejectsShrinkwrap(t *testing.T) {
	base, target := migrationFixture("1.0.0"), migrationFixture("2.0.0")
	s := migrationScenario{Package: "library", To: "2.0.0"}
	bad := mergeTarget(target, tree{"npm-shrinkwrap.json": {}})
	if err := s.configure(bad); err == nil || !strings.Contains(err.Error(), "npm-shrinkwrap.json") {
		t.Fatal("accepted shrinkwrap during init", err)
	}
	if _, err := s.transition(base, bad); err == nil {
		t.Fatal("accepted shrinkwrap in target")
	}
	clean, review, err := s.inspect(base, target, bad)
	if err != nil || !slices.Equal(review, []string{"npm-shrinkwrap.json"}) || clean.digest() != target.digest() {
		t.Fatal(review, err)
	}
}

func TestMigrationExactObservations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scenario.json")
	if err := os.WriteFile(path, []byte(`{"expected":{"order":{"ids":[9007199254740992],"price":1.0000000000000001}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var scenario migrationScenario
	if err := loadJSON(path, &scenario); err != nil {
		t.Fatal(err)
	}
	var same measurement
	if err := json.Unmarshal([]byte(`{"order":{"ids":[9007199254740992.0],"price":10000000000000001e-16}}`), &same.Observed); err != nil {
		t.Fatal(err)
	}
	same.grade(scenario.Expected, nil)
	if same.Verdict != "verified" || !same.sameBaseline(measurement{Verdict: "verified", Observed: scenario.Expected}) {
		t.Fatal("equivalent JSON numbers differ", same)
	}
	var m measurement
	if err := json.Unmarshal([]byte(`{"order":{"ids":[9007199254740993],"price":1.0000000000000001}}`), &m.Observed); err != nil {
		t.Fatal(err)
	}
	m.grade(scenario.Expected, nil)
	if m.Verdict != "behavior_changed" || !slices.Equal(m.Changed, []string{"order"}) {
		t.Fatal(m)
	}
	report := migrationReport{Run: migrationRun{Version: 1, ID: strings.Repeat("a", 32), Scenario: scenario}, Control: &m, Attempts: []migrationAttempt{{Condition: "reference", Evidence: m}}}
	run := filepath.Join(dir, report.Run.ID)
	if err := os.Mkdir(run, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(filepath.Join(run, "evidence.json"), report); err != nil {
		t.Fatal(err)
	}
	saved, err := loadReport(dir, report.Run.ID)
	if err != nil || !reflect.DeepEqual(*saved.Control, m) || saved.totals()["reference"].Workflows["order"] != 0 || saved.workflowRows()[0].Status != "Changed" {
		t.Fatal(saved, err)
	}
	right := strings.Repeat("b", 32)
	saved.Run.ID = right
	saved.Run.Scenario.Expected = m.Observed
	if err := os.Mkdir(filepath.Join(dir, right), 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(filepath.Join(dir, right, "evidence.json"), saved); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMMITKIN_MIGRATIONS", dir)
	code, out, _ := cliOutput(t, "migrate", "compare", report.Run.ID, right)
	if code != 0 || !strings.Contains(out, `"changed_inputs":{"scenario"`) || !strings.Contains(out, "9007199254740992") || !strings.Contains(out, "9007199254740993") {
		t.Fatal(code, out)
	}
	data, err := json.Marshal(saved.Control.Observed)
	if err != nil || string(data) != `{"order":{"ids":[9007199254740993],"price":1.0000000000000001}}` {
		t.Fatal(string(data), err)
	}
}

func TestMigrationCompareActualModels(t *testing.T) {
	store := t.TempDir()
	t.Setenv("COMMITKIN_MIGRATIONS", store)
	left, right := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for i, id := range []string{left, right} {
		dir := filepath.Join(store, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		r := migrationReport{Run: migrationRun{Version: 1, ID: id, Agent: "codex", Scenario: migrationScenario{Model: "requested"}},
			Attempts: []migrationAttempt{{Condition: "original", Model: "first"}, {Condition: "revised", Model: []string{"first", "second"}[i]}, {Condition: "original"}}}
		if err := saveJSON(filepath.Join(dir, "evidence.json"), r); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := cliOutput(t, "migrate", "compare", left, right)
	var result struct {
		Changes       map[string]json.RawMessage `json:"changed_inputs"`
		Before, After map[string]migrationTotals
	}
	if code != 0 || json.Unmarshal([]byte(out), &result) != nil || len(result.Changes) != 1 ||
		string(result.Changes["actual_models"]) != `[{"original":["first",null],"revised":["first"]},{"original":["first",null],"revised":["second"]}]` {
		t.Fatal(code, out)
	}
	original := result.Before["original"].ActualModels
	revised := result.After["revised"].ActualModels
	if len(original) != 2 || original[1] != nil || len(revised) != 1 || revised[0] == nil || *revised[0] != "second" {
		t.Fatal(out)
	}
}

func TestMigrationReplayPlatform(t *testing.T) {
	store := t.TempDir()
	id := strings.Repeat("c", 32)
	dir := filepath.Join(store, id)
	base, target := migrationFixture("1.0.0"), migrationFixture("2.0.0")
	const rules = ".cursor/rules/format.mdc"
	base[rules] = regularFile([]byte("original"))
	target[rules] = base[rules]
	run := migrationRun{ID: id, Version: 1, Scenario: migrationScenario{Package: "library", To: "2.0.0"},
		Platform: "linux/amd64", Image: "sha256:" + strings.Repeat("d", 64), Source: base.digest(), Target: target.digest(), Probe: checksum(nil)}
	a := migrationAttempt{ID: id + "-01", Source: target.digest(), Patch: checksum(nil)}
	r := migrationReport{Run: run, Baselines: make([]measurement, 2), Control: &measurement{}, Attempts: []migrationAttempt{a}}
	for name, files := range map[string]tree{"base": base, "target": target, a.ID + "/submission": target, ".": {"probe.ts": {}, a.ID + "/change.patch": {}}} {
		if err := files.write(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for path, record := range map[string]any{"run.json": run, "evidence.json": r, a.ID + "/attempt.json": a} {
		if err := saveJSON(filepath.Join(dir, path), record); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", store+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_DEFAULT_PLATFORM", "linux/arm64")
	t.Setenv("IMAGE_ID", run.Image)
	t.Setenv("CALLS", filepath.Join(store, "calls"))
	script := `#!/bin/sh
echo "$@" >> "$CALLS"
case "$1" in
  image) echo "{\"Id\":\"$IMAGE_ID\",\"Os\":\"linux\",\"Architecture\":\"$ARCH\"}" ;;
  run) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(store, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARCH", "arm64")
	_, err := replayMigration(t.Context(), store, a.ID)
	calls, _ := os.ReadFile(os.Getenv("CALLS"))
	if err == nil || !strings.Contains(err.Error(), "platform") || !strings.Contains(string(calls), "--platform=linux/amd64") || strings.Contains(string(calls), "volume create") {
		t.Fatal(err, string(calls))
	}
	t.Setenv("ARCH", "amd64")
	_, err = replayMigration(t.Context(), store, a.ID)
	calls, _ = os.ReadFile(os.Getenv("CALLS"))
	if err == nil || !strings.Contains(string(calls), "run --pull=never --platform=linux/amd64") {
		t.Fatal(err, string(calls))
	}
	if err := os.WriteFile(filepath.Join(dir, a.ID, "submission", rules), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := replayMigration(t.Context(), store, a.ID); err == nil || !strings.Contains(err.Error(), "frozen migration inputs changed") {
		t.Fatal(err)
	}
}
