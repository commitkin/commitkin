package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSvelteEcosystemConfigValidatesAndPlansAll19Suites(t *testing.T) {
	cfgPath := filepath.Join("..", "ecosystems", "svelte", "commitkin.ecosystem.yml")
	cfg, resolved, digest, err := loadEcosystemConfig(cfgPath)
	if err != nil {
		t.Fatalf("load svelte ecosystem config: %v", err)
	}
	if resolved == "" || len(digest) != 64 {
		t.Fatalf("unexpected resolved path or digest: %q %q", resolved, digest)
	}
	if cfg.Name != "svelte" || cfg.Producer.Repo != "sveltejs/svelte" {
		t.Fatalf("unexpected producer: %+v", cfg.Producer)
	}
	if len(cfg.Suites) != 19 {
		t.Fatalf("expected 19 mandatory suites, got %d: %v", len(cfg.Suites), cfg.suiteNames())
	}

	plan, err := cfg.buildPlan(resolved, digest, nil, "")
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	// Companion DAG must build vite-plugin-svelte before sveltekit.
	vpsIdx := slices.Index(plan.CompanionOrder, "vite-plugin-svelte")
	kitIdx := slices.Index(plan.CompanionOrder, "sveltekit")
	if vpsIdx < 0 || kitIdx < 0 || vpsIdx >= kitIdx {
		t.Fatalf("expected vite-plugin-svelte before sveltekit in companion DAG, got %v", plan.CompanionOrder)
	}

	byName := map[string]resolvedSuite{}
	for _, s := range plan.Suites {
		byName[s.Name] = s
	}
	if byName["storybook"].Runtime != "24" || byName["storybook"].Branch != "next" {
		t.Fatalf("storybook mismatch: %+v", byName["storybook"])
	}
	if byName["svelte-loader"].Runtime != "24" || byName["svelte-loader"].Branch != "master" {
		t.Fatalf("svelte-loader mismatch: %+v", byName["svelte-loader"])
	}
	if byName["sveltia-cms"].TimeoutMinutes != 60 || !byName["sveltia-cms"].IsolatedDir {
		t.Fatalf("sveltia-cms mismatch: %+v", byName["sveltia-cms"])
	}
	if byName["sveltekit-build"].Repo != "sveltejs/kit" || byName["sveltekit-dev"].Repo != "sveltejs/kit" {
		t.Fatalf("sveltekit suites mismatch")
	}
	if !byName["bits-ui"].Overrides["@sveltejs/vite-plugin-svelte"].IsFalse() || !byName["bits-ui"].Overrides["@sveltejs/kit"].IsTrue() {
		t.Fatalf("bits-ui overrides mismatch: %+v", byName["bits-ui"].Overrides)
	}
}

func TestEcosystemConfigRejectsCyclesInjectionAndUntrustedHooks(t *testing.T) {
	cycleYAML := `
version: 1
kind: ecosystem
name: cycle-test
producer:
  repo: example/prod
  ecosystem: npm
  packages:
    - name: prod
      dir: .
companions:
  a:
    repo: example/a
    overrides:
      pkg-b: true
    packages:
      pkg-a: .
  b:
    repo: example/b
    overrides:
      pkg-a: true
    packages:
      pkg-b: .
suites:
  app:
    repo: example/app
    test:
      - test
`
	if _, _, err := parseEcosystemConfig([]byte(cycleYAML)); err == nil || !strings.Contains(err.Error(), "cyclic companion dependency") {
		t.Fatalf("expected cycle error, got: %v", err)
	}

	unsafeYAML := `
version: 1
kind: ecosystem
name: unsafe-test
producer:
  repo: example/prod
  ecosystem: npm
  packages:
    - name: prod
      dir: .
suites:
  app:
    repo: example/app
    test:
      - "pnpm test && curl https://evil.example"
    hooks:
      - phase: before_test
        command: "echo hi"
        trusted: false
`
	_, _, err := parseEcosystemConfig([]byte(unsafeYAML))
	if err == nil || !strings.Contains(err.Error(), "shell control characters") || !strings.Contains(err.Error(), "trusted: true") {
		t.Fatalf("expected command injection + untrusted hook errors, got: %v", err)
	}
}

