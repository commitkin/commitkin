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

const goDemoModule = "github.com/joho/godotenv"

func goFixture(t *testing.T, v string) tree {
	t.Helper()
	sums, err := os.ReadFile("testdata/migration/godotenv/go.sum")
	if err != nil {
		t.Fatal(err)
	}
	return tree{
		"go.mod":         regularFile([]byte("module example.org/app\ngo 1.26\nrequire " + goDemoModule + " " + v + "\n")),
		"go.sum":         regularFile(sums),
		"router_test.go": {}, "order/price_test.go": {}, "order/order_test.go": {}, "testdata/template_test.go": {}, "_hidden/demo_test.go": {},
	}
}

func TestGoMigrationInit(t *testing.T) {
	root := t.TempDir()
	if err := goFixture(t, "v1.4.0").write(root); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/demo/router.git"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ecosystem":"go","package":"github.com/joho/godotenv","manifest":"go.mod","consumers":[{"repository":"demo/router","lockfile":"go.mod","command":["go","test","./..."]}]}`)
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "discovery")
	for i, args := range [][]string{{"--ecosystem", "go", "--package", goDemoModule}, {"--consumer", "demo/router"}} {
		path := fmt.Sprintf("scenario-%d.json", i)
		code, out, _ := cliOutput(t, append([]string{"migrate", "init", "--to", "v1.5.1", "--scenario", path}, args...)...)
		var s migrationScenario
		if code != 0 || loadJSON(path, &s) != nil || s.Ecosystem != "go" || !slices.Equal(s.GoTest, []string{".", "./order"}) || s.Probe != "workflow_test.go" || !strings.Contains(migrationPrompt(s), "go.mod and go.sum") {
			t.Fatal(code, out)
		}
	}
}

func TestGoMigrationInputs(t *testing.T) {
	s := migrationScenario{Ecosystem: "go", Package: goDemoModule, To: "v1.5.1", GoTest: []string{"."}}
	base, target := goFixture(t, "v1.4.0"), goFixture(t, s.To)
	if changes, err := s.transition(base, target); err != nil || !slices.Equal(changes, []string{goDemoModule + ": v1.4.0 → v1.5.1"}) {
		t.Fatal(changes, err)
	}
	for _, edit := range []struct{ file, from, to string }{
		{"go.mod", "v1.5.1", "v1.4.0"}, {"go.mod", "v1.5.1", "v1.5.1 // indirect"},
		{"go.mod", "1.26", "1.27"}, {"go.mod", "v1.5.1", "v1.5.1\nreplace " + goDemoModule + " => ./local"},
		{"go.mod", "v1.5.1", "v1.5.1\nrequire example.org/other v1.0.0"},
		{"go.sum", "v1.5.1/go.mod", "v1.5.0/go.mod"}, {"go.sum", "v1.5.1 h1:", "v1.5.1 h1:bad"},
	} {
		bad := maps.Clone(target)
		bad[edit.file] = regularFile(bytes.Replace(bad[edit.file].data, []byte(edit.from), []byte(edit.to), 1))
		if _, err := s.transition(base, bad); err == nil {
			t.Errorf("accepted %+v", edit)
		}
	}
	for _, p := range []string{"vendor/a.go", "sub/go.mod", "go.work"} {
		bad := maps.Clone(base)
		bad[p] = sourceFile{}
		if _, err := s.transition(bad, target); err == nil {
			t.Error("accepted", p)
		}
	}
	for _, change := range []func(*migrationScenario){
		func(x *migrationScenario) { x.To = "1.5.1" }, func(x *migrationScenario) { x.To = "v2.0.0" },
		func(x *migrationScenario) { x.GoTest = []string{"-run"} }, func(x *migrationScenario) { x.GoTest = []string{"./..."} },
		func(x *migrationScenario) { x.PHPUnit = []string{"other"} }, func(x *migrationScenario) { x.Typecheck = true },
	} {
		bad := s
		change(&bad)
		if bad.checkTarget() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	edit := maps.Clone(target)
	for _, p := range []string{"router_test.go", "new_test.go", "testdata/route", "go.work", "vendor/helper.go", "router.go"} {
		edit[p] = regularFile([]byte("changed"))
	}
	clean, review, err := s.inspect(base, target, edit)
	if err != nil || len(review) != 5 || len(clean["router_test.go"].data) != 0 || string(clean["router.go"].data) != "changed" || safeSource("commitkin_probe_test.go") {
		t.Fatal(review, err)
	}
}

func prepareGodotenv(t *testing.T) (string, migrationScenario) {
	t.Helper()
	if os.Getenv("COMMITKIN_GODOTENV") != "1" {
		t.Skip("set COMMITKIN_GODOTENV=1 for Docker and Go module downloads")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	setup := exec.CommandContext(t.Context(), "testdata/migration/godotenv/prepare")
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
	return work, s
}

func TestMigrationGodotenv(t *testing.T) {
	work, s := prepareGodotenv(t)
	code, out, _ := cliOutput(t, "migrate", "run", "--app", filepath.Join(work, "app"), "--scenario", filepath.Join(work, "scenario.json"), "--reference", s.Target)
	var r migrationReport
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || len(r.Baselines) != 2 || r.Control == nil || len(r.Attempts) != 1 {
		t.Fatal(code, out)
	}
	a := r.Attempts[0]
	if r.Control.Verdict != "behavior_changed" || !slices.Equal(r.Control.Changed, []string{"annotated"}) || !slices.Equal(r.Control.Passed, []string{"example.org/router TestExpress"}) || r.Control.Observed["annotated"] != "standard" || a.Evidence.Verdict != "verified" || a.Evidence.Installed.Version != s.To || a.Evidence.Installed.Go == "" || a.Evidence.Observed["annotated"] != "priority" {
		t.Fatal(out)
	}
	html, err := os.ReadFile(r.HTML)
	if err != nil || !bytes.Contains(html, []byte("Go "+a.Evidence.Installed.Go)) || !bytes.Contains(html, []byte("Go checks types")) {
		t.Fatal("missing Go evidence", err)
	}
	code, out, _ = cliOutput(t, "migrate", "verify", a.ID)
	var replay measurement
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || !reflect.DeepEqual(replay, a.Evidence) {
		t.Fatal(code, out)
	}
}

func TestMigrationGodotenvCompilerFailure(t *testing.T) {
	work, s := prepareGodotenv(t)
	app := filepath.Join(work, "app")
	runGit := func(args ...string) string {
		t.Helper()
		out, err := git(t.Context(), app, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	// v1.5.1 adds a required argument to Exec. Keep this call outside the
	// root package so the reference still restores the workflow.
	runGit("checkout", "-q", "--detach", s.Revision)
	files := tree{"dispatch/dispatch_test.go": regularFile([]byte(`package dispatch

