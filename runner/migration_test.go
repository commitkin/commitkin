package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func migrationFixture(v string) tree {
	return tree{
		manifestFile: regularFile([]byte(fmt.Sprintf(`{"dependencies":{"library":"%s"},"scripts":{"test":"vitest run"}}`, v))),
		lockFile:     regularFile([]byte(fmt.Sprintf(`{"lockfileVersion":3,"packages":{"":{},"node_modules/library":{"version":"%[1]s","integrity":"sha512-data","resolved":"https://registry.npmjs.org/library/-/library-%[1]s.tgz"}}}`, v))),
		"src/app.ts": regularFile([]byte("old")), "custom.ts": regularFile([]byte("assert")), "test/unit.ts": regularFile([]byte("expect")), "vitest.config.ts": regularFile([]byte("setup")),
	}
}

func TestMigrationTransition(t *testing.T) {
	base, target := migrationFixture("1.0.0"), migrationFixture("2.0.0")
	s := migrationScenario{Package: "library", To: "2.0.0", Vitest: []string{"custom.ts"}}
	if changes, err := s.transition(base, target); err != nil || len(changes) != 1 {
		t.Fatal(changes, err)
	}
	if _, _, err := s.inspect(base, target, base); err == nil {
		t.Fatal("wrong version accepted")
	}
	for _, edit := range [][3]string{
		{manifestFile, "vitest run", "true"}, {manifestFile, `"library":`, `"other":"1","library":`},
		{lockFile, "registry.npmjs.org", "other.invalid"}, {lockFile, "node_modules/library", "node_modules/alias"},
		{lockFile, `"packages":{`, `"packages":{"node_modules/alias":{"name":"library","inBundle":true},`},
	} {
		bad := maps.Clone(target)
		bad[edit[0]] = regularFile(bytes.ReplaceAll(bad[edit[0]].data, []byte(edit[1]), []byte(edit[2])))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("approved %v", edit)
		}
		if clean, _, _ := s.inspect(base, target, bad); clean != nil {
			t.Errorf("installed unapproved inputs %v", edit)
		}
	}
	bad := maps.Clone(target)
	bad["src/app.ts"] = regularFile([]byte("upgraded"))
	bad["vitest.config.ts"] = regularFile([]byte("skip"))
	delete(bad, "test/unit.ts")
	bad["custom.ts"] = regularFile([]byte("weaker"))
	clean, review, err := s.inspect(base, target, bad)
	if err != nil || len(review) != 3 || string(clean["src/app.ts"].data) != "upgraded" || string(clean["test/unit.ts"].data) != "expect" || string(clean["custom.ts"].data) != "assert" || string(clean["vitest.config.ts"].data) != "setup" {
		t.Fatal(review, err)
	}
}

func TestMigrationWorkflowIntegrity(t *testing.T) {
	expected := observations{"turn": 42}
	base := measurement{Passed: []string{"a", "b"}, Observed: expected}
	for _, test := range []struct {
		want string
		m    measurement
	}{
		{"verified", base},
		{"behavior_changed", measurement{Passed: base.Passed, Observed: observations{"turn": 41}}},
		{"inconclusive", measurement{Passed: base.Passed}},
		{"review_required", measurement{Passed: []string{"a", "c"}, Observed: expected}},
		{"review_required", measurement{Passed: base.Passed, Skipped: 1, Observed: expected}},
		{"review_required", measurement{Passed: base.Passed, Assertions: 1, Observed: expected}},
		{"review_required", measurement{Passed: base.Passed, Review: []string{"fixture"}, Observed: expected}},
		{"migration_failed", measurement{Failures: []string{"unit"}, Observed: expected}},
	} {
		test.m.grade(expected, &base)
		if test.m.Verdict != test.want {
			t.Errorf("%+v want %s", test.m, test.want)
		}
	}
	for _, data := range []string{`{}`, `{"success":true,"numPassedTests":1,"numTotalTests":1}`, `{"success":true,"testResults":[{"assertionResults":[{"status":"passed"}]}]}`} {
		var m measurement
		if m.recordSuite([]byte(data)) == nil {
			t.Error("accepted incomplete evidence", data)
		}
	}
}

