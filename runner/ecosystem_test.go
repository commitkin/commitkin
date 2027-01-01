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
	// Rejects YAML aliases, unsupported adapter, and path escapes.
	badYAML := `
version: 1
kind: ecosystem
name: bad
adapter: unknown-fw
suites_dir: ../outside
producer:
  repo: example/prod
  ecosystem: npm
suites:
  demo: {}
`
	if _, _, err := parseEcosystemConfig([]byte(badYAML)); err == nil ||
		!strings.Contains(err.Error(), "unsupported adapter") ||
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
	res1, err := exportEcosystemSnapshot(t.Context(), srcRepo, "vite", "", snapDir, false)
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

	res2, err := exportEcosystemSnapshot(t.Context(), srcRepo, "vite", "", snapDir, true)
	if err != nil {
		t.Fatalf("refresh snapshot: %v", err)
	}
	if !slices.Equal(res2.Preserved, []string{"tests/alpha.ts"}) {
		t.Fatalf("expected tests/alpha.ts preserved, got preserved=%v updated=%v", res2.Preserved, res2.Updated)
	}
	if !slices.Equal(res2.Updated, []string{"tests/beta.ts"}) {
		t.Fatalf("expected tests/beta.ts updated, got %v", res2.Updated)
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
	pass := ecosystemAttemptSummary{Status: "passed"}
	skip := ecosystemAttemptSummary{Status: "skipped", Skipped: true, SkipReason: "not supported on major 5"}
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
		{"skipped", skip, pass, "skipped"},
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
