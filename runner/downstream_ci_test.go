package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(t.Context(), dir, nil, args...)
	if err != nil {
		t.Fatalf("git %v in %s failed: %v", args, dir, err)
	}
	return strings.TrimSpace(string(out))
}

func hasLocalDockerImage(t *testing.T, ref string) bool {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		return false
	}
	_, _, err := inspectLocalLinuxImage(t.Context(), ref)
	return err == nil
}

// ============================================================================
// Unit Tests: Config, Init, Static Plan, Verdicts, Replay Validation
// ============================================================================

func TestDownstreamCIConfigParsingAndValidation(t *testing.T) {
	valid := `version: 1
ecosystem: npm
producer:
  packages:
    - name: "@fixture/core"
      path: packages/core
  build:
    - npm run build
suites:
  app-a:
    path: ../app-a
    package_manager: pnpm
    services:
      - postgres:18
      - redis:7
    setup:
      - pnpm install --frozen-lockfile
    build: pnpm build
    test:
      - ["pnpm", "test", "--", "--run"]
    env:
      NODE_ENV: test
    timeout: 5m
    network:
      test: service_only
sources:
  - name: upstream-eco
    path: ./eco-source
    kind: run_in_repo
    include:
      - alpha
`
	cfg, err := parseDownstreamCIConfig([]byte(valid))
	if err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
	if cfg.Ecosystem != "npm" || len(cfg.Suites) != 1 || len(cfg.Sources) != 1 {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if len(cfg.Suites["app-a"].Test) != 1 || len(cfg.Suites["app-a"].Test[0].Argv) != 4 {
		t.Fatalf("expected argv preservation, got %+v", cfg.Suites["app-a"].Test)
	}

	// Reject unknown keys, anchors, invalid services, missing target
	for _, bad := range []string{
		"version: 2\nsuites:\n  a:\n    path: .\n",
		"version: 1\nunknown_field: true\nsuites:\n  a:\n    path: .\n",
		"version: 1\nsuites:\n  a:\n    repo: o/r\n    path: ./local\n",
		"version: 1\nsuites:\n  a:\n    path: .\n    services: [mysql:8]\n",
		"version: 1\nsuites:\n  a: &ref\n    path: .\n  b: *ref\n",
	} {
		if _, err := parseDownstreamCIConfig([]byte(bad)); err == nil {
			t.Errorf("expected error for invalid config:\n%s", bad)
		}
	}
}

func TestDownstreamCIInitAndWorkflowNeverOverwrites(t *testing.T) {
	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"@fixture/math","version":"1.0.0"}`)),
		"index.js":     regularFile([]byte(`module.exports = { add: (a, b) => a + b };`)),
	})
	t.Chdir(producer)

	// Preview mode does not create files
	code, out, _ := cliOutput(t, "init", "--suite", "acme/app@main", "--workflow", "--json")
	var rep initReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "preview" || rep.ConfigWritten || rep.WorkflowWritten {
		t.Fatalf("unexpected init preview: code=%d out=%s", code, out)
	}
	if fileExists(filepath.Join(producer, ".commitkin.yml")) || fileExists(filepath.Join(producer, ".github/workflows/downstream-ci.yml")) {
		t.Fatal("preview mode wrote files")
	}
	if !strings.Contains(rep.WorkflowPreview, "commitkin/commitkin/actions/downstream-ci") {
		t.Fatalf("expected action reference in workflow preview: %s", rep.WorkflowPreview)
	}

	// Write mode creates both files
	code, out, _ = cliOutput(t, "init", "--suite", "acme/app@main", "--workflow", "--write", "--json")
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "written" || !rep.ConfigWritten || !rep.WorkflowWritten {
		t.Fatalf("unexpected init write: code=%d out=%s", code, out)
	}
	if !fileExists(filepath.Join(producer, ".commitkin.yml")) || !fileExists(filepath.Join(producer, ".github/workflows/downstream-ci.yml")) {
		t.Fatal("write mode did not create expected files")
	}

	// Second write refuses to overwrite
	code, out, _ = cliOutput(t, "init", "--suite", "acme/other", "--write", "--json")
	if code != 2 || !strings.Contains(out, "refusing to overwrite") {
		t.Fatalf("expected overwrite refusal, got code=%d out=%s", code, out)
	}
}

func TestDownstreamCIPlanIsStrictlyStatic(t *testing.T) {
	// A runInRepo source with side-effect code that would create a marker file if executed on host!
	markerPath := filepath.Join(t.TempDir(), "should-never-exist")
	ecoSource := releaseCheckout(t, tree{
		"utils.ts": regularFile([]byte(`export async function runInRepo(o: any) { return o; }`)),
		"tests/alpha.ts": regularFile([]byte(`
import fs from 'node:fs';
fs.writeFileSync(` + "`" + markerPath + "`" + `, 'EXECUTED_ON_HOST');
import { runInRepo } from '../utils.ts';
export async function test(options: any) {
  await runInRepo({ ...options, repo: 'acme/alpha', test: 'test' });
}
`)),
	})
	producer := releaseCheckout(t, tree{
		"package.json":   regularFile([]byte(`{"name":"@fixture/lib","version":"1.0.0"}`)),
		".commitkin.yml": regularFile([]byte("version: 1\nsources:\n  - name: local-eco\n    path: " + ecoSource + "\n")),
	})
	t.Chdir(producer)

	code, out, _ := cliOutput(t, "plan", "--base", "HEAD", "--candidate", "WORKTREE", "--json")
	var plan downstreamPlanReport
	if code != 0 || json.Unmarshal([]byte(out), &plan) != nil || plan.Verdict != "planned" {
		t.Fatalf("plan failed: code=%d out=%s", code, out)
	}
	if fileExists(markerPath) {
		t.Fatal("SECURITY VIOLATION: commitkin plan executed third-party JS/TS code on host!")
	}
	if len(plan.Suites) != 1 || plan.Suites[0].Name != "local-eco:tests/alpha" || len(plan.Suites[0].Unresolved) == 0 {
		t.Fatalf("expected unresolved dynamic details in static plan: %+v", plan.Suites)
	}
}

func TestDownstreamCIVerdictMatrix(t *testing.T) {
	baseManifest := strings.Repeat("a", 64)
	candManifest := strings.Repeat("b", 64)
	baseInst := strings.Repeat("1", 64)
	candInst := strings.Repeat("2", 64)
	deps := strings.Repeat("d", 64)
	testsH := strings.Repeat("t", 64)

	mkAttempt := func(side, status, manifest, inst, dep, tHash, phase, sig string) suiteAttemptRecord {
		return suiteAttemptRecord{
			Side:               side,
			Status:             status,
			CheckKind:          "test",
			ManifestSHA256:     manifest,
			RuntimeABI:         "node-v24",
			InstalledSHA256:    inst,
			DependenciesSHA256: dep,
			LoadedPackages:     []string{"pkg"},
			BinaryVerified:     true,
			FailedPhase:        phase,
			FailureSignature:   sig,
			TestsSHA256:        tHash,
			RecognizedTests:    true,
			Passed:             2,
		}
	}

	// 1. Pass
	v, _, _, _, _ := classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "pass", candManifest, candInst, deps, testsH, "", ""),
	})
	if v != "pass" {
		t.Fatalf("want pass, got %s", v)
	}

	// 2. Confirmed regression (base pass, cand fail, repeat same fail, rollback base pass)
	v, _, phase, kind, _ := classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "fail", candManifest, candInst, deps, testsH, "test", "err1"),
		mkAttempt("repeat", "fail", candManifest, candInst, deps, testsH, "test", "err1"),
		mkAttempt("rollback", "pass", baseManifest, baseInst, deps, testsH, "", ""),
	})
	if v != "regression" || phase != "test" || kind != "test_failure" {
		t.Fatalf("want regression, got %s %s %s", v, phase, kind)
	}

	// 3. Confirmed build regression (distinct from executed test failure)
	v, _, phase, kind, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "build_fail", candManifest, candInst, deps, testsH, "build", "ts2345"),
		mkAttempt("repeat", "build_fail", candManifest, candInst, deps, testsH, "build", "ts2345"),
		mkAttempt("rollback", "pass", baseManifest, baseInst, deps, testsH, "", ""),
	})
	if v != "build_regression" || phase != "build" || kind != "build_failure" {
		t.Fatalf("want build_regression, got %s %s %s", v, phase, kind)
	}

	// 4. False positive prevention: identical base & candidate artifact cannot produce regression
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "fail", baseManifest, baseInst, deps, testsH, "test", "err1"),
	})
	if v != "flaky" {
		t.Fatalf("identical artifact failure should be flaky, got %s", v)
	}

	// 5. Flaky: candidate fails once, passes on repeat
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "fail", candManifest, candInst, deps, testsH, "test", "err1"),
		mkAttempt("repeat", "pass", candManifest, candInst, deps, testsH, "", ""),
		mkAttempt("rollback", "pass", baseManifest, baseInst, deps, testsH, "", ""),
	})
	if v != "flaky" {
		t.Fatalf("want flaky, got %s", v)
	}

	// 6. Fixed: base fails, candidate passes, repeat_cand passes, repeat_base matches fail
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "fail", baseManifest, baseInst, deps, testsH, "test", "err1"),
		mkAttempt("candidate", "pass", candManifest, candInst, deps, testsH, "", ""),
		mkAttempt("repeat_candidate", "pass", candManifest, candInst, deps, testsH, "", ""),
		mkAttempt("repeat_base", "fail", baseManifest, baseInst, deps, testsH, "test", "err1"),
	})
	if v != "fixed" {
		t.Fatalf("want fixed, got %s", v)
	}

	// 7. Base failed (pre-existing)
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "fail", baseManifest, baseInst, deps, testsH, "test", "err1"),
		mkAttempt("candidate", "fail", candManifest, candInst, deps, testsH, "test", "err1"),
	})
	if v != "base_failed" {
		t.Fatalf("want base_failed, got %s", v)
	}

	// 8. Unrelated dependency drift -> inconclusive (never green!)
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "pass", candManifest, candInst, strings.Repeat("e", 64), testsH, "", ""),
	})
	if v != "inconclusive" {
		t.Fatalf("dep drift must be inconclusive, got %s", v)
	}

	// 9. Changed test set -> inconclusive (never green!)
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "pass", candManifest, candInst, deps, strings.Repeat("z", 64), "", ""),
	})
	if v != "inconclusive" {
		t.Fatalf("changed test set must be inconclusive, got %s", v)
	}

	// 10. Missing load proof -> inconclusive (never green!)
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "unverified_load", baseManifest, baseInst, deps, testsH, "", ""),
	})
	if v != "inconclusive" {
		t.Fatalf("unverified load must be inconclusive, got %s", v)
	}

	// 11. Skipped-only -> skipped (never green!)
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "skipped", baseManifest, baseInst, deps, testsH, "", ""),
	})
	if v != "skipped" {
		t.Fatalf("skipped-only must be skipped, got %s", v)
	}

	// 12. Timeout -> timeout
	v, _, _, _, _ = classifySuiteVerdict([]suiteAttemptRecord{
		mkAttempt("base", "pass", baseManifest, baseInst, deps, testsH, "", ""),
		mkAttempt("candidate", "timeout", candManifest, candInst, deps, testsH, "test", "timeout:test"),
	})
	if v != "timeout" {
		t.Fatalf("want timeout, got %s", v)
	}
}

// ============================================================================
// Stage 1 Docker Integration Test: Tiny JS Producer + Consumer Full Lifecycle
// (Unchanged Control -> Deliberate Breaking Change + 4-Attempt Confirmation -> Fix -> Replay)
// ============================================================================

func TestDownstreamCIStage1JSLifecycle(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("local Docker image node:24-bookworm not available")
	}

	// Build a self-contained JS producer & consumer (zero external registry calls!)
	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"@fixture/calc","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"index.js":     regularFile([]byte(`module.exports = { total(a, b) { return a + b; } };` + "\n")),
	})
	baseSHA := runGit(t, producer, "rev-parse", "HEAD")

	// Consumer has vendor-installed copy in a simple pre-populated setup command (zero internet required!)
	consumer := releaseCheckout(t, tree{
		"package.json":             regularFile([]byte(`{"name":"fixture-shop","version":"1.0.0","dependencies":{"@fixture/calc":"1.0.0"},"scripts":{"test":"node --test test/calc.test.js"}}`)),
		"vendor/calc/package.json": regularFile([]byte(`{"name":"@fixture/calc","version":"1.0.0","main":"index.js"}`)),
		"vendor/calc/index.js":     regularFile([]byte(`module.exports = { total(a, b) { return a + b; } };` + "\n")),
		"test/calc.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const calc = require('@fixture/calc');
test('computes invoice total', () => {
  assert.equal(calc.total(2, 3), 5);
});
`)),
	})

	cfgYAML := "version: 1\necosystem: npm\nsuites:\n  shop:\n    path: " + consumer + "\n    image: node:24-bookworm\n    setup:\n      - mkdir -p node_modules/@fixture && cp -r vendor/calc node_modules/@fixture/calc\n    test: node --test test/calc.test.js\n"
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "add downstream ci config")
	baseSHA = runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	resultFile := filepath.Join(t.TempDir(), "result.json")
	summaryFile := filepath.Join(t.TempDir(), "summary.md")

	// 1. Unchanged control -> PASS (exit 0)
	code, out, stderr := cliOutput(t, "check", "--base", baseSHA, "--candidate", "HEAD", "--cache-dir", cacheDir, "--result-out", resultFile, "--summary-file", summaryFile, "--allow-setup", "--json")
	var rep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "pass" {
		t.Fatalf("unchanged control failed: code=%d out=%s stderr=%s", code, out, stderr)
	}
	if len(rep.Suites) != 1 || len(rep.Suites[0].Attempts) != 2 || len(rep.Suites[0].Attempts[0].LoadedPackages) == 0 {
		t.Fatalf("expected 2 passing attempts with proven load: %+v", rep.Suites)
	}
	mdBytes, err := os.ReadFile(summaryFile)
	if err != nil || !strings.Contains(string(mdBytes), "Commitkin Downstream CI") || !strings.Contains(string(mdBytes), "commitkin replay") {
		t.Fatalf("unexpected markdown summary: %v %s", err, string(mdBytes))
	}

	// 2. Deliberate breaking change -> REGRESSION (exit 1) with 4-attempt confirmation (pass, fail, fail, pass)
	if err := os.WriteFile(filepath.Join(producer, "index.js"), []byte(`module.exports = { total(a, b) { return a - b; } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "index.js")
	runGit(t, producer, "commit", "-q", "-m", "break total")
	brokenSHA := runGit(t, producer, "rev-parse", "HEAD")

	brokenResultFile := filepath.Join(t.TempDir(), "broken-result.json")
	code, out, stderr = cliOutput(t, "check", "--base", baseSHA, "--candidate", brokenSHA, "--cache-dir", cacheDir, "--offline-setup", "--result-out", brokenResultFile, "--allow-setup", "--json")
	var brokenRep downstreamCheckReport
	if code != 1 || json.Unmarshal([]byte(out), &brokenRep) != nil || brokenRep.Verdict != "regression" {
		t.Fatalf("breaking change should confirm regression: code=%d out=%s stderr=%s", code, out, stderr)
	}
	gotStatuses := []string{}
	for _, a := range brokenRep.Suites[0].Attempts {
		gotStatuses = append(gotStatuses, a.Side+":"+a.Status)
	}
	wantStatuses := "base:pass,candidate:fail,repeat:fail,rollback:pass"
	if strings.Join(gotStatuses, ",") != wantStatuses {
		t.Fatalf("expected 4-attempt confirmation %s, got %s", wantStatuses, strings.Join(gotStatuses, ","))
	}

	// 3. Replay recorded regression -> matches regression!
	code, out, stderr = cliOutput(t, "replay", brokenResultFile, "--cache-dir", cacheDir, "--offline-setup", "--allow-setup", "--json")
	var replayRep replayReport
	if code != 1 || json.Unmarshal([]byte(out), &replayRep) != nil || replayRep.Verdict != "regression" || replayRep.VerdictComparison["shop"] != "matched" {
		t.Fatalf("replay should reproduce regression: code=%d out=%s stderr=%s", code, out, stderr)
	}

	// 4. Fix (comparing broken base -> fixed candidate) -> FIXED (exit 0) with 4-attempt confirmation!
	if err := os.WriteFile(filepath.Join(producer, "index.js"), []byte(`module.exports = { total(a, b) { return a + b; } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "index.js")
	runGit(t, producer, "commit", "-q", "-m", "fix total")
	fixedSHA := runGit(t, producer, "rev-parse", "HEAD")

	code, out, stderr = cliOutput(t, "check", "--base", brokenSHA, "--candidate", fixedSHA, "--cache-dir", cacheDir, "--offline-setup", "--allow-setup", "--json")
	var fixedRep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &fixedRep) != nil || fixedRep.Verdict != "fixed" {
		t.Fatalf("fix should confirm fixed: code=%d out=%s stderr=%s", code, out, stderr)
	}

	// 5. Demonstrate adding a brand-new consumer purely via .commitkin.yml with ZERO production code changes!
	newConsumer := releaseCheckout(t, tree{
		"package.json":             regularFile([]byte(`{"name":"brand-new-consumer","version":"1.0.0","dependencies":{"@fixture/calc":"1.0.0"}}`)),
		"vendor/calc/package.json": regularFile([]byte(`{"name":"@fixture/calc","version":"1.0.0","main":"index.js"}`)),
		"vendor/calc/index.js":     regularFile([]byte(`module.exports = { total(a, b) { return a + b; } };` + "\n")),
		"test/new.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const calc = require('@fixture/calc');
test('brand new consumer works with zero runner code changes', () => {
  assert.equal(calc.total(10, 5), 15);
});
`)),
	})
	cfgYAML2 := cfgYAML + "  brand-new:\n    path: " + newConsumer + "\n    image: node:24-bookworm\n    setup:\n      - mkdir -p node_modules/@fixture && cp -r vendor/calc node_modules/@fixture/calc\n    test: node --test test/new.test.js\n"
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML2), 0644); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = cliOutput(t, "check", "--base", fixedSHA, "--candidate", "WORKTREE", "--suite", "brand-new", "--allow-setup", "--json")
	var newRep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &newRep) != nil || newRep.Verdict != "pass" || len(newRep.Suites) != 1 || newRep.Suites[0].Name != "brand-new" {
		t.Fatalf("new consumer via config only failed: code=%d out=%s stderr=%s", code, out, stderr)
	}
}
