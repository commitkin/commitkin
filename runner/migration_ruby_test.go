package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func rubyFixture(t *testing.T, version string) tree {
	t.Helper()
	lock, err := os.ReadFile("testdata/migration/rack/" + version + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`source "https://rubygems.org"
gem "minitest", "5.27.0"
gem 'rack', '%s'
`, version)
	return tree{"Gemfile": regularFile([]byte(manifest)), "Gemfile.lock": regularFile(lock),
		"lib/order.rb": {}, "test/order_test.rb": regularFile([]byte("original")), "test/test_helper.rb": {}}
}

func TestRubyMigrationInit(t *testing.T) {
	root := t.TempDir()
	if err := rubyFixture(t, "2.2.22").write(root); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/demo/orders.git"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ecosystem":"rubygems","package":"rack","manifest":"rack.gemspec","consumers":[{"repository":"demo/orders","lockfile":"Gemfile.lock","command":["bundle","exec","rake","test"]}]}`)
	}))
	defer api.Close()
	saveTestLogin(t, api.URL)
	for i, args := range [][]string{{"--ecosystem", "rubygems", "--package", "rack"}, {"--consumer", "demo/orders"}} {
		path := fmt.Sprintf("scenario-%d.json", i)
		code, out, _ := cliOutput(t, append([]string{"migrate", "init", "--to", "3.2.9", "--scenario", path}, args...)...)
		var s migrationScenario
		if code != 0 || loadJSON(path, &s) != nil || s.Ecosystem != "rubygems" || !slices.Equal(s.Minitest, []string{"test/order_test.rb"}) ||
			s.Probe != "workflow.rb" || !strings.Contains(migrationPrompt(s), "Gemfile and Gemfile.lock") {
			t.Fatal(code, out)
		}
	}
}

func TestRubyMigrationInputs(t *testing.T) {
	s := migrationScenario{Ecosystem: "rubygems", Package: "rack", To: "3.2.9", Minitest: []string{"test/order_test.rb"}}
	base, target := rubyFixture(t, "2.2.22"), rubyFixture(t, s.To)
	if changes, err := s.transition(base, target); err != nil || !slices.Equal(changes, []string{"rack: 2.2.22 → 3.2.9"}) {
		t.Fatal(changes, err)
	}
	if s.adapter().config().accepts(consumer{Command: []string{"bundle", "exec", "rspec"}, Lockfile: "Gemfile.lock"}) {
		t.Fatal("accepted RSpec")
	}
	for _, edit := range []struct{ file, from, to string }{
		{"Gemfile", "source", "require 'app'\nsource"},
		{"Gemfile", "rubygems.org", "example.org"},
		{"Gemfile", "'3.2.9'", "'~> 3.2'"},
		{"Gemfile", "'rack'", "'other'"},
		{"Gemfile", "'rack'", "'rack', path: "},
		{"Gemfile.lock", "GEM", "GIT"},
		{"Gemfile.lock", "rubygems.org", "example.org"},
		{"Gemfile.lock", "  ruby\n", "  PATH\n"},
		{"Gemfile.lock", "3.2.9", "3.2.8"},
		{"Gemfile.lock", "    rack (3.2.9)", "    rack (3.2.9)\n    rack (3.2.9)"},
		{"Gemfile.lock", "CHECKSUMS", ""},
		{"Gemfile.lock", "4.0.20", "4.0.21"},
		{"Gemfile.lock", "aarch64-linux", "x86_64-linux"},
		{"Gemfile.lock", "sha256=2d", "sha256=5f"},
		{"Gemfile.lock", "sha256=82", "sha256="},
	} {
		bad := maps.Clone(target)
		bad[edit.file] = regularFile(bytes.Replace(bad[edit.file].data, []byte(edit.from), []byte(edit.to), 1))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("accepted %+v", edit)
		}
	}
	for _, p := range []string{".bundle/config", "vendor/cache/rack.gem", "gems.rb", ".gemrc"} {
		bad := maps.Clone(base)
		bad[p] = sourceFile{}
		if _, err := s.transition(bad, target); err == nil {
			t.Error("accepted", p)
		}
	}
	for _, p := range []string{"test/../order_test.rb", "spec/order_spec.rb", "test/helper.rb", "lib/order_test.rb"} {
		bad := s
		bad.Minitest = []string{p}
		if bad.checkTarget() == nil {
			t.Error("accepted", p)
		}
	}
	edit := maps.Clone(target)
	for _, p := range []string{"test/order_test.rb", "test/test_helper.rb", "Rakefile", ".bundle/config", "lib/order.rb"} {
		edit[p] = regularFile([]byte("changed"))
	}
	clean, review, err := s.inspect(base, target, edit)
	if err != nil || len(review) != 4 || string(clean["test/order_test.rb"].data) != "original" || string(clean["lib/order.rb"].data) != "changed" || safeSource("commitkin_probe.rb") {
		t.Fatal(review, err)
	}
}

func TestRubyMigrationInitRejectsCommittedBundlerConfig(t *testing.T) {
	root := releaseCheckout(t, rubyFixture(t, "2.2.22"))
	t.Chdir(root)
	if err := (tree{".bundle/config": regularFile([]byte("BUNDLE_PATH: vendor/bundle\n"))}).write(root); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", "-f", ".bundle/config")
	mustGit(t, root, "commit", "-qm", "configure Bundler")
	code, out, _ := cliOutput(t, "migrate", "init", "--ecosystem", "rubygems", "--package", "rack", "--to", "3.2.9")
	if code != 2 || !strings.Contains(out, "local Bundler configuration") || fileExists("migration.json") {
		t.Fatal(code, out)
	}
}

func TestMinitestAssertionsRequireReview(t *testing.T) {
	baseline := measurement{Installed: installation{Ruby: "4.0.10"}, Passed: []string{"OrderTest#test_status"}, Assertions: 2, Observed: observations{"status": 200}}
	m := baseline
	m.Assertions--
	m.grade(baseline.Observed, &baseline)
	if m.Verdict != "review_required" || !slices.Equal(m.Review, []string{"original Minitest assertion count changed"}) {
		t.Fatal(m)
	}
}

func TestMigrationRack(t *testing.T) {
	if os.Getenv("COMMITKIN_RACK") != "1" {
		t.Skip("set COMMITKIN_RACK=1 for Docker and RubyGems.org access")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	setup := exec.CommandContext(t.Context(), "testdata/migration/rack/prepare")
	setup.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
	output, err := setup.Output()
	if err != nil {
		t.Fatal(err)
	}
	work := strings.TrimSpace(string(output))
	scenario := filepath.Join(work, "scenario.json")
	var s migrationScenario
	if err = loadJSON(scenario, &s); err != nil {
		t.Fatal(err)
	}
	code, out, _ := cliOutput(t, "migrate", "run", "--app", filepath.Join(work, "app"), "--scenario", scenario, "--reference", s.Target)
	var r migrationReport
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || len(r.Baselines) != 2 || r.Control == nil || len(r.Attempts) != 1 {
		t.Fatal(code, out)
	}
	a := r.Attempts[0]
	if r.Control.Verdict != "behavior_changed" || !slices.Equal(r.Control.Changed, []string{"order_id"}) ||
		!slices.Equal(r.Control.Passed, []string{"OrderTest#test_successful_response"}) || r.Control.Observed["order_id"] != nil || r.Control.Assertions != 1 ||
		a.Evidence.Verdict != "verified" || a.Evidence.Installed.Version != s.To || a.Evidence.Observed["order_id"] != "A123" {
		t.Fatal(out)
	}
	html, err := os.ReadFile(r.HTML)
	if err != nil || !bytes.Contains(html, []byte("Ruby "+a.Evidence.Installed.Ruby+" · Bundler "+a.Evidence.Installed.Bundler)) {
		t.Fatal("missing Bundler evidence", err)
	}
	code, out, _ = cliOutput(t, "migrate", "verify", a.ID)
	var replay measurement
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || !reflect.DeepEqual(replay, a.Evidence) {
		t.Fatal(code, out)
	}
}

func TestRubyMigrationEvidence(t *testing.T) {
	if os.Getenv("COMMITKIN_RACK") != "1" {
		t.Skip("set COMMITKIN_RACK=1 for Docker and RubyGems.org access")
	}
	ctx := localOutput(t.Context(), true)
	base := tree{"test/order_test.rb": {}}
	for _, path := range []string{"Gemfile", "Gemfile.lock"} {
		data, err := os.ReadFile("testdata/minitest-5.20/" + path)
		if err != nil {
			t.Fatal(err)
		}
		base[path] = regularFile(data)
	}
	s := migrationScenario{Ecosystem: "rubygems", Package: "rack", Expected: observations{"ok": true}}
	if err := s.configure(base); err != nil {
		t.Fatal(err)
	}
	// Minitest 5.20 predates register_plugin and requires Ruby below 4.
	s.Image = "ruby:3.4.8"
	run := migrationRun{Scenario: s}
	if err := run.resolveImage(ctx); err != nil {
		t.Fatal(err)
	}
	probe := []byte(`require "rack"