func TestMigrationInitAndConsent(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	loginHome(t)
	t.Setenv("COMMITKIN_MIGRATIONS", filepath.Join(root, "results"))
	if err := migrationFixture("1.0.0").write(root); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := cliOutput(t, "migrate", "init", "--package", "library", "--to", "2.0.0")
	var s migrationScenario
	if code != 0 || json.Unmarshal([]byte(out), &s) != nil || !revisionPattern.MatchString(s.Revision) || s.Probe != "workflow.spec.ts" || s.Image != "node:24-bookworm" || s.Ecosystem != "npm" {
		t.Fatal(code, out)
	}
	s.Expected = observations{"workflow": true}
	s.Vitest = []string{"custom.ts"}
	if err := saveJSON("migration.json", s); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--package", "library", "--to", "2.0.0"},
		{"run", "--agent", "codex"},
		{"run", "--upgrade-only", "--agent", "codex", "--allow-ai"},
		{"run", "--upgrade-only", "--reference", s.Revision},
		{"run", "--upgrade-only", "--variation", "extra.md"},
		{"run", "--upgrade-only", "--attempts", "2"},
		{"run", "--allow-ai"},
		{"run", "--agent", "codex", "--allow-ai", "--attempts", "0"},
		{"run", "--reference", s.Revision, "--allow-ai"},
		{"report", "../outside"}, {"verify", "../outside"},
	} {
		code, out, _ := cliOutput(t, append([]string{"migrate"}, args...)...)
		if code != 2 || !json.Valid([]byte(out)) {
			t.Fatal(args, code, out)
		}
	}
	if _, err := os.Stat("results"); !os.IsNotExist(err) {
		t.Fatal("ran without authorization")
	}
}

func TestMigrationReportWithPartialObservations(t *testing.T) {
	expected := observations{"empty": nil, "missing": false, "value": 1}
	baseline := measurement{Verdict: "verified", Observed: expected}
	report := migrationReport{
		HTML:      filepath.Join(t.TempDir(), "report.html"),
		Run:       migrationRun{Scenario: migrationScenario{Expected: expected, Typecheck: true}},
		Baselines: []measurement{baseline, baseline},
		Control:   &measurement{Verdict: "inconclusive", Observed: observations{"empty": nil, "value": 2}},
	}
	if err := report.render(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(report.HTML)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Upgrade-only type check · No result recorded",
		"<td>Matched</td>", "<td>Unknown</td>", "<td>Changed</td>",
		"<pre>Unknown</pre>", "<pre>2</pre>",
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s in workflow report", want)
		}
	}
	if bytes.Count(data, []byte("<pre>null</pre>")) != 2 {
		t.Error("expected both the original and upgrade-only null observations")
	}
}

