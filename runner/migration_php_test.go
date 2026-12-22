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

func phpFixture(version string) tree {
	library := func(name, v string) string {
		ref := strings.Repeat("a", 40)
		return fmt.Sprintf(`{"name":"%[1]s","version":"%[2]s","type":"library",
        "dist":{"type":"zip","url":"https://api.github.com/repos/%[1]s/zipball/%[3]s","reference":"%[3]s"},
        "source":{"type":"git","url":"https://github.com/%[1]s.git","reference":"%[3]s"}}`, name, v, ref)
	}
	return tree{
		composerManifest:    regularFile([]byte(fmt.Sprintf(`{"require":{"demo/log":"%s"},"require-dev":{"phpunit/phpunit":"^12"}}`, version))),
		composerLock:        regularFile([]byte(fmt.Sprintf(`{"packages":[%s],"packages-dev":[%s]}`, library("demo/log", version), library("phpunit/phpunit", "12.5.50")))),
		"tests/AppTest.php": regularFile([]byte("original")), "src/App.php": {},
	}
}

func TestPHPMigrationInit(t *testing.T) {
	app := t.TempDir()
	if err := phpFixture("1.0.0").write(app); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/demo/app.git"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), app, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(app)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ecosystem":"php","package":"demo/log","manifest":"composer.json","consumers":[{"repository":"demo/app","lockfile":"composer.lock","command":["php","vendor/bin/phpunit"]}]}`)
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "discovery")
	for i, args := range [][]string{{"--ecosystem", "php", "--package", "demo/log"}, {"--consumer", "demo/app"}} {
		path := fmt.Sprintf("scenario-%d.json", i)
		code, out, _ := cliOutput(t, append([]string{"migrate", "init", "--to", "2.0.0", "--scenario", path}, args...)...)
		var s migrationScenario
		if code != 0 || loadJSON(path, &s) != nil || s.Ecosystem != "php" || !slices.Equal(s.PHPUnit, []string{"tests/AppTest.php"}) || s.Probe != "WorkflowTest.php" || s.Image != composerImage {
			t.Fatal(code, out)
		}
		if !strings.Contains(migrationPrompt(s), "composer.json and composer.lock") {
			t.Fatal(migrationPrompt(s))
		}
		s.Expected = observations{"logged": true}
		opts := migrateOptions{reference: s.Revision, count: 1}
		if err := opts.validate(s); err != nil {
			t.Fatal(err)
		}
		s.Pytest = []string{"test.py"}
		if opts.validate(s) == nil {
			t.Fatal("accepted mixed frameworks")
		}
	}
}

func TestPHPMigrationReviewedDependencies(t *testing.T) {
	s := migrationScenario{Ecosystem: "php", Package: "demo/log", To: "2.0.0", PHPUnit: []string{"tests/AppTest.php"}}
	base, target := phpFixture("1.0.0"), phpFixture("2.0.0")
	if changes, err := s.transition(base, target); err != nil || !slices.Equal(changes, []string{"demo/log: 1.0.0 → 2.0.0"}) {
		t.Fatal(changes, err)
	}
	for _, change := range [][3]string{
		{composerManifest, `"require":`, `"scripts":{"test":"noop"},"require":`},
		{composerManifest, `"require":`, `"repositories":[],"require":`},
		{composerManifest, `"require":`, `"provide":{"demo/log":"*"},"require":`},
		{composerLock, "api.github.com", "elsewhere.invalid"},
		{composerLock, "zipball/a", "zipball/b"},
		{composerLock, "library", "composer-plugin"},
		{composerLock, "phpunit/phpunit", "demo/log"},
		{composerLock, "12.5.50", "12.5.51"},
		{composerLock, `"type":"library"`, `"type":"library","replace":{"demo/log":"*"}`},
	} {
		bad := maps.Clone(target)
		bad[change[0]] = regularFile(bytes.ReplaceAll(bad[change[0]].data, []byte(change[1]), []byte(change[2])))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("accepted %v", change)
		}
	}
	for _, file := range []string{"vendor/bin/phpunit", "vendor/demo/log/src/Log.php"} {
		bad := maps.Clone(base)
		bad[file] = regularFile([]byte("vendored"))
		if _, err := s.transition(bad, target); err == nil {
			t.Errorf("accepted %s", file)
		}
	}
	if _, _, err := s.inspect(base, target, base); err == nil {
		t.Fatal("accepted the old version")
	}
	edit := maps.Clone(target)
	edit[composerManifest] = regularFile(append(bytes.Clone(edit[composerManifest].data), ' '))
	if clean, review, err := s.inspect(base, target, edit); err != nil || clean != nil || len(review) == 0 {
		t.Fatal(review, err)
	}
	edit = maps.Clone(target)
	for _, p := range []string{"phpunit.xml.dist", "bootstrap.php", "ExtraTest.php", "tests/AppTest.php", "vendor/bin/phpunit"} {
		edit[p] = regularFile([]byte("modified"))
	}
	edit["src/App.php"] = regularFile([]byte("upgraded"))
	clean, review, err := s.inspect(base, target, edit)
	if err != nil || len(review) != 5 || string(clean["tests/AppTest.php"].data) != "original" || string(clean["src/App.php"].data) != "upgraded" || clean["vendor/bin/phpunit"].data != nil {
		t.Fatal(review, err)
	}
	if safeSource("auth.json") || safeSource("CommitkinProbeTest.php") {
		t.Fatal("accepted Composer credentials or the protected probe")
	}
}

func TestMigrationMonolog(t *testing.T) {
	if os.Getenv("COMMITKIN_MONOLOG") != "1" {
		t.Skip("set COMMITKIN_MONOLOG=1 for Docker and Composer registry access")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	setup := exec.CommandContext(t.Context(), "../script/migration/monolog/prepare")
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
	if r.Control.Verdict != "behavior_changed" || !slices.Equal(r.Control.Changed, []string{"alert"}) ||
		!slices.Equal(r.Control.Passed, []string{"tests/MonitorTest.php / MonitorTest::testWarningIsLogged"}) || r.Control.Assertions != 1 ||
		a.Evidence.Verdict != "verified" || a.Evidence.Installed.Version != s.To || a.Evidence.Installed.Composer == "" || a.Evidence.Installed.PHP == "" {
		t.Fatal(out)
	}
	html, err := os.ReadFile(r.HTML)
	if err != nil || !bytes.Contains(html, []byte("PHP "+a.Evidence.Installed.PHP)) || !bytes.Contains(html, []byte("1 assertion")) {
		t.Fatal("missing PHPUnit evidence", err)
	}
	code, out, _ = cliOutput(t, "migrate", "verify", a.ID)
	var replay measurement
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || !reflect.DeepEqual(replay, a.Evidence) {
		t.Fatal(code, out)
	}
}