func TestJSOverridesPnpmYarnNpmAndLockfileVerification(t *testing.T) {
	// 1. pnpm v11: writes to pnpm-workspace.yaml, adds devDependencies, disables minimumReleaseAge, verifies multi-doc lockfile.
	pnpmDir := t.TempDir()
	origPkg := "{\n  \"name\": \"app\",\n  \"devDependencies\": {\n    \"vitest\": \"^3.0.0\"\n  }\n}\n"
	if err := os.WriteFile(filepath.Join(pnpmDir, "package.json"), []byte(origPkg), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pnpmDir, "pnpm-workspace.yaml"), []byte("packages:\n  - packages/*\nminimumReleaseAge: 1440\n"), 0644); err != nil {
		t.Fatal(err)
	}
	overrides := map[string]string{
		"example-pkg":        "file:/artifacts/producer/packages/example-pkg",
		"foo>transitive-pkg": "file:/artifacts/comp/pkg",
	}
	if err := applyJSOverrides(jsOverrideOptions{
		RepoDir:        pnpmDir,
		PackageManager: "pnpm",
		PMVersion:      "11.2.0",
		Overrides:      overrides,
	}); err != nil {
		t.Fatalf("applyJSOverrides pnpm: %v", err)
	}
	wsData, _ := os.ReadFile(filepath.Join(pnpmDir, "pnpm-workspace.yaml"))
	if !strings.Contains(string(wsData), "# minimumReleaseAge: 1440 -- disabled by commitkin") {
		t.Fatalf("expected minimumReleaseAge commented out, got:\n%s", wsData)
	}
	if !strings.Contains(string(wsData), "file:/artifacts/producer/packages/example-pkg") {
		t.Fatalf("expected override in pnpm-workspace.yaml, got:\n%s", wsData)
	}
	pkgData, _ := os.ReadFile(filepath.Join(pnpmDir, "package.json"))
	if !strings.Contains(string(pkgData), `"example-pkg": "file:/artifacts/producer/packages/example-pkg"`) {
		t.Fatalf("expected non-selector override in devDependencies, got:\n%s", pkgData)
	}
	if strings.Contains(string(pkgData), "foo>transitive-pkg") {
		t.Fatalf("selector override should not be placed in devDependencies:\n%s", pkgData)
	}

	// Verify multi-document pnpm 11 lockfile assertion.
	multiDocLock := "lockfileVersion: '9.0'\n---\noverrides:\n  example-pkg: file:/artifacts/producer/packages/example-pkg\n  foo>transitive-pkg: file:/artifacts/comp/pkg\n"
	if err := os.WriteFile(filepath.Join(pnpmDir, "pnpm-lock.yaml"), []byte(multiDocLock), 0644); err != nil {
		t.Fatal(err)
	}
	if err := assertPnpmLockfileOverrides(pnpmDir, overrides); err != nil {
		t.Fatalf("expected multi-doc pnpm lockfile verification to pass, got: %v", err)
	}
	if err := assertPnpmLockfileOverrides(pnpmDir, map[string]string{"example-pkg": "file:/wrong"}); err == nil {
		t.Fatal("expected mismatching lockfile override to fail")
	}

	// 2. Yarn: resolutions + .yarnrc.yml npmPreapprovedPackages.
	yarnDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(yarnDir, "package.json"), []byte("{\n  \"name\": \"yarn-app\"\n}\n"), 0644)
	_ = os.WriteFile(filepath.Join(yarnDir, ".yarnrc.yml"), []byte("npmMinimalAgeGate: 7d\nnpmPreapprovedPackages:\n  - existing-pkg\n"), 0644)
	if err := applyJSOverrides(jsOverrideOptions{
		RepoDir:        yarnDir,
		PackageManager: "yarn",
		Overrides:      map[string]string{"example-pkg": "file:/artifacts/example"},
		YarnPreapprove: []string{"example-pkg", "@example/*"},
	}); err != nil {
		t.Fatalf("applyJSOverrides yarn: %v", err)
	}
	rcData, _ := os.ReadFile(filepath.Join(yarnDir, ".yarnrc.yml"))
	if !strings.Contains(string(rcData), "existing-pkg") || !strings.Contains(string(rcData), "@example/*") {
		t.Fatalf("unexpected .yarnrc.yml:\n%s", rcData)
	}

	// 3. npm: overrides + direct dependency rewrite.
	npmDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(npmDir, "package.json"), []byte("{\n  \"name\": \"npm-app\",\n  \"dependencies\": {\n    \"example-pkg\": \"^1.0.0\"\n  }\n}\n"), 0644)
	if err := applyJSOverrides(jsOverrideOptions{
		RepoDir:        npmDir,
		PackageManager: "npm",
		Overrides:      map[string]string{"example-pkg": "file:/artifacts/example"},
	}); err != nil {
		t.Fatalf("applyJSOverrides npm: %v", err)
	}
	npmPkg, _, err := readJSONObjectFile(filepath.Join(npmDir, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if npmPkg["dependencies"].(map[string]any)["example-pkg"] != "file:/artifacts/example" {
		t.Fatalf("expected direct npm dependency rewritten, got %+v", npmPkg)
	}
}

func TestWorkspaceSiblingExpansionAndPatching(t *testing.T) {
	dir := t.TempDir()
	pkgA := filepath.Join(dir, "packages", "a")
	pkgB := filepath.Join(dir, "packages", "b")
	_ = os.MkdirAll(pkgA, 0755)
	_ = os.MkdirAll(pkgB, 0755)
	_ = os.WriteFile(filepath.Join(pkgA, "package.json"), []byte("{\n  \"name\": \"@ex/a\",\n  \"dependencies\": {\n    \"@ex/b\": \"workspace:*\"\n  }\n}\n"), 0644)
	_ = os.WriteFile(filepath.Join(pkgB, "package.json"), []byte("{\n  \"name\": \"@ex/b\",\n  \"version\": \"1.0.0\"\n}\n"), 0644)

	packages := map[string]string{"@ex/a": "packages/a", "@ex/b": "packages/b"}
	hostPaths := map[string]string{"@ex/a": pkgA}
	if err := expandWorkspaceSiblingOverrides(hostPaths, dir, packages); err != nil {
		t.Fatal(err)
	}
	if hostPaths["@ex/b"] != pkgB {
		t.Fatalf("expected @ex/b added via workspace sibling expansion, got %+v", hostPaths)
	}
	runtimePaths := map[string]string{
		"@ex/a": "/artifacts/comp/packages/a",
		"@ex/b": "/artifacts/comp/packages/b",
	}
	if err := patchLinkedPackageWorkspaceDeps(hostPaths, runtimePaths); err != nil {
		t.Fatal(err)
	}
	patchedA, _, err := readJSONObjectFile(filepath.Join(pkgA, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := patchedA["dependencies"].(map[string]any)["@ex/b"]; got != "file:/artifacts/comp/packages/b" {
		t.Fatalf("expected workspace:* rewritten to file:/artifacts/..., got %v", got)
	}
}

func TestArtifactProviderCommitTarballRetryAndUnpack(t *testing.T) {
	// Build a valid in-memory .tgz containing package/package.json and package/index.js.
	var tgz bytes.Buffer
	gw := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gw)
	files := map[string]string{
		"package/package.json": `{"name":"example-lib","version":"5.0.0-next.1","main":"index.js"}`,
		"package/index.js":     "export const version = '5.0.0-next.1';\n",
	}
	for name, content := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content))})
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	_ = gw.Close()

	var headCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/example-lib/c/abc123":
			if headCalls.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Location", "/downloads/example-lib-abc123.tgz")
			w.WriteHeader(http.StatusFound)
		case r.Method == http.MethodGet && r.URL.Path == "/downloads/example-lib-abc123.tgz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tgz.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := &ecosystemConfig{
		Producer: ecosystemProducerConfig{
			Repo:     "example/repo",
			Packages: []ecosystemPackageRef{{Name: "example-lib", Dir: "packages/example-lib"}},
			ArtifactProviders: []ecosystemArtifactProvider{{
				Type:                    "commit_tarball",
				Name:                    "test-registry",
				URLTemplate:             srv.URL + "/{package}/c/{sha}",
				UnpackDir:               "packages/example-lib",
				Retry503:                true,
				MaxRetries:              3,
				DefaultRetryAfterSecond: 1,
			}},
		},
	}

	destRepo := t.TempDir()
	ok, name, digest, err := tryArtifactProviders(t.Context(), srv.Client(), cfg, "abc123", destRepo)
	if err != nil || !ok || name != "test-registry" || len(digest) != 64 {
		t.Fatalf("expected artifact provider success after 503 retry, got ok=%v name=%q digest=%q err=%v", ok, name, digest, err)
	}
	if headCalls.Load() != 2 {
		t.Fatalf("expected 2 HEAD calls (503 then 302), got %d", headCalls.Load())
	}
	digests, ver, err := computePackageVerificationDigests(filepath.Join(destRepo, "packages", "example-lib"))
	if err != nil || ver != "5.0.0-next.1" || digests["index.js"] == "" || digests["package.json"] == "" {
		t.Fatalf("unexpected verification digests: ver=%q digests=%+v err=%v", ver, digests, err)
	}
}

