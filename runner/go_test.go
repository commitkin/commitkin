package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestGoPackageRemovalInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_GO_DOCKER") != "1" {
		t.Skip("set COMMITKIN_GO_DOCKER=1 to run Go module comparisons")
	}
	const manifest = "module go.yaml.in/yaml/v4\ngo 1.26\n"
	const api = "package api\nconst Value=1\n"
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	consumer := sourceArchive(t, map[string]string{
		"go.mod":       "module example.org/shop\ngo 1.26\nrequire go.yaml.in/yaml/v4 v4.0.0\n",
		"go.sum":       string(sum),
		"shop.go":      "package shop\nimport \"go.yaml.in/yaml/v4/api\"\nconst Value=api.Value\n",
		"shop_test.go": "package shop\nimport \"testing\"\nfunc TestValue(t *testing.T){if Value!=1{t.Fail()}}\n",
	})
	base := sourceArchive(t, map[string]string{"go.mod": manifest, "api/api.go": api})
	removed := sourceArchive(t, map[string]string{"go.mod": manifest})
	nested := sourceArchive(t, map[string]string{"go.mod": manifest, "api/api.go": api, "api/go.mod": "module go.yaml.in/yaml/v4/api\ngo 1.26\n"})
	c := inputs{packageFields: packageFields{Ecosystem: "go", Package: "go.yaml.in/yaml/v4", Manifest: "go.mod"}, Lockfile: "go.mod", Command: []string{"go", "test", "."}}
	image := settings{Image: "golang:1.27.5-bookworm"}
	report, err := compare(t.Context(), c, image, sources{base, removed, consumer})
	if verdict, _ := report.verdict(); err != nil || verdict != "regression" || len(report.Retries) != 0 || report.Base[0].Tests != 1 || report.Candidate[0].Tests != 0 || !strings.Contains(report.Candidate[0].Failure, "shop.go:2:8: cannot find module providing package go.yaml.in/yaml/v4/api") {
		t.Fatalf("unexpected removal result: %+v, %v", report, err)
	}
	// The ZIP is identical, but the directory still exists in the producer.
	report, err = compare(t.Context(), c, image, sources{base, nested, consumer})
	if errorCode(err) != "setup_failed" || len(report.Candidate) != 0 || len(report.Retries) != 0 {
		t.Fatalf("nested module exclusion: %+v, %v", report, err)
	}
}

func TestGoPublicAPIPrioritizationInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_GO_DOCKER") != "1" {
		t.Skip("set COMMITKIN_GO_DOCKER=1 to run Go module comparisons")
	}
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	const mod = "module go.yaml.in/yaml/v4\ngo 1.26\n"
	base := sourceArchive(t, map[string]string{
		"go.mod":    mod,
		"screen.go": "package yaml\ntype Screen interface{ Show() }\nfunc Value() int { return 1 }\n",
	})
	candidate := sourceArchive(t, map[string]string{
		"go.mod":    mod,
		"screen.go": "package yaml\ntype Screen interface{ Show(); SetPointerShape(int) }\nfunc Value() int { return 1 }\n",
	})
	implementer := sourceArchive(t, map[string]string{
		"go.mod":             "module example.org/editor\ngo 1.26\nrequire go.yaml.in/yaml/v4 v4.0.0\n",
		"go.sum":             string(sum),
		"a_other/a.go":       "package a_other\nimport \"go.yaml.in/yaml/v4\"\nfunc Keep() int { return yaml.Value() }\n",
		"a_other/a_test.go":  "package a_other\nimport \"testing\"\nfunc TestKeep(t *testing.T){ if Keep()!=1 { t.Fail() } }\n",
		"z_term/sim.go":      "package z_term\nimport \"go.yaml.in/yaml/v4\"\ntype Sim struct{}\nfunc (*Sim) Show() {}\nvar _ yaml.Screen = (*Sim)(nil)\n",
		"z_term/sim_test.go": "package z_term\nimport (\"testing\"; \"go.yaml.in/yaml/v4\")\nfunc TestSim(t *testing.T){ var s yaml.Screen = &Sim{}; s.Show() }\n",
	})
	callerOnly := sourceArchive(t, map[string]string{
		"go.mod":            "module example.org/viewer\ngo 1.26\nrequire go.yaml.in/yaml/v4 v4.0.0\n",
		"go.sum":            string(sum),
		"view/view.go":      "package view\nimport \"go.yaml.in/yaml/v4\"\nfunc Render(s yaml.Screen) { if s != nil { s.Show() } }\n",
		"view/view_test.go": "package view\nimport \"testing\"\nfunc TestRender(t *testing.T){ Render(nil) }\n",
	})
	c := inputs{packageFields: packageFields{Ecosystem: "go", Package: "go.yaml.in/yaml/v4", Manifest: "go.mod"}, Lockfile: "go.mod", Command: []string{"go", "test", "./..."}}
	image := settings{Image: "golang:1.27.5-bookworm"}

	first, err := compare(t.Context(), c, image, sources{base, candidate, implementer})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := first.verdict(); v != "regression" || first.Base[0].Tests != 2 || first.StaticRisk == nil || first.StaticRisk.Level != "high" ||
		len(first.StaticRisk.PrioritizedPackages) == 0 || first.StaticRisk.PrioritizedPackages[0] != "example.org/editor/z_term" ||
		!strings.Contains(first.Candidate[0].Failure, "SetPointerShape") {
		t.Fatalf("unexpected implementer result: %+v", first)
	}

	repeat, err := compare(t.Context(), c, image, sources{base, candidate, implementer})
	if err != nil || repeat.Candidate[0].Failure != first.Candidate[0].Failure {
		t.Fatalf("repeat mismatch: first=%+v repeat=%+v err=%v", first, repeat, err)
	}

	rollback, err := compare(t.Context(), c, image, sources{base, base, implementer})
	if v, _ := rollback.verdict(); err != nil || v != "pass" || rollback.Base[0].Tests != 2 || rollback.Candidate[0].Tests != 2 {
		t.Fatalf("rollback failed: %+v err=%v", rollback, err)
	}

	// Static risk must never turn a passing consumer (referencing Screen without implementing it) into a failure.
	passing, err := compare(t.Context(), c, image, sources{base, candidate, callerOnly})
	if v, _ := passing.verdict(); err != nil || v != "pass" || passing.StaticRisk == nil || passing.StaticRisk.Level != "high" {
		t.Fatalf("unexpected caller-only result: %+v err=%v", passing, err)
	}
}

