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
	"strings"
	"testing"
)

func TestReleaseSelection(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	t.Setenv("COMMITKIN_TOKEN", "")
	cmd := []string{"migrate", "release", "init", "--package", "library", "--to", "2.0.0", "--app", "one=checkout", "--scenario", "one=scenario.json", "--app", "two=other"}
	code, out, _ := cliOutput(t, cmd...)
	var c releaseConfig
	if code != 0 || loadJSON("release.json", &c) != nil || len(c.Apps) != 2 || !filepath.IsAbs(c.Apps[0].Scenario) || c.Apps[1].Scenario != "" {
		t.Fatal(code, out)
	}
	for _, args := range [][]string{
		cmd,
		{"migrate", "release", "report", "../other"},
		{"migrate", "release", "init", "--config", "other.json", "--package", "library", "--to", "latest"},
		{"migrate", "release", "run", "--agent", "codex"},
	} {
		if code, _, _ := cliOutput(t, args...); code != 2 {
			t.Fatal(args, code)
		}
	}
	c.Apps[1].Name = "ONE"
	if err := saveJSON("release.json", c); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := cliOutput(t, "migrate", "release", "run"); code != 2 || !strings.Contains(out, "unique nonempty application names") {
		t.Fatal(code, out)
	}
}

func TestReleaseDiscovery(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/lib.git"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("producer") != "acme/lib" || r.URL.Query().Get("include_gaps") != "true" {
			t.Error(r.URL)
		}
		fmt.Fprint(w, `{"ecosystem":"npm","package":"library","manifest":"package.json","consumers":[{"repository":"acme/shop","lockfile":"package-lock.json","framework":"vitest","command":["npm","test"]}],"gaps":[{"repository":"acme/shop","lockfile":"example/package-lock.json","reason":"discovered"},{"repository":"acme/demo","lockfile":"package-lock.json","reason":"discovered"}]}`)
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "test")
	code, out, _ := cliOutput(t, "migrate", "release", "init", "--package", "library", "--to", "2.0.0", "--discover", "--app", "acme/shop=.")
	if code != 0 {
		t.Fatal(out)
	}
	code, out, _ = cliOutput(t, "migrate", "release", "run")
	var r releaseReport
	if code != 2 || json.Unmarshal([]byte(out), &r) != nil || len(r.Results) != 2 || r.Counts["not_configured"] != 1 || r.Counts["unsupported_configuration"] != 1 || r.Counts["verified"] != 0 {
		t.Fatal(code, out)
	}
}

func runRelease(t *testing.T, ctx context.Context, dir string, c releaseConfig, want int) releaseReport {
	t.Helper()
	path := filepath.Join(dir, "release.json")
	if err := saveJSON(path, c); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := cliOutputContext(t, ctx, "migrate", "release", "run", "--config", path)
	var r releaseReport
	if code != want || json.Unmarshal([]byte(out), &r) != nil || r.ID == "" || len(r.Results) != len(c.Apps) {
		t.Fatal(code, out, stderr)
	}
	return r
}

