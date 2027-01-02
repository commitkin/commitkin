package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAll107EcosystemSuitesMembershipAndByteIdentity(t *testing.T) {
	expected := map[string]struct {
		producerRepo string
		active       []string
		bulkCount    int
		disabled     []string
		builds       []string
	}{
		"svelte": {
			producerRepo: "sveltejs/svelte",
			active: []string{
				"bits-ui", "eslint-plugin-svelte", "language-tools", "layerchart", "mdsvex",
				"melt-ui", "prettier-plugin-svelte", "rollup-plugin-svelte", "shadcn-svelte",
				"skeleton", "storybook", "sv", "svelte-eslint-parser", "svelte-loader",
				"svelte-preprocess", "sveltekit-build", "sveltekit-dev", "sveltia-cms",
				"vite-plugin-svelte",
			},
			bulkCount: 19,
			disabled:  []string{"_carbon-components-svelte", "_histoire", "_selftest"},
			builds:    []string{"builds/language-tools.ts", "builds/rollup-plugin-svelte.ts", "builds/sveltekit.ts", "builds/vite-plugin-svelte.ts"},
		},
		"vitest": {
			producerRepo: "vitest-dev/vitest",
			active: []string{
				"aria-live-capture", "chromatic", "cloudflare-vitest-plugin", "nuxt-test-utils",
				"vitest-benchmark-large", "vitest-browser-examples", "vitest-browser-low-disk",
				"vitest-coverage-large-browser", "vitest-coverage-large-node", "vitest-in-webcontainer",
				"vitest-pool-example", "vitest-reporters-large", "vitest-sonar-reporter", "vitest-vscode",
			},
			bulkCount: 14,
			disabled:  []string{"_selftest"},
		},
		"vite": {
			producerRepo: "vitejs/vite",
			active: []string{
				"analogjs", "astro", "histoire", "iles", "laravel", "marko", "module-federation",
				"netlify-vite-plugin", "nitro", "nuxt", "nx", "quasar", "qwik", "react-router",
				"seedcord", "storybook", "sveltekit", "tanstack-start", "unocss", "vike", "vinext",
				"vite-plugin-cloudflare", "vite-plugin-pwa", "vite-plugin-react", "vite-plugin-rsc",
				"vite-plugin-svelte", "vite-plugin-vue", "vite-setup-catalogue", "vitepress",
				"vitest", "vuepress", "waku",
			},
			bulkCount: 29,
			disabled:  []string{"_selftest", "hydrogen", "ladle", "one", "rakkas", "redwoodjs"},
			builds:    []string{"builds/vite-plugin-react.ts", "builds/vite-plugin-svelte.ts", "builds/vite-plugin-vue.ts"},
		},
		"vue": {
			producerRepo: "vuejs/core",
			active: []string{
				"language-tools", "nuxt", "pinia", "primevue", "quasar", "radix-vue", "router",
				"test-utils", "vant", "vite-plugin-vue", "vitepress", "vue-i18n", "vue-macros",
				"vue-simple-compiler", "vuetify", "vueuse",
			},
			bulkCount: 16,
			disabled:  []string{"_selftest", "naive-ui"},
		},
		"nuxt": {
			producerRepo: "nuxt/nuxt",
			active: []string{
				"bridge", "cli", "content", "devtools", "docus", "elk", "example-layers-monorepo",
				"examples", "fonts", "i18n-module", "icon", "image", "module-builder", "npmx",
				"nuxt-com", "og-image", "pinia", "sanity-module", "scripts", "sitemap", "starter",
				"storybook", "tailwindcss", "test-utils", "ui", "vite-pwa",
			},
			bulkCount: 26,
			disabled:  []string{"_selftest", "antoine-zanardi-portfolio", "histoire", "werewolves-assistant"},
			builds:    []string{"builds/h3.ts", "builds/nitro.ts"},
		},
	}

	totalActive := 0
	totalByteIdenticalSuites := 0

	for eco, want := range expected {
		t.Run(eco, func(t *testing.T) {
			snapDir := filepath.Join("..", "ecosystems", eco)
			cfgPath := filepath.Join(snapDir, ecosystemConfigFile)
			cfg, resolved, digest, err := loadEcosystemConfig(cfgPath)
			if err != nil {
				t.Fatalf("loadEcosystemConfig(%s): %v", cfgPath, err)
			}
			if resolved == "" || len(digest) != 64 {
				t.Fatalf("unexpected resolved/digest: %q %q", resolved, digest)
			}
			if cfg.Adapter != eco || cfg.Producer.Repo != want.producerRepo {
				t.Fatalf("adapter=%q repo=%q want adapter=%q repo=%q", cfg.Adapter, cfg.Producer.Repo, eco, want.producerRepo)
			}

			gotActive := cfg.suiteNames()
			if !slices.Equal(gotActive, want.active) {
				t.Fatalf("active suites mismatch:\ngot:  %v\nwant: %v", gotActive, want.active)
			}
			if gotBulk := len(cfg.bulkSuiteNames()); gotBulk != want.bulkCount {
				t.Fatalf("bulk suite count = %d, want %d", gotBulk, want.bulkCount)
			}
			if !slices.Equal(cfg.DisabledSuites, want.disabled) {
				t.Fatalf("disabled suites mismatch:\ngot:  %v\nwant: %v", cfg.DisabledSuites, want.disabled)
			}

			// Verify PROVENANCE.json SHA-256 digests match every vendored file byte-for-byte.
			provBytes, err := os.ReadFile(filepath.Join(snapDir, provenanceFileName))
			if err != nil {
				t.Fatalf("read PROVENANCE.json: %v", err)
			}
			var prov ecosystemProvenance
			if err := json.Unmarshal(provBytes, &prov); err != nil {
				t.Fatalf("parse PROVENANCE.json: %v", err)
			}
			if prov.PinnedCommit == "" || len(prov.PinnedCommit) != 40 {
				t.Fatalf("expected 40-char pinned commit in PROVENANCE.json, got %q", prov.PinnedCommit)
			}

			provByPath := map[string]provenanceFileRecord{}
			for _, f := range prov.Files {
				provByPath[f.Path] = f
				full := filepath.Join(snapDir, filepath.FromSlash(f.Path))
				data, err := os.ReadFile(full)
				if err != nil {
					t.Fatalf("read vendored file %s: %v", f.Path, err)
				}
				if gotSum := sha256Hex(data); gotSum != f.SHA256 {
					t.Fatalf("SHA-256 mismatch for %s: disk=%s provenance=%s", f.Path, gotSum, f.SHA256)
				}
			}

			for _, suite := range want.active {
				rel := "tests/" + suite + ".ts"
				rec, ok := provByPath[rel]
				if !ok {
					t.Fatalf("missing provenance record for %s", rel)
				}
				if rec.ReuseStatus != "byte_identical" {
					t.Fatalf("expected %s byte_identical, got %q", rel, rec.ReuseStatus)
				}
				totalByteIdenticalSuites++
			}
			for _, b := range want.builds {
				if _, ok := provByPath[b]; !ok {
					t.Fatalf("missing provenance record for companion build %s", b)
				}
			}
			totalActive += len(gotActive)
		})
	}

	if totalActive != 107 {
		t.Fatalf("expected exactly 107 active suites across 5 ecosystems, got %d", totalActive)
	}
	if totalByteIdenticalSuites != 107 {
		t.Fatalf("expected 107/107 byte-identical active suite files, got %d", totalByteIdenticalSuites)
	}
}