func TestGoPinnedReplay(t *testing.T) {
	base := os.Getenv("COMMITKIN_GO_REPLAY_BASE")
	candidate := os.Getenv("COMMITKIN_GO_REPLAY_CANDIDATE")
	consumer := os.Getenv("COMMITKIN_GO_REPLAY_CONSUMER")
	pkg := os.Getenv("COMMITKIN_GO_REPLAY_PACKAGE")
	testPkg := os.Getenv("COMMITKIN_GO_REPLAY_TEST_PKG")
	if base == "" || candidate == "" || consumer == "" || pkg == "" || testPkg == "" {
		t.Skip("set COMMITKIN_GO_REPLAY_BASE, CANDIDATE, CONSUMER, PACKAGE, and TEST_PKG to run pinned replay")
	}

	diff, err := compareGoPublicAPI(base, candidate, pkg, "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	diffJSON, _ := json.Marshal(diff.summary())
	t.Logf("API_DIFF=%s", diffJSON)

	consumerMatch, err := matchGoConsumer(diff, consumer, "go.mod", []string{"go", "test", testPkg})
	if err != nil {
		t.Fatal(err)
	}
	candidates := []goConsumerCandidate{
		{Index: 0, Repository: "acme/aaa-unrelated", Lockfile: "go.mod", Match: &goConsumerMatch{Risk: &goStaticRisk{Level: "none", CanonicalModule: "github.com/acme/aaa-unrelated"}, SymbolWeights: map[string]float64{}}},
		{Index: 1, Repository: "pinned/consumer", Lockfile: "go.mod", Match: consumerMatch},
	}
	ordered := prioritizeGoConsumers(candidates)
	if ordered[0].Repository != "pinned/consumer" || len(ordered) != 2 {
		t.Fatalf("expected pinned consumer prioritized first with all consumers preserved: %+v", ordered)
	}
	riskJSON, _ := json.Marshal(consumerMatch.Risk)
	t.Logf("CONSUMER_RISK=%s", riskJSON)

	c := inputs{packageFields: packageFields{Ecosystem: "go", Package: pkg, Manifest: "go.mod"}, Lockfile: "go.mod", Command: []string{"go", "test", testPkg}}
	image := settings{Image: "golang:1.27.5-bookworm"}

	first, err := compare(t.Context(), c, image, sources{base, candidate, consumer})
	if err != nil {
		t.Fatalf("first compare failed: %v (evidence=%+v)", err, first)
	}
	verdict, reason := first.verdict()
	firstJSON, _ := json.Marshal(first)
	t.Logf("FIRST_VERDICT=%s REASON=%s EVIDENCE=%s", verdict, reason, firstJSON)
	if verdict != "regression" {
		t.Fatalf("expected regression, got %s (%s)", verdict, reason)
	}

	repeat, err := compare(t.Context(), c, image, sources{base, candidate, consumer})
	if err != nil {
		t.Fatalf("repeat compare failed: %v", err)
	}
	repeatVerdict, _ := repeat.verdict()
	if repeatVerdict != "regression" || repeat.Candidate[0].Failure != first.Candidate[0].Failure {
		t.Fatalf("repeat mismatch: first=%q repeat=%q", first.Candidate[0].Failure, repeat.Candidate[0].Failure)
	}
	t.Logf("REPEAT_MATCH=true BASE_TESTS=%d FAILURE=%s", repeat.Base[0].Tests, repeat.Candidate[0].Failure)

	rollback, err := compare(t.Context(), c, image, sources{base, base, consumer})
	if err != nil {
		t.Fatalf("rollback compare failed: %v", err)
	}
	rollbackVerdict, _ := rollback.verdict()
	if rollbackVerdict != "pass" || rollback.Base[0].Tests != first.Base[0].Tests || rollback.Candidate[0].Tests != first.Base[0].Tests {
		t.Fatalf("rollback did not pass cleanly: verdict=%s base=%d cand=%d", rollbackVerdict, rollback.Base[0].Tests, rollback.Candidate[0].Tests)
	}
	t.Logf("ROLLBACK_VERDICT=%s BASE_TESTS=%d CANDIDATE_TESTS=%d", rollbackVerdict, rollback.Base[0].Tests, rollback.Candidate[0].Tests)

	if control := os.Getenv("COMMITKIN_GO_REPLAY_CONTROL"); control != "" {
		controlPkg := os.Getenv("COMMITKIN_GO_REPLAY_CONTROL_TEST_PKG")
		if controlPkg == "" {
			controlPkg = "./..."
		}
		cc := inputs{packageFields: packageFields{Ecosystem: "go", Package: pkg, Manifest: "go.mod"}, Lockfile: "go.mod", Command: []string{"go", "test", controlPkg}}
		ctrl, err := compare(t.Context(), cc, image, sources{base, candidate, control})
		if err != nil {
			t.Fatalf("control compare failed: %v", err)
		}
		cv, cr := ctrl.verdict()
		ctrlJSON, _ := json.Marshal(ctrl)
		t.Logf("CONTROL_VERDICT=%s REASON=%s EVIDENCE=%s", cv, cr, ctrlJSON)
		if cv != "pass" {
			t.Fatalf("expected control consumer to pass despite static risk, got %s (%s)", cv, cr)
		}
	}
}