func TestReleaseReportAndComparison(t *testing.T) {
	store := t.TempDir()
	t.Setenv("COMMITKIN_MIGRATIONS", store)
	dir := t.TempDir()
	c := releaseConfig{Version: 1, Ecosystem: "npm", Package: "library", To: "2.0.0", Apps: []releaseApp{
		{Name: "<script>", App: "checkout", Scenario: "scenario.json"}, {Name: "second"},
	}}
	if err := saveJSON(filepath.Join(dir, "scenario.json"), migrationScenario{Package: "other", To: c.To}); err != nil {
		t.Fatal(err)
	}
	r := runRelease(t, t.Context(), dir, c, 2)
	if r.Results[0].Status != "unsupported_configuration" || !strings.Contains(r.Results[0].Reason, "does not match") || r.Results[1].Status != "not_configured" {
		t.Fatal(r)
	}
	html, err := os.ReadFile(r.HTML)
	if err != nil || bytes.Contains(html, []byte("<script>")) || !bytes.Contains(html, []byte("&lt;script&gt;")) {
		t.Fatal("unsafe release report", err)
	}
	if !bytes.Contains(html, []byte("0 of 2 applications verified")) || !bytes.Contains(html, []byte("Scenario does not match")) {
		t.Fatal("missing application results")
	}
	if code, out, _ := cliOutput(t, "migrate", "release", "report", r.ID, "--human"); code != 2 || !strings.Contains(out, "library → 2.0.0 · inconclusive") {
		t.Fatal(code, out)
	}
	for _, path := range []string{r.HTML, filepath.Join(filepath.Dir(r.HTML), "release.json")} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("public evidence", path)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.Apps[1].Name = "added"
	other := runRelease(t, ctx, dir, c, 2)
	if other.Counts["not_run"] != 2 || other.Verdict != "inconclusive" {
		t.Fatal(other)
	}
	code, out, _ := cliOutput(t, "migrate", "release", "compare", r.ID, other.ID)
	var diff struct{ Applications map[string]releaseDifference }
	if code != 0 || json.Unmarshal([]byte(out), &diff) != nil || len(diff.Applications) != 3 || diff.Applications["added"].Before != nil || diff.Applications["second"].After != nil {
		t.Fatal(code, out)
	}
}

func TestReleaseVerdicts(t *testing.T) {
	store := t.TempDir()
	t.Setenv("COMMITKIN_MIGRATIONS", store)
	c := releaseConfig{Version: 1, Ecosystem: "npm", Package: "library", To: "2.0.0", Apps: []releaseApp{{Name: "a"}, {Name: "b"}}}
	r := releaseReport{Version: 1, ID: strings.Repeat("a", 32), Config: c, Results: []releaseResult{
		{Name: "a", Status: "verified"}, {Name: "b"},
	}}
	dir := filepath.Join(store, "releases", r.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]int{"verified": 0, "behavior_changed": 1, "migration_failed": 1, "dependency_conflict": 2, "setup_failed": 2, "not_run": 2, "baseline_failed": 2, "review_required": 2} {
		r.Results[1].Status = status
		if err := saveJSON(filepath.Join(dir, "release.json"), r); err != nil {
			t.Fatal(err)
		}
		code, out, _ := cliOutput(t, "migrate", "release", "report", r.ID)
		counts := map[string]int{"verified": 1}
		counts[status]++
		var saved releaseReport
		if code != want || json.Unmarshal([]byte(out), &saved) != nil || !maps.Equal(saved.Counts, counts) || saved.Results[0].Status != "verified" {
			t.Fatal(code, out)
		}
	}
}

func releaseCheckout(t *testing.T, files tree) string {
	t.Helper()
	dir := t.TempDir()
	if err := files.write(dir); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), dir, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func inspectRelease(t *testing.T, checkout, ecosystem, pkg, target string) releaseResult {
	t.Helper()
	c := releaseConfig{Version: 1, Ecosystem: ecosystem, Package: pkg, To: target, Apps: []releaseApp{{Name: "app", App: checkout}}}
	return runRelease(t, t.Context(), t.TempDir(), c, 2).Results[0]
}

func TestReleaseShrinkwrap(t *testing.T) {
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	files := migrationFixture("1.0.0")
	files[shrinkwrapFile] = files[lockFile]
	row := inspectRelease(t, releaseCheckout(t, files), "npm", "library", "2.0.0")
	if row.Status != "unsupported_configuration" || !strings.Contains(row.Reason, shrinkwrapFile) {
		t.Fatal(row)
	}
}

func TestReleaseDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_RELEASE") != "1" {
		t.Skip("set COMMITKIN_RELEASE=1 for Docker and package registry access")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	t.Setenv("COMMITKIN_TOKEN", "")
	t.Run("npm direct and peer requirements", func(t *testing.T) {
		files := migrationFixture("1.0.0")
		files[lockFile] = regularFile([]byte(`{"lockfileVersion":3,"packages":{"node_modules/library":{"version":"1.0.0"},"node_modules/plugin":{"version":"1","peerDependencies":{"library":"^1"}}}}`))
		npm := releaseCheckout(t, files)
		row := inspectRelease(t, npm, "npm", "library", "2.0.0")
		if row.Status != "dependency_conflict" || row.From != "1.0.0" || len(row.Blockers) != 2 || row.Blockers[1].Kind != "peer" {
			t.Fatal(row)
		}
		if row = inspectRelease(t, npm, "npm", "library", "1.0.0"); row.Status != "not_configured" || len(row.Blockers) != 0 {
			t.Fatal(row)
		}
	})
	t.Run("Rack upgrade and pinned application", func(t *testing.T) {
		config := filepath.Join(t.TempDir(), "release.json")
		setup := exec.CommandContext(t.Context(), "testdata/migration/rack/prepare")
		setup.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
		output, err := setup.Output()
		if err != nil {
			t.Fatal(err)
		}
		dir := strings.TrimSpace(string(output))
		app := filepath.Join(dir, "app")
		scenario := filepath.Join(dir, "scenario.json")
		// The example leaves HEAD on the repaired revision. Inspect the original lock.
		if _, err := git(t.Context(), app, nil, "checkout", "--detach", "HEAD^"); err != nil {
			t.Fatal(err)
		}
		code, out, _ := cliOutput(t, "migrate", "release", "init", "--config", config,
			"--ecosystem", "rubygems", "--package", "rack", "--to", "3.2.9",
			"--app", "missing=missing", "--app", "pinned="+app,
			"--app", "exporter="+app, "--scenario", "exporter="+scenario)
		if code != 0 {
			t.Fatal(out)
		}
		code, out, _ = cliOutput(t, "migrate", "release", "run", "--config", config)
		var r releaseReport
		want := map[string]int{"unsupported_configuration": 1, "dependency_conflict": 1, "behavior_changed": 1}
		if code != 1 || json.Unmarshal([]byte(out), &r) != nil || !maps.Equal(r.Counts, want) || r.Results[2].Passed != 1 {
			t.Fatal(code, out)
		}
		code, out, _ = cliOutput(t, "migrate", "report", r.Results[2].RunID)
		var report migrationReport
		if code != 1 || json.Unmarshal([]byte(out), &report) != nil ||
			report.Run.Agent != "upgrade_only" || report.Run.Count != 0 || len(report.Attempts) != 0 ||
			len(report.Baselines) != 2 || report.Control == nil || report.Verdict != report.Control.Verdict {
			t.Fatal(code, out)
		}
		html, err := os.ReadFile(r.HTML)
		if err != nil || !bytes.Contains(html, []byte(`href="../../`+report.Run.ID+`/report.html"`)) || !bytes.Contains(html, []byte("1 test passed")) {
			t.Fatal("missing upgrade evidence or report link", err)
		}
		html, err = os.ReadFile(report.HTML)
		if err != nil || !bytes.Contains(html, []byte("commitkin migrate run --upgrade-only")) || bytes.Contains(html, []byte("<h2>Attempts</h2>")) {
			t.Fatal("incorrect upgrade-only instructions", err)
		}
	})
	t.Run("Nokogiri transitive requirement", func(t *testing.T) {
		lock := `GEM
  remote: https://rubygems.org/
  specs:
    icons (0.11.0)
      nokogiri (~> 1.16, >= 1.16.4)
    nokogiri (1.19.7)
    nokogiri (1.19.7-arm64-darwin)

PLATFORMS
  ruby
  arm64-darwin

DEPENDENCIES
  icons
`
		ruby := releaseCheckout(t, tree{"Gemfile.lock": regularFile([]byte(lock)), "Gemfile": regularFile([]byte("raise 'never evaluate the Gemfile'"))})
		row := inspectRelease(t, ruby, "rubygems", "nokogiri", "2026.12.31")
		if row.Status != "additional_upgrades_required" || row.From != "1.19.7" || len(row.Blockers) != 1 || row.Blockers[0].Parent != "icons-0.11.0" {
			t.Fatal(row)
		}
	})
}
