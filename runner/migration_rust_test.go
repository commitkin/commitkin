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

func rustFixture(t *testing.T, version string) tree {
	t.Helper()
	lock, err := os.ReadFile("../script/migration/unicode-width/" + version + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`[package]
name="badge"
version="0.1.0"
edition="2021"
[dependencies]
unicode-width="=%s"
`, version)
	return tree{"Cargo.toml": regularFile([]byte(manifest)), "Cargo.lock": regularFile(lock),
		"src/lib.rs": {}, "tests/labels.rs": regularFile([]byte("original")), "tests/common/mod.rs": {}}
}

func TestRustMigrationInit(t *testing.T) {
	root := t.TempDir()
	if err := rustFixture(t, "0.1.11").write(root); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/demo/badge.git"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ecosystem":"rust","package":"unicode-width","manifest":"Cargo.toml","consumers":[{"repository":"demo/badge","lockfile":"Cargo.lock","command":["cargo","test","--test","labels"]}]}`)
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "discovery")
	for i, args := range [][]string{{"--ecosystem", "rust", "--package", "unicode-width"}, {"--consumer", "demo/badge"}} {
		path := fmt.Sprintf("scenario-%d.json", i)
		code, out, _ := cliOutput(t, append([]string{"migrate", "init", "--to", "0.2.0", "--scenario", path}, args...)...)
		var s migrationScenario
		if code != 0 || loadJSON(path, &s) != nil || s.Ecosystem != "rust" || !slices.Equal(s.Cargo, []string{"tests/labels.rs"}) ||
			s.Probe != "workflow.rs" || !strings.Contains(migrationPrompt(s), "Cargo.toml and Cargo.lock") {
			t.Fatal(code, out)
		}
	}
}

func TestRustMigrationInputs(t *testing.T) {
	s := migrationScenario{Ecosystem: "rust", Package: "unicode-width", To: "0.2.0", Cargo: []string{"tests/labels.rs"}}
	base, target := rustFixture(t, "0.1.11"), rustFixture(t, s.To)
	if changes, err := s.transition(base, target); err != nil || !slices.Equal(changes, []string{"unicode-width: 0.1.11 → 0.2.0"}) {
		t.Fatal(changes, err)
	}
	for _, edit := range []struct{ file, from, to string }{
		{"Cargo.toml", "[dependencies]", "[workspace]\n[dependencies]"},
		{"Cargo.toml", "[dependencies]", "[patch.crates-io]\n[dependencies]"},
		{"Cargo.toml", "[dependencies]", "[dev-dependencies]"},
		{"Cargo.toml", `"=0.2.0"`, `{ version="0.2.0",path="../src" }`},
		{"Cargo.toml", `"=0.2.0"`, `{ version="0.2.0",features=["cjk"] }`},
		{"Cargo.toml", "[dependencies]", "[dependencies]\nother=\"1\""},
		{"Cargo.lock", "version = 4", "version = 2"},
		{"Cargo.lock", "crates.io-index", "private"},
		{"Cargo.lock", "0.2.0", "0.1.11"},
		{"Cargo.lock", "checksum = \"", "checksum = \"bad"},
	} {
		bad := maps.Clone(target)
		bad[edit.file] = regularFile(bytes.Replace(bad[edit.file].data, []byte(edit.from), []byte(edit.to), 1))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("accepted %+v", edit)
		}
	}
	for _, name := range []string{"unicode-width", "other"} {
		bad := maps.Clone(target)
		extra := fmt.Sprintf("\n[[package]]\nname=%q\nversion='1.0.0'\nsource=%q\nchecksum=%q\n", name, cratesRegistry, strings.Repeat("a", 64))
		bad["Cargo.lock"] = regularFile(append(bytes.Clone(bad["Cargo.lock"].data), extra...))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("accepted extra locked %s", name)
		}
	}
	for _, p := range []string{".cargo/config.toml", "target/output", "sub/Cargo.toml", "rust-toolchain.toml"} {
		bad := maps.Clone(base)
		bad[p] = sourceFile{}
		if _, err := s.transition(bad, target); err == nil {
			t.Error("accepted", p)
		}
	}
	for _, p := range []string{"--lib", "src/lib.rs", "tests/../x.rs", rustProbe} {
		bad := s
		bad.Cargo = []string{p}
		if bad.checkTarget() == nil {
			t.Fatal("accepted", p)
		}
	}
	edit := maps.Clone(target)
	for _, p := range []string{"tests/labels.rs", "tests/common/mod.rs", "build.rs", ".cargo/config.toml", "src/lib.rs"} {
		edit[p] = regularFile([]byte("changed"))
	}
	clean, review, err := s.inspect(base, target, edit)
	if err != nil || len(review) != 4 || string(clean["tests/labels.rs"].data) != "original" || string(clean["src/lib.rs"].data) != "changed" || safeSource(rustProbe) {
		t.Fatal(review, err)
	}
}

func TestRustMigrationMissingIntegrationTarget(t *testing.T) {
	s := migrationScenario{Ecosystem: "rust", Cargo: []string{"tests/labels.rs", "tests/other.rs"}}
	run := func(string, ...string) ([]byte, error) {
		return []byte(`{"passed":["labels::fits"],"failures":[],"skipped":1}`), nil
	}
	if err := s.adapter().suite(s, run, &measurement{}); err == nil || !strings.Contains(err.Error(), "tests/other.rs") {
		t.Fatal(err)
	}
}

func TestMigrationUnicodeWidth(t *testing.T) {
	if os.Getenv("COMMITKIN_UNICODE_WIDTH") != "1" {
		t.Skip("set COMMITKIN_UNICODE_WIDTH=1 for Docker and crates.io access")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	setup := exec.CommandContext(t.Context(), "../script/migration/unicode-width/prepare")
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
	if r.Control.Verdict != "behavior_changed" || !slices.Equal(r.Control.Changed, []string{"joined_emoji"}) ||
		!slices.Equal(r.Control.Passed, []string{"labels::short_labels_fit"}) || r.Control.Observed["joined_emoji"] != true ||
		a.Evidence.Verdict != "verified" || a.Evidence.Installed.Version != s.To || a.Evidence.Observed["joined_emoji"] != false {
		t.Fatal(out)
	}
	html, err := os.ReadFile(r.HTML)
	if err != nil || !bytes.Contains(html, []byte("Rust "+a.Evidence.Installed.Rust+" · Cargo "+a.Evidence.Installed.Cargo)) {
		t.Fatal("missing Cargo evidence", err)
	}
	code, out, _ = cliOutput(t, "migrate", "verify", a.ID)
	var replay measurement
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || !reflect.DeepEqual(replay, a.Evidence) {
		t.Fatal(code, out)
	}
}