func TestEcosystemConfigValidationAnd108thSuiteExtensibility(t *testing.T) {
	// Rejects YAML aliases, invalid override_mode, and path escapes.
	badYAML := `
version: 1
kind: ecosystem
name: bad
suites_dir: ../outside
producer:
  repo: example/prod
  ecosystem: npm
  override_mode: bogus
suites:
  demo: {}
`
	if _, _, err := parseEcosystemConfig([]byte(badYAML)); err == nil ||
		!strings.Contains(err.Error(), "unsupported override_mode") ||
		!strings.Contains(err.Error(), "escapes repository root") {
		t.Fatalf("expected validation errors, got: %v", err)
	}

	aliasYAML := "defaults: &d\n  runtime: \"24\"\nsuites:\n  a: *d\n"
	if _, _, err := parseEcosystemConfig([]byte(aliasYAML)); err == nil || !strings.Contains(err.Error(), "aliases") {
		t.Fatalf("expected YAML alias rejection, got: %v", err)
	}

	// Prove adding a conventional 108th suite requires ONLY adding tests/custom-app.ts
	// and registering it in ecosystem.yml — zero core runner changes!
	tmpDir := t.TempDir()
	if err := copyTree(filepath.Join("..", "ecosystems", "vite"), tmpDir, false); err != nil {
		t.Fatal(err)
	}
	newSuitePath := filepath.Join(tmpDir, "tests", "custom-108th-app.ts")
	newSuiteBody := `import { runInRepo } from '../utils.ts'
import type { RunOptions } from '../types.d.ts'

export async function test(options: RunOptions) {
	await runInRepo({
		...options,
		repo: 'example/custom-108th-app',
		build: 'build',
		test: 'test',
	})
}
`
	if err := os.WriteFile(newSuitePath, []byte(newSuiteBody), 0644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmpDir, ecosystemConfigFile)
	origBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(origBytes), "    waku: {}", "    waku: {}\n    custom-108th-app: {}", 1)
	if err := os.WriteFile(cfgPath, []byte(updated), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadEcosystemConfig(cfgPath)
	if err != nil {
		t.Fatalf("expected 108th suite to validate with zero core changes, got: %v", err)
	}
	if len(cfg.Suites) != 33 {
		t.Fatalf("expected 33 suites (32 vite + 1 custom), got %d", len(cfg.Suites))
	}
	rs, err := cfg.resolveSuite("custom-108th-app")
	if err != nil || rs.Module != "tests/custom-108th-app.ts" {
		t.Fatalf("unexpected resolved 108th suite: %+v err=%v", rs, err)
	}
}