File.write("/tmp/observations.json", '{"ok":true}')`)
	lab := migrationLab{s, run.Image, run.Platform, probe, t.TempDir()}
	deps, err := lab.prepare(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer deps.close()
	const test = `require "rack"
class OrderTest < Minitest::Test
  def test_status
    assert_equal 200, 500
  end

  def test_skipped
    skip
  end
end`
	base["test/order_test.rb"] = regularFile([]byte(test))
	m := lab.measure(ctx, base, deps, nil, nil)
	if m.Verdict != "migration_failed" || len(m.Failures) != 1 || !strings.Contains(m.Failures[0], "OrderTest#test_status") || m.Skipped != 1 || m.Assertions != 1 {
		t.Fatal(m)
	}

	base["test/order_test.rb"] = regularFile([]byte(strings.Replace(test, "500", "200", 1)))
	lab.probe = []byte(`File.write("/tmp/observations.json", '{"ok":true}')`)
	m = lab.measure(ctx, base, deps, nil, nil)
	if m.Verdict != "inconclusive" || !strings.Contains(m.Reason, "Target gem was not loaded") {
		t.Fatal(m)
	}
	lab.probe = probe
	lab.scenario.Minitest = append(lab.scenario.Minitest, "test/empty_test.rb")
	base["test/empty_test.rb"] = sourceFile{}
	m = lab.measure(ctx, base, deps, nil, nil)
	if m.Verdict != "inconclusive" || !strings.Contains(m.Reason, "No Minitest results") {
		t.Fatal(m)
	}
}