func TestMigrationReportUsesAppTokens(t *testing.T) {
	report := migrationReport{HTML: filepath.Join(t.TempDir(), "report.html")}
	if err := report.render(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(report.HTML)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := os.ReadFile("../app/assets/stylesheets/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, tokens) {
		t.Error("offline report is missing current design tokens, run go generate in runner")
	}
}

func TestMigrationReportHandlesOptionalAgentHistory(t *testing.T) {
	dir := t.TempDir()
	id := strings.Repeat("a", 32) + "-01"
	report := migrationReport{
		HTML:     filepath.Join(dir, "report.html"),
		Run:      migrationRun{Agent: "codex"},
		Attempts: []migrationAttempt{{ID: id, Patch: checksum(nil)}},
	}
	if err := (tree{id + "/change.patch": {}}).write(dir); err != nil {
		t.Fatal(err)
	}
	if err := report.render(); err != nil {
		t.Fatalf("missing optional agent history prevented rendering: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, id, "events.jsonl"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := report.renderTo(filepath.Join(dir, "copy.html")); err == nil || !strings.Contains(err.Error(), "events.jsonl") {
		t.Errorf("expected an agent history read error, got %v", err)
	}
}

func TestMigrationReportAndReplay(t *testing.T) {
	store := t.TempDir()
	t.Setenv("COMMITKIN_MIGRATIONS", store)
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, id := range []string{a, b} {
		path := filepath.Join(store, id)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		r := migrationReport{Run: migrationRun{Version: 1, ID: id, Agent: "codex", Created: time.Now().UTC(), Scenario: migrationScenario{Expected: observations{"turn": float64(2)}, Package: "<script>"}, Guidance: map[string]string{"guide": id}}, Verdict: "behavior_changed", HTML: filepath.Join(path, "report.html")}
		baseline := measurement{Verdict: "verified", Observed: r.Run.Scenario.Expected}
		r.Baselines = []measurement{baseline, baseline}
		r.Control = &baseline
		attempt := migrationAttempt{ID: id + "-01", Patch: checksum(nil), Condition: "original", Evidence: measurement{Verdict: "behavior_changed", Changed: []string{"turn"}, Observed: observations{"turn": float64(1)}}}
		r.Attempts = []migrationAttempt{attempt}
		if err := saveJSON(filepath.Join(path, "evidence.json"), r); err != nil {
			t.Fatal(err)
		}
		events := tree{attempt.ID + "/change.patch": {}, attempt.ID + "/events.jsonl": regularFile([]byte(`{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"<script>agent summary</script>"}}`))}
		if err := events.write(path); err != nil {
			t.Fatal(err)
		}
		if err := r.render(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(r.HTML)
		if err != nil || bytes.Contains(data, []byte("<script>")) || !bytes.Contains(data, []byte("0 / 1")) || !bytes.Contains(data, []byte("agent summary")) {
			t.Fatal(err, string(data))
		}
		if code, out, _ := cliOutput(t, "migrate", "report", id, "--human"); code != 1 || !strings.Contains(out, "behavior_changed") {
			t.Fatal(code, out)
		}
		copyPath := filepath.Join(path, "export.html")
		if code, out, _ := cliOutput(t, "migrate", "report", "--html", copyPath, id); code != 1 {
			t.Fatal(code, out)
		}
		if exported, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(exported, data) {
			t.Fatal("HTML copy changed")
		}
		if code, _, _ := cliOutput(t, "migrate", "report", "--html", copyPath, id); code != 2 {
			t.Fatal("overwrote an existing report")
		}
		input := tree{"probe.ts": regularFile([]byte("changed")), "base/a": {}, "target/b": {}, attempt.ID + "/submission/c": {}, attempt.ID + "/change.patch": {}}
		if err := input.write(path); err != nil {
			t.Fatal(err)
		}
		if err := saveJSON(filepath.Join(path, "run.json"), r.Run); err != nil {
			t.Fatal(err)
		}
		if _, err := replayMigration(t.Context(), store, attempt.ID); err == nil || !strings.Contains(err.Error(), "inputs changed") {
			t.Error(err)
		}
	}
	code, out, _ := cliOutput(t, "migrate", "compare", a, b)
	if code != 0 || !strings.Contains(out, `"changed_inputs":{"guidance_sha256"`) {
		t.Fatal(code, out)
	}
}

func TestMigrationCodexWorkspace(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	stub := `#!/bin/sh
test ! -e .git && test ! -e probe.ts && test -z "$COMMITKIN_TEST_SECRET" || exit 4
test -f .commitkin-target/guide && test ! -f .commitkin-target/variation.md || exit 5
cp .commitkin-target/package*.json .
echo migrated > src/app.ts
echo '{"type":"turn.completed","usage":{"input_tokens":10}}'
`
	if err := os.WriteFile(bin, []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("COMMITKIN_TEST_SECRET", "private")
	base := migrationFixture("1.0.0")
	base[".cursor/rules/format.mdc"] = regularFile([]byte("original"))
	target := migrationFixture("2.0.0")
	original := base.digest()
	a := migrationAttempt{Condition: "original"}
	run := migrationRun{Scenario: migrationScenario{Model: "example"}}
	files := tree{"guide": {}, "variation.md": {}}
	out, err := a.codex(t.Context(), run, dir, base, target, files)
	if err != nil || base.digest() != original || string(out["src/app.ts"].data) != "migrated\n" || !reflect.DeepEqual(out[manifestFile], target[manifestFile]) || len(a.Usage) == 0 {
		t.Fatal(err, a)
	}
	if err = os.WriteFile(bin, []byte("#!/bin/sh\necho partial > custom.ts\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	partial, err := a.codex(t.Context(), run, dir, base, target, files)
	if err == nil || string(partial["custom.ts"].data) != "partial\n" {
		t.Fatal("lost failed attempt")
	}
	for _, name := range []string{".cursor/rules/format.mdc", ".cursor/rules/new.mdc"} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho changed > "+name+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := a.codex(t.Context(), run, dir, base, target, files); err == nil || !strings.Contains(err.Error(), "unsupported submission path") {
			t.Fatal(name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = a.codex(ctx, run, dir, base, target, files); err == nil {
		t.Fatal("cancelled run succeeded")
	}
}

func TestMigrationWorkspaceBoundaries(t *testing.T) {
	for _, p := range []string{"../probe.ts", "/tmp/foo", ".codex/config.toml", ".env.local", ".npmrc", "src/node_modules/a", ".git/config"} {
		if safeSource(p) || safeMigrationSource(p) {
			t.Error(p)
		}
	}
	root := t.TempDir()
	if err := os.Symlink("elsewhere", filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkspace(root); err == nil {
		t.Fatal("followed link")
	}
}

func TestMigrationConsumerSelection(t *testing.T) {
	producer, app := t.TempDir(), t.TempDir()
	t.Chdir(producer)
	if err := migrationFixture("1.0.0").write(app); err != nil {
		t.Fatal(err)
	}
	for dir, name := range map[string]string{producer: "sdk", app: "app"} {
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/" + name + ".git"}, {"add", "."}, {"commit", "-qm", "base", "--allow-empty"}} {
			if _, err := git(t.Context(), dir, nil, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if req.Method != "GET" || req.URL.Path != "/api/cli/consumers" || q.Get("producer") != "acme/sdk" || q.Get("consumer") != "acme/app" || req.Header.Get("Authorization") != "Bearer "+testLoginToken {
			t.Error("unexpected discovery request")
		}
		fmt.Fprint(w, `{"ecosystem":"npm","package":"library","manifest":"package.json","consumers":[{"repository":"acme/app","lockfile":"package-lock.json","framework":"vitest","command":["npm","test"]}]}`)
	}))
	defer api.Close()
	saveTestLogin(t, api.URL)
	for _, dir := range []string{producer, app} {
		code, out, _ := cliOutput(t, "migrate", "init", "--app", dir, "--consumer", "acme/app", "--to", "2.0.0")
		if dir == producer {
			if code != 2 || !strings.Contains(out, "selected consumer checkout") {
				t.Fatal(code, out)
			}
			continue
		}
		var s migrationScenario
		if code != 0 || json.Unmarshal([]byte(out), &s) != nil || s.Repository != "acme/app" || s.Package != "library" {
			t.Fatal(code, out)
		}
	}
}

func TestMigrationOriginalSuites(t *testing.T) {
	data := []byte(`{"numPassedTests":1,"numTotalTests":1,"success":true,"testResults":[{"name":"/work/foo.test.ts","assertionResults":[{"fullName":"foo","status":"passed"}]}]}`)
	var m measurement
	if err := m.recordSuite(data, "foo.test.ts"); err != nil {
		t.Fatal(err)
	}
	for _, selected := range [][]string{{"foo.test.ts", "bar.test.ts"}, {"other.test.ts"}} {
		var incomplete measurement
		if err := incomplete.recordSuite(data, selected...); err == nil {
			t.Error("accepted missing or substituted suite")
		}
	}
}

func TestMigrationUnrelatedLockfileDrift(t *testing.T) {
	base, target := migrationFixture("1.0.0"), migrationFixture("2.0.0")
	for _, files := range []tree{base, target} {
		files[manifestFile] = regularFile(bytes.Replace(files[manifestFile].data, []byte(`"library":`), []byte(`"other":"^1","library":`), 1))
		files[lockFile] = regularFile(bytes.Replace(files[lockFile].data, []byte(`"packages":{`), []byte(`"packages":{"node_modules/other":{"version":"1.0.0","resolved":"https://registry.npmjs.org/other/-/other-1.0.0.tgz","integrity":"sha512-info"},`), 1))
	}
	target[lockFile] = regularFile(bytes.ReplaceAll(target[lockFile].data, []byte("1.0.0"), []byte("1.0.1")))
	s := migrationScenario{Package: "library", To: "2.0.0"}
	if _, err := s.transition(base, target); err == nil || !strings.Contains(err.Error(), "unrelated direct dependency") {
		t.Fatal(err)
	}
}

func TestMigrationTypeCheck(t *testing.T) {
	expected := observations{"turn": true}
	for _, tc := range []struct{ output, want string }{
		{"Version 5.9.3\nexit 0\n", "verified"},
		{"Version 5.9.3\nsrc/a.ts(1,1): error TS2322: incompatible\nexit 2\n", "migration_failed"},
		{"Version 5.9.3\nexit 137\n", "inconclusive"},
		{"exit 0\n", "inconclusive"},
	} {
		types, err := readTypeCheck(tc.output)
		m := measurement{Types: types, Observed: expected, Verdict: "inconclusive"}
		if err == nil {
			m.grade(expected, nil)
		}
		if m.Verdict != tc.want {
			t.Errorf("got %s for %q", m.Verdict, tc.output)
		}
	}
}

func TestMigrationExecutableSnapshot(t *testing.T) {
	root := t.TempDir()
	base := migrationFixture("1.0.0")
	base[".gitattributes"] = regularFile([]byte("test/hidden.spec.ts export-ignore\nsrc/app.ts export-subst\n"))
	base["test/hidden.spec.ts"] = regularFile([]byte("original"))
	base["src/app.ts"] = regularFile([]byte(`const commit = "$Format:%H$"`))
	base["file with spaces"] = regularFile([]byte{0, '\n', 255})
	base["test/run"] = sourceFile{[]byte("#!/bin/sh\necho ready\n"), true}
	if err := base.write(root); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "script"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	rev, err := git(t.Context(), root, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := readMigrationSource(t.Context(), root, strings.TrimSpace(string(rev)))
	if err != nil || snapshot.digest() != base.digest() {
		t.Fatal("snapshot differs from committed files or modes", err)
	}
	if tests := (migrationScenario{}).discoveredTests(snapshot); !reflect.DeepEqual(tests, []string{"test/hidden.spec.ts"}) {
		t.Fatal("export-ignore hid a test", tests)
	}
	dir := t.TempDir()
	if err := snapshot.write(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test/run")
	if out, err := exec.Command(path).Output(); err != nil || string(out) != "ready\n" {
		t.Fatal(err, string(out))
	}
	frozen, err := readWorkspace(dir)
	if err != nil || frozen.digest() != snapshot.digest() {
		t.Fatal("snapshot changed", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := readWorkspace(dir)
	if err != nil || changed.digest() == snapshot.digest() {
		t.Fatal("mode-only edit missed", err)
	}
	clean, review, err := (migrationScenario{}).inspect(snapshot, snapshot, changed)
	if err != nil || len(review) != 1 || review[0] != "test/run" || !clean["test/run"].executable {
		t.Fatal(review, err)
	}
	patch, err := migrationDiff(t.Context(), root, snapshot, changed)
	if err != nil || !bytes.Contains(patch, []byte("old mode 100755\nnew mode 100644")) {
		t.Fatal(string(patch), err)
	}
}

func TestMigrationReferencePreservesProtectedFixtureEdits(t *testing.T) {
	base := migrationFixture("1.0.0")
	root := releaseCheckout(t, base)
	const fixture = "test/fixtures/client.pem"
	if err := (tree{fixture: regularFile([]byte("fixture"))}).write(root); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", "-f", fixture)
	mustGit(t, root, "commit", "-qm", "add fixture")
	ref, err := readMigrationSource(t.Context(), root, strings.TrimSpace(mustGit(t, root, "rev-parse", "HEAD")))
	if err != nil {
		t.Fatal(err)
	}
	clean, review, err := (migrationScenario{}).inspect(base, base, ref)
	if _, kept := clean[fixture]; err != nil || kept || !reflect.DeepEqual(review, []string{fixture}) {
		t.Fatal(review, err)
	}
}