func TestEcosystemSnapshotAndRefreshPreservesLocalEdits(t *testing.T) {
	// Create a synthetic upstream *-ecosystem-ci repository.
	srcRepo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(srcRepo, ".github", "workflows"), 0755)
	_ = os.MkdirAll(filepath.Join(srcRepo, "tests"), 0755)
	_ = os.WriteFile(filepath.Join(srcRepo, "LICENSE"), []byte("MIT License\n"), 0644)
	_ = os.WriteFile(filepath.Join(srcRepo, ".github", "workflows", "ecosystem-ci-selected.yml"), []byte(`
on:
  workflow_dispatch:
    inputs:
      suite:
        options:
          - alpha
          - beta
jobs:
  run:
    timeout-minutes: 30
`), 0644)
	_ = os.WriteFile(filepath.Join(srcRepo, "tests", "alpha.ts"), []byte("export async function test() { /* v1 */ }\n"), 0644)
	_ = os.WriteFile(filepath.Join(srcRepo, "tests", "beta.ts"), []byte("export async function test() { /* v1 */ }\n"), 0644)
	_ = os.WriteFile(filepath.Join(srcRepo, "tests", "_selftest.ts"), []byte("export async function test() {}\n"), 0644)

	snapDir := filepath.Join(t.TempDir(), "snap")
	res1, err := exportEcosystemSnapshot(t.Context(), srcRepo, "vite", "vitejs/vite", "", snapDir, false)
	if err != nil {
		t.Fatalf("initial snapshot: %v", err)
	}
	if len(res1.Provenance.ActiveSuites) != 2 || !slices.Equal(res1.Provenance.DisabledSuites, []string{"_selftest"}) {
		t.Fatalf("unexpected initial snapshot: %+v", res1.Provenance)
	}

	// Maintainer edits alpha.ts locally; upstream updates both alpha.ts and beta.ts.
	localEdit := "export async function test() { /* local maintainer edit */ }\n"
	if err := os.WriteFile(filepath.Join(snapDir, "tests", "alpha.ts"), []byte(localEdit), 0644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcRepo, "tests", "alpha.ts"), []byte("export async function test() { /* upstream v2 */ }\n"), 0644)
	_ = os.WriteFile(filepath.Join(srcRepo, "tests", "beta.ts"), []byte("export async function test() { /* upstream v2 */ }\n"), 0644)

	res2, err := exportEcosystemSnapshot(t.Context(), srcRepo, "vite", "vitejs/vite", "", snapDir, true)
	if err != nil {
		t.Fatalf("refresh snapshot: %v", err)
	}
	if !slices.Equal(res2.Preserved, []string{"tests/alpha.ts"}) {
		t.Fatalf("expected tests/alpha.ts preserved, got preserved=%v updated=%v", res2.Preserved, res2.Updated)
	}
	if !slices.Equal(res2.Updated, []string{"tests/beta.ts"}) {
		t.Fatalf("expected tests/beta.ts updated, got %v", res2.Updated)
	}
	manifest := filepath.Join(snapDir, ecosystemConfigFile)
	data, _ := os.ReadFile(manifest)
	data = []byte(strings.Replace(string(data), "memory: 8g", "memory: 6g", 1))
	if err := os.WriteFile(manifest, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := exportEcosystemSnapshot(t.Context(), srcRepo, "vite", "vitejs/vite", "", snapDir, true); err != nil {
		t.Fatal(err)
	}
	current, _, _, err := loadEcosystemConfig(manifest)
	if err != nil || current.Defaults.Memory != "6g" {
		t.Fatalf("manifest changed: %v %v", current, err)
	}
	gotAlpha, _ := os.ReadFile(filepath.Join(snapDir, "tests", "alpha.ts"))
	if string(gotAlpha) != localEdit {
		t.Fatalf("local edit was overwritten: %q", string(gotAlpha))
	}
	gotBeta, _ := os.ReadFile(filepath.Join(snapDir, "tests", "beta.ts"))
	if !strings.Contains(string(gotBeta), "upstream v2") {
		t.Fatalf("beta.ts was not refreshed: %q", string(gotBeta))
	}
}