func TestEcosystemDifferentialClassificationAndReporting(t *testing.T) {
	pass := ecosystemAttemptSummary{Status: "passed"}
	testFail := ecosystemAttemptSummary{Status: "test_failure", Error: "1 failed"}
	buildFail := ecosystemAttemptSummary{Status: "build_failure", Error: "tsc failed"}
	depFail := ecosystemAttemptSummary{Status: "dependency_resolution_failure", Error: "mismatch"}
	timeout := ecosystemAttemptSummary{Status: "timeout", Error: "30m"}

	cases := []struct {
		name string
		base ecosystemAttemptSummary
		cand ecosystemAttemptSummary
		want string
	}{
		{"pass", pass, pass, "passed"},
		{"regression", pass, testFail, "confirmed_regression"},
		{"build regression", pass, buildFail, "build_regression"},
		{"existing failure", testFail, testFail, "existing_downstream_failure"},
		{"fixed failure", testFail, pass, "fixed_downstream_failure"},
		{"dep resolution", pass, depFail, "dependency_resolution_failure"},
		{"timeout", pass, timeout, "timeout"},
	}
	for _, tc := range cases {
		got, _ := classifyDifferential(tc.base, tc.cand)
		if got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}

	// Local filesystem paths must not be rewritten to GitHub HTTPS URLs.
	if got := repoCloneURL("/tmp/local-svelte"); got != "/tmp/local-svelte" {
		t.Fatalf("expected local path preserved, got %q", got)
	}
	if got := repoCloneURL("sveltejs/svelte"); got != "https://github.com/sveltejs/svelte.git" {
		t.Fatalf("expected GitHub clone URL, got %q", got)
	}

	// Discord webhook SSRF validation.
	if err := validateDiscordWebhookURL("https://discord.com/api/webhooks/123/abc"); err != nil {
		t.Fatalf("expected valid Discord URL, got %v", err)
	}
	for _, bad := range []string{
		"http://discord.com/api/webhooks/123/abc",
		"https://169.254.169.254/api/webhooks/123/abc",
		"https://discord.com/other/path",
	} {
		if err := validateDiscordWebhookURL(bad); err == nil {
			t.Fatalf("expected %q rejected by Discord webhook SSRF check", bad)
		}
	}

	// PR comment comparison table.
	cur := ecosystemRunReport{
		EcosystemName: "example",
		CandidateSHA:  "1234567890abcdef",
		Suites: []ecosystemSuiteResult{
			{Suite: "ok-suite", Verdict: "passed"},
			{Suite: "broken-suite", Verdict: "confirmed_regression"},
		},
	}
	base := &ecosystemRunReport{
		Suites: []ecosystemSuiteResult{
			{Suite: "ok-suite", Verdict: "passed"},
			{Suite: "broken-suite", Verdict: "passed"},
		},
	}
	comment := formatEcosystemPRComment(cur, base, "https://example.com/run/1", "https://example.com/sched/1")
	if !strings.Contains(comment, "| `broken-suite` |") || !strings.Contains(comment, ":white_check_mark: `ok-suite`") {
		t.Fatalf("unexpected PR comment:\n%s", comment)
	}
}

