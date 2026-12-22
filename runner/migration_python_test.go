package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func pythonFixture(t *testing.T) tree {
	t.Helper()
	lock, err := os.ReadFile("testdata/migration/click/requirements.txt")
	if err != nil {
		t.Fatal(err)
	}
	return tree{pythonLock: regularFile(lock), "test_cart.py": regularFile([]byte("original")), "tests/receipt_test.py": {}, "cart.py": {}}
}

func TestPythonMigrationInit(t *testing.T) {
	root := t.TempDir()
	if err := pythonFixture(t).write(root); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "base"}} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, ecosystem := range []string{"unknown", "npm", "python"} {
		code, out, _ := cliOutput(t, "migrate", "init", "--ecosystem", ecosystem, "--package", "Click", "--to", "8.2.1")
		if ecosystem != "python" {
			if code != 2 {
				t.Fatal(code, out)
			}
			continue
		}
		var s migrationScenario
		if code != 0 || json.Unmarshal([]byte(out), &s) != nil || s.Ecosystem != "python" || !slices.Equal(s.Pytest, []string{"test_cart.py", "tests/receipt_test.py"}) || s.Vitest != nil || s.Probe != "workflow.py" || !strings.HasPrefix(s.Image, "python:") {
			t.Fatal(code, out)
		}
		if !strings.Contains(migrationPrompt(s), "requirements.txt") || !strings.Contains(migrationPrompt(s), "test_cart.py") {
			t.Fatal(migrationPrompt(s))
		}
		s.Expected = observations{"cart": true}
		options := migrateOptions{reference: s.Revision, count: 1}
		if err := options.validate(s); err != nil {
			t.Fatal(err)
		}
		for _, edit := range []func(*migrationScenario){
			func(s *migrationScenario) { s.Vitest = []string{"cart.ts"} },
			func(s *migrationScenario) { s.Typecheck = true },
			func(s *migrationScenario) { s.Prisma = true },
			func(s *migrationScenario) { s.To = ">=8" },
			func(s *migrationScenario) { s.Pytest = nil },
			func(s *migrationScenario) { s.Ecosystem = "npm" },
		} {
			invalid := s
			edit(&invalid)
			if options.validate(invalid) == nil {
				t.Fatalf("accepted mixed or incomplete scenario: %+v", invalid)
			}
		}
	}
}

func TestPythonMigrationApprovesOnlyReviewedPins(t *testing.T) {
	base := pythonFixture(t)
	s := migrationScenario{Ecosystem: "python", Package: "Click", To: "8.2.1", Pytest: []string{"test_cart.py"}}
	lock := strings.Replace(string(base[pythonLock].data), "8.1.8", "8.2.1", 1)
	target := tree{pythonLock: regularFile([]byte(lock))}
	if changes, err := s.transition(base, target); err != nil || !slices.Equal(changes, []string{"click: 8.1.8 → 8.2.1"}) {
		t.Fatal(changes, err)
	}
	for _, bad := range []string{
		string(base[pythonLock].data),
		strings.Replace(lock, "==", "<=", 1),
		strings.Replace(lock, "--hash=sha256:", "--hash=md5:", 1),
		strings.Replace(lock, "pytest==", "other==", 1),
		strings.Replace(lock, "pytest==8.4.2", "pytest==8.4.3", 1),
		strings.Replace(lock, "sha256:872f", "sha256:ffff", 1),
		lock + "--extra-index-url https://example.org\n",
		lock + strings.Replace(strings.Split(lock, "\n")[0], "click", "CLICK", 1),
		lock + "another==1.0\n",
	} {
		if _, err := s.transition(base, tree{pythonLock: regularFile([]byte(bad))}); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	s.Companions = []string{"PyTest"}
	if changes, err := s.transition(base, tree{pythonLock: regularFile([]byte(strings.Replace(lock, "8.4.2", "8.4.3", 1)))}); err != nil || len(changes) != 2 {
		t.Fatal(changes, err)
	}
	submission := mergeTarget(base, target)
	for _, p := range []string{"test_cart.py", "conftest.py", "pytest.ini", "pyproject.toml", "other_test.py"} {
		submission[p] = regularFile([]byte("changed"))
	}
	submission["cart.py"] = regularFile([]byte("updated"))
	clean, review, err := s.inspect(base, target, submission)
	if err != nil || len(review) != 5 || string(clean["cart.py"].data) != "updated" || !bytes.Equal(clean["test_cart.py"].data, base["test_cart.py"].data) || clean["conftest.py"].data != nil {
		t.Fatal(review, err)
	}
	submission[pythonLock] = regularFile([]byte(lock + "# unapproved edit\n"))
	if clean, review, err := s.inspect(base, target, submission); err != nil || clean != nil || len(review) == 0 {
		t.Fatal(review, err)
	}
	if _, _, err := s.inspect(base, target, base); err == nil {
		t.Fatal("accepted original dependency")
	}
}

func TestMigrationClick(t *testing.T) {
	if os.Getenv("COMMITKIN_CLICK") != "1" {
		t.Skip("set COMMITKIN_CLICK=1 for Docker and PyPI access")
	}
	t.Setenv("COMMITKIN_MIGRATIONS", t.TempDir())
	setup := exec.CommandContext(t.Context(), "testdata/migration/click/prepare")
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
	if r.Control.Verdict != "behavior_changed" || !slices.Equal(r.Control.Changed, []string{"transcript"}) ||
		!slices.Equal(r.Control.Passed, []string{"test_app.py::test_export_completes"}) || !slices.Equal(a.Evidence.Passed, r.Control.Passed) ||
		a.Evidence.Verdict != "verified" || a.Evidence.Installed.Version != "8.2.1" || a.Evidence.Installed.Python == "" {
		t.Fatal(out)
	}
	report, err := os.ReadFile(r.HTML)
	if err != nil || !bytes.Contains(report, []byte("1 test passed")) || !bytes.Contains(report, []byte("Python "+a.Evidence.Installed.Python)) || bytes.Contains(report, []byte(" · Node ")) {
		t.Fatal("incorrect Python report", err)
	}
	t.Setenv("DOCKER_DEFAULT_PLATFORM", "linux/s390x")
	code, out, _ = cliOutput(t, "migrate", "verify", a.ID)
	var replay measurement
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || !reflect.DeepEqual(replay, a.Evidence) {
		t.Fatal(code, out)
	}
	r.Run.Scenario.Expected["transcript"] = "tampered"
	if err = saveJSON(filepath.Join(filepath.Dir(r.HTML), "run.json"), r.Run); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := cliOutput(t, "migrate", "verify", a.ID); code != 2 || !strings.Contains(out, "inputs changed") {
		t.Fatal(code, out)
	}
}