func TestEcosystemDifferentialClassificationAndReporting(t *testing.T) {
	pass := ecosystemAttemptSummary{Status: "passed", ProducerDigest: "base", ResolvedRevisions: map[string]string{"example/app": "frozen"}, Verification: ecosystemVerificationResult{Checked: true, Verified: true}}
	skip := ecosystemAttemptSummary{Status: "skipped", Skipped: true, SkipReason: "not supported on major 5"}
	testFail := pass
	testFail.Status, testFail.ProducerDigest, testFail.FailedPhase = "test_failure", "candidate", "test"
	testFail.Phases = []ecosystemPhaseResult{{Phase: "test", Command: "test", ExitCode: 1, OutputTail: "Assertion failed in foo"}}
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
		{"skipped", skip, pass, "skipped"},
		{"unconfirmed test", pass, testFail, "inconclusive"},
		{"unconfirmed build", pass, buildFail, "inconclusive"},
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

	if verdict, _ := classifyDifferential(pass, testFail, testFail, pass); verdict != "confirmed_regression" {
		t.Fatal(verdict)
	}
	other := testFail
	other.Phases = []ecosystemPhaseResult{{Phase: "test", Command: "test", ExitCode: 1, OutputTail: "Assertion failed in bar"}}
	for _, repeat := range []ecosystemAttemptSummary{other, timeout, depFail, buildFail} {
		if verdict, _ := classifyDifferential(pass, testFail, repeat, pass); verdict != "inconclusive" {
			t.Fatal(verdict)
		}
	}
	if classifySingleStatus(testFail) != "test_failure" || classifySingleStatus(buildFail) != "build_failure" {
		t.Fatal("single failure was attributed to the producer")
	}
	if got := classifySingleStatus(skip); got != "skipped" {
		t.Fatalf("expected skipped verdict, got %q", got)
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


func TestEcosystemGenericMultiProducerAndCommandConfig(t *testing.T) {
	// Verify a brand-new multi-producer TS repo (like Rstack) and a Ruby command-mode
	// repo (like Puma) validate purely from normal YAML config with zero hardcoded adapters.
	multiProducerYAML := `
version: 1
kind: ecosystem
name: rstack
source:
  repo: rstackjs/rstack-ecosystem-ci
  sha: 894735afe9f08cb019c9c4c8c44de9ee01cc52be
producer:
  repo: web-infra-dev/rsbuild
  ecosystem: npm
  packages_dir: packages
  primary_packages:
    - "@rsbuild/core"
  path_option: rsbuildPath
defaults:
  runtime: "24"
  timeout_minutes: 30
suites:
  rsbuild/modernjs: {}
  rspack/modernjs:
    producer:
      repo: web-infra-dev/rspack
      primary_packages:
        - "@rspack/core"
      path_option: rspackPath
`
	cfg, _, err := parseEcosystemConfig([]byte(multiProducerYAML))
	if err != nil {
		t.Fatalf("parse multi-producer config: %v", err)
	}
	rs1, err := cfg.resolveSuite("rsbuild/modernjs")
	if err != nil || rs1.Producer.Repo != "web-infra-dev/rsbuild" || rs1.Module != "tests/rsbuild/modernjs.ts" {
		t.Fatalf("unexpected rsbuild/modernjs: %+v err=%v", rs1, err)
	}
	rs2, err := cfg.resolveSuite("rspack/modernjs")
	if err != nil || rs2.Producer.Repo != "web-infra-dev/rspack" || rs2.Module != "tests/rspack/modernjs.ts" {
		t.Fatalf("unexpected rspack/modernjs: %+v err=%v", rs2, err)
	}

	rubyYAML := `
version: 1
kind: ecosystem
name: puma
source:
  repo: puma/puma-ecosystem
  sha: 2c99980a5e41217c694efe54eace53553440ba61
producer:
  repo: puma/puma
  ecosystem: ruby
  default_branch: main
  build_commands:
    - ruby -C ext/puma_http11 extconf.rb
    - make -C ext/puma_http11
defaults:
  image: ruby:3.4-bookworm
  timeout_minutes: 15
  command: ./bin/run-app "$COMMITKIN_SUITE" --puma-path "$COMMITKIN_PRODUCER_DIR"
suites:
  sinatra:
    repo: sinatra/sinatra
    apt_packages: [libxml2-dev, libxslt-dev]
  solid-queue: {}
`
	rcfg, _, err := parseEcosystemConfig([]byte(rubyYAML))
	if err != nil {
		t.Fatalf("parse ruby command config: %v", err)
	}
	s1, err := rcfg.resolveSuite("sinatra")
	if err != nil || s1.Image != "ruby:3.4-bookworm" || s1.Module != "" || s1.Command == "" || len(s1.AptPackages) != 2 {
		t.Fatalf("unexpected sinatra suite: %+v err=%v", s1, err)
	}
	s2, err := rcfg.resolveSuite("solid-queue")
	if err != nil || s2.Image != "ruby:3.4-bookworm" || s2.Module != "" || s2.Command == "" {
		t.Fatalf("unexpected solid-queue suite: %+v err=%v", s2, err)
	}
}

func TestEcosystemCommandModeExecutionAndVerification(t *testing.T) {
	staged := t.TempDir()
	work := t.TempDir()
	artifacts := t.TempDir()
	prodDir := filepath.Join(artifacts, "producer")
	if err := os.MkdirAll(prodDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prodDir, "marker.txt"), []byte("candidate-v2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "run.sh"), []byte("#!/bin/sh\ngrep -q candidate-v2 \"$COMMITKIN_PRODUCER_DIR/marker.txt\"\n"), 0755); err != nil {
		t.Fatal(err)
	}

	r := newEcosystemRuntimeRunner("host", t.TempDir(), false)
	verifyCmd := `printf '{"verified":true,"downstream_repo":"example/fixture","resolved_revisions":{"example/fixture":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"packages":{"demo":{"expected_mode":"local","verified":true,"resolved_copies":[{"path":"%s","matched":true}]}}}\n' "$COMMITKIN_PRODUCER_DIR" > "$COMMITKIN_VERIFY_OUT"`

	res, err := r.run(t.Context(), ecosystemExecRequest{
		Label:          "cmd-pass",
		CommandMode:    true,
		Command:        "./run.sh",
		VerifyCommand:  verifyCmd,
		ProducerDigest: "digest-abc",
		SourceRepo:     "example/ecosystem",
		SourceSHA:      strings.Repeat("a", 40),
		StagedDir:      staged,
		WorkHostDir:    work,
		ArtifactsDir:   artifacts,
		Spec: ecosystemWorkerSpec{
			Action:         "run_suite",
			Suite:          "demo",
			ProducerCommit: strings.Repeat("b", 40),
		},
	})
	if err != nil || res.Status != "passed" || !res.Verification.Checked || !res.Verification.Verified {
		t.Fatalf("expected verified pass, got: %+v err=%v", res, err)
	}

	// Missing/failing verification must produce dependency_resolution_failure, never pass.
	resFail, err := r.run(t.Context(), ecosystemExecRequest{
		Label:          "cmd-unverified",
		CommandMode:    true,
		Command:        "./run.sh",
		VerifyCommand:  `printf '{"verified":false,"errors":["registry fallback detected"]}\n' > "$COMMITKIN_VERIFY_OUT"; exit 1`,
		ProducerDigest: "digest-abc",
		SourceRepo:     "example/ecosystem",
		SourceSHA:      strings.Repeat("a", 40),
		StagedDir:      staged,
		WorkHostDir:    t.TempDir(),
		ArtifactsDir:   artifacts,
		Spec: ecosystemWorkerSpec{
			Action:         "run_suite",
			Suite:          "demo",
			ProducerCommit: strings.Repeat("b", 40),
		},
	})
	if err != nil || resFail.Status != "dependency_resolution_failure" || resFail.FailedPhase != "verify_overrides" {
		t.Fatalf("expected dependency_resolution_failure, got: %+v err=%v", resFail, err)
	}
}

func TestEcosystemCompatModuleResolutionPatterns(t *testing.T) {
	mode := os.Getenv("COMMITKIN_TEST_ECOSYSTEM_RUNTIME")
	if mode == "" {
		mode = "host"
	}
	staged := t.TempDir()
	// 1. Nested re-export importing ../../utils and @actions/cache (Rstack pattern)
	_ = os.MkdirAll(filepath.Join(staged, "tests", "shared"), 0755)
	_ = os.MkdirAll(filepath.Join(staged, "tests", "rsbuild"), 0755)
	_ = os.WriteFile(filepath.Join(staged, "tests", "shared", "modernjs.ts"), []byte(`
import { restoreCache, saveCache } from '@actions/cache'
import { state, cd } from '../../utils'
export async function test() {
	if (typeof restoreCache !== 'function' || typeof saveCache !== 'function') throw Error('missing cache shim')
	if (typeof cd !== 'function') throw Error('missing cd export')
	if (!state.stagedDir) throw Error('missing state')
}
export const skip = 'verified nested re-export'
`), 0644)
	_ = os.WriteFile(filepath.Join(staged, "tests", "rsbuild", "modernjs.ts"), []byte(`export { test, skip } from '../shared/modernjs'`+"\n"), 0644)

	// 2. defineTest wrapper exporting default function (WebContainer pattern)
	_ = os.MkdirAll(filepath.Join(staged, "src"), 0755)
	_ = os.WriteFile(filepath.Join(staged, "src", "test.ts"), []byte(`
import { state } from './utils'
export function defineTest(opts: any) {
	return async function test(runOpts: any) {
		if (!state.stagedDir || !opts.marker || !runOpts.workspace) throw Error('bad wrapper args')
	}
}
`), 0644)
	_ = os.WriteFile(filepath.Join(staged, "tests", "starters.ts"), []byte(`
import { defineTest } from '../src/test'
export default defineTest({ marker: 'webcontainer-ok' })
export const skip = 'verified default defineTest'
`), 0644)

	// 3. Sibling delegation (SvelteKit pattern)
	_ = os.WriteFile(filepath.Join(staged, "tests", "kit-dev.ts"), []byte(`
export async function test(_opts: any, tasks = ['dev']) {
	if (!Array.isArray(tasks)) throw Error('bad tasks')
}
export const skip = 'verified sibling delegation'
`), 0644)
	_ = os.WriteFile(filepath.Join(staged, "tests", "kit-build.ts"), []byte(`
import { test as dev, skip } from './kit-dev'
export { skip }
export async function test(opts: any) { await dev(opts, ['build']) }
`), 0644)

	r := newEcosystemRuntimeRunner(mode, t.TempDir(), false)
	for _, tc := range []struct {
		suite  string
		module string
		want   string
	}{
		{"rsbuild/modernjs", "tests/rsbuild/modernjs.ts", "verified nested re-export"},
		{"starters", "tests/starters.ts", "verified default defineTest"},
		{"kit-build", "tests/kit-build.ts", "verified sibling delegation"},
	} {
		t.Run(tc.suite, func(t *testing.T) {
			work := t.TempDir()
			_ = os.Chmod(work, 0777)
			res, err := r.run(t.Context(), ecosystemExecRequest{
				NodeMajor:   "26",
				StagedDir:   staged,
				WorkHostDir: work,
				Spec: ecosystemWorkerSpec{
					Action:   "plan_suite",
					Suite:    tc.suite,
					Module:   tc.module,
					Producer: ecosystemProducerConfig{Repo: "example/lib", Ecosystem: "npm"},
				},
			})
			if err != nil || !res.Skipped || res.SkipReason != tc.want {
				t.Fatalf("pattern %s failed: res=%+v err=%v", tc.suite, res, err)
			}
		})
	}
}