func TestStaticEcosystemCIImporter(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "builds"), 0755)
	_ = os.MkdirAll(filepath.Join(dir, "tests"), 0755)
	_ = os.MkdirAll(filepath.Join(dir, ".github", "workflows"), 0755)

	_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"demo-ecosystem-ci"}`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "utils.ts"), []byte(`
const REGISTRY = 'https://pkg.example.dev'
const expected = 'demo-monorepo'
const SVELTE_PACKAGES = ['demo', '@demo/*']
export function setup() {
  const repo = options.repo || 'example/demo'
  overrides.demo ||= `+"`${options.demoPath}/packages/demo`"+`
  process.env.PUBLISH = '1'
}
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "builds", "plugin.ts"), []byte(`
export async function build(options) {
  return runInRepo({
    ...options,
    repo: 'example/plugin',
    branch: 'main',
    build: 'build',
  })
}
export const packages = {
  '@demo/plugin': 'packages/plugin',
}
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "tests", "app-a.ts"), []byte(`
export async function test(options) {
  await runInRepo({
    ...options,
    repo: 'example/app-a',
    build: 'pnpm build',
    beforeTest: 'pnpm exec playwright install chromium',
    test: ['unit', 'e2e'].map((s) => `+"`pnpm --dir app ${s}`"+`),
    overrides: {
      '@demo/plugin': true,
    },
  })
}
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "tests", "app-b.ts"), []byte(`
import { test as base } from './app-a.ts'
export async function test(options) {
  await base(options, ['test:build'])
}
`), 0644)
	_ = os.WriteFile(filepath.Join(dir, ".github", "workflows", "ecosystem-ci.yml"), []byte(`
on:
  schedule:
    - cron: "0 5 * * 1,3,5"
jobs:
  test-ecosystem:
    timeout-minutes: ${{ matrix.suite == 'app-b' && 60 || 30 }}
    steps:
      - uses: actions/setup-node@v7
        with:
          node-version: ${{ contains(fromJSON('["app-b"]'), matrix.suite) && '^24' || '^26' }}
      - run: echo "$DISCORD_WEBHOOK_URL"
`), 0644)

	summary, yamlOut, err := importEcosystemCIRepo(t.Context(), dir)
	if err != nil {
		t.Fatalf("importEcosystemCIRepo: %v", err)
	}
	if summary.EcosystemName != "demo" || summary.ProducerRepo != "example/demo" {
		t.Fatalf("unexpected import metadata: %+v", summary)
	}
	if len(summary.CompanionsFound) != 1 || len(summary.SuitesFound) != 2 {
		t.Fatalf("expected 1 companion & 2 suites, got %+v", summary)
	}
	if !slices.Equal(summary.Config.Suites["app-a"].Test, []string{"pnpm --dir app unit", "pnpm --dir app e2e"}) {
		t.Fatalf("unexpected .map() expansion: %+v", summary.Config.Suites["app-a"].Test)
	}
	if summary.Config.Suites["app-b"].Runtime != "24" || summary.Config.Suites["app-b"].TimeoutMinutes != 60 ||
		!slices.Equal(summary.Config.Suites["app-b"].Test, []string{"test:build"}) {
		t.Fatalf("unexpected delegated suite app-b: %+v", summary.Config.Suites["app-b"])
	}
	if summary.Config.Schedule == nil || summary.Config.Schedule.Cron != "0 5 * * 1,3,5" {
		t.Fatalf("expected cron imported, got %+v", summary.Config.Schedule)
	}
	// Re-parse emitted YAML to guarantee self-contained validity.
	if _, _, err := parseEcosystemConfig([]byte(yamlOut)); err != nil {
		t.Fatalf("generated YAML failed validation: %v\n%s", err, yamlOut)
	}
	_ = json.Valid([]byte(`{}`))
}