import (
	"testing"

	"github.com/joho/godotenv"
)

func TestDispatch(t *testing.T) {
	if err := godotenv.Exec(nil, "true", nil); err != nil {
		t.Fatal(err)
	}
}
`))}
	if err := files.write(app); err != nil {
		t.Fatal(err)
	}
	runGit("add", "dispatch")
	runGit("commit", "-qm", "Exercise dispatch")
	s.Revision = runGit("rev-parse", "HEAD")
	runGit("checkout", s.Target, "--", ".")
	runGit("commit", "-qm", "Upgrade and restore routing")
	s.Target = runGit("rev-parse", "HEAD")
	s.GoTest = append(s.GoTest, "./dispatch")
	scenario := filepath.Join(work, "scenario.json")
	if err := saveJSON(scenario, s); err != nil {
		t.Fatal(err)
	}
	code, out, _ := cliOutput(t, "migrate", "run", "--app", app, "--scenario", scenario, "--reference", s.Target)
	var r migrationReport
	if code != 1 || json.Unmarshal([]byte(out), &r) != nil || r.Verdict != "migration_failed" || len(r.Attempts) != 1 {
		t.Fatal(code, out)
	}
	m := r.Attempts[0].Evidence
	if m.Verdict != "migration_failed" || len(m.Failures) != 1 || !strings.Contains(m.Failures[0], "not enough arguments in call to godotenv.Exec") ||
		!slices.Equal(m.Passed, []string{"example.org/router TestExpress"}) || m.Observed["annotated"] != "priority" {
		t.Fatal(out)
	}
}
