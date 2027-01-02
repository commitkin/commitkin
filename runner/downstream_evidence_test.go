package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownstreamFixRequiresFourComparableAttempts(t *testing.T) {
	base := suiteAttemptRecord{Status: "fail", CheckKind: "test", FailedPhase: "test", FailureSignature: "assertion", ManifestSHA256: "a", InstalledSHA256: "1", DependenciesSHA256: "same", TestsSHA256: "ids"}
	candidate := suiteAttemptRecord{Status: "pass", CheckKind: "test", ManifestSHA256: "b", InstalledSHA256: "2", DependenciesSHA256: "same", TestsSHA256: "ids"}
	for _, idx := range []int{2, 3} {
		for _, field := range []string{"tests", "manifest", "dependencies", "runtime"} {
			attempts := []suiteAttemptRecord{base, candidate, candidate, base}
			switch field {
			case "tests":
				attempts[idx].TestsSHA256 = "other"
			case "manifest":
				attempts[idx].ManifestSHA256 = "other"
			case "dependencies":
				attempts[idx].DependenciesSHA256 = "other"
			case "runtime":
				attempts[idx].RuntimeABI = "other"
			}
			if v, _, _, _, _ := classifySuiteVerdict(attempts); v == "fixed" {
				t.Errorf("accepted changed %s on attempt %d", field, idx+1)
			}
		}
	}
}

func TestDownstreamPlannerBoundaries(t *testing.T) {
	for _, eco := range []string{"python", "go", "rust", "php"} {
		if _, err := parseDownstreamCIConfig([]byte("version: 1\necosystem: " + eco + "\nsuites:\n  app:\n    repo: owner/app\n")); err == nil {
			t.Errorf("accepted %s", eco)
		}
		if _, _, _, err := inferProducerEcosystemAndPackages(nil, eco, []producerPackageSpec{{Name: "pkg"}}); err == nil {
			t.Errorf("inferred %s", eco)
		}
	}
	app := releaseCheckout(t, tree{"package.json": regularFile([]byte(`{"name":"app"}`))})
	producer := releaseCheckout(t, tree{
		"package.json":   regularFile([]byte(`{"name":"lib"}`)),
		"data/auth.json": regularFile([]byte("original")),
		".commitkin.yml": regularFile([]byte(`version: 1
producer:
  workdir: tools
  build: my-build
suites:
  app:
    path: ` + app + `
    workdir: web
    setup: my-setup
    before_build: my-first
    build: my-second
    before_test: my-third
    test:
      - cmd: my-test
        workdir: nested
    after_test: my-last
`)),
	})
	t.Chdir(producer)
	if code, out, _ := cliOutput(t, "init", "--suite", "alpha/app@main", "--suite", "bravo/app@main", "--json"); code != 2 || !strings.Contains(out, "duplicate generated suite") {
		t.Fatal(code, out)
	}
	code, out, stderr := cliOutput(t, "plan", "--human")
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	for _, needle := range []string{"(cwd tools): my-build", "my-setup", "my-first", "my-second", "my-third", "(cwd web/nested): my-test", "my-last"} {
		if !strings.Contains(out, needle) {
			t.Errorf("missing %s in %s", needle, out)
		}
	}
	if err := os.WriteFile("data/auth.json", []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []string{"WORKTREE", "HEAD"} {
		base := "HEAD"
		if candidate == "HEAD" {
			runGit(t, producer, "commit", "-am", "edit excluded file")
			base = "HEAD^"
		}
		code, out, _ = cliOutput(t, "plan", "--json", "--base", base, "--candidate", candidate)
		if code != 2 || !strings.Contains(out, "data/auth.json") || !strings.Contains(out, "excluded") {
			t.Fatal(code, out)
		}
	}
	if code, out, _ := cliOutput(t, "replay", "missing", "--json", "--offline-setup", "--allow-setup"); code != 2 || !strings.Contains(out, "requires --cache-dir") {
		t.Fatal(code, out)
	}
	if _, err := runCachedStage(t.Context(), "", true, "", "", func(string) error { t.Fatal("offline stage started"); return nil }); err == nil {
		t.Fatal("accepted offline setup without a cache")
	}
}

func TestDownstreamEvidenceBoundaries(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("requires node:24-bookworm")
	}
	app := releaseCheckout(t, tree{
		"package.json":     regularFile([]byte(`{"name":"app"}`)),
		"lib/package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"lib/index.js":     regularFile([]byte("module.exports='vendored'")),
		"test.js": regularFile([]byte(`const test=require('node:test');
const fs=require('node:fs');
const mode=process.env.CASE;
if(!fs.existsSync('generated')) throw Error('setup output lost');
if(mode==='resolution') require.resolve('lib');
else if(mode!=='phase') {
  if(mode==='temporary') {
    const file=require.resolve('lib'), orig=fs.readFileSync(file);
    fs.writeFileSync(file,'module.exports=42'); require('lib'); fs.writeFileSync(file,orig);
  } else require('lib');
}
const name=mode==='selection'?require('lib'):'executes';
test(name,{skip:mode==='skipped'},()=>{});
if(mode==='different-skip')test.skip(require('lib'),()=>{});
`)),
		"esm.mjs": regularFile([]byte(`import test from 'node:test';import lib from 'lib/entry.mjs'; test('consumer',()=>{if(!lib)throw Error()})`)),
	})
	expected := map[string]string{"control": "pass", "resolution": "inconclusive", "phase": "inconclusive", "temporary": "inconclusive", "skipped": "skipped", "selection": "inconclusive", "different-skip": "inconclusive", "unrecognized": "unsupported", "replaced": "setup_error", "esm": "pass", "timeout": "timeout", "unrelated": "setup_error"}
	var config strings.Builder
	config.WriteString("version: 1\nsuites:\n")
	for name := range expected {
		fmt.Fprintf(&config, "  %s:\n    path: %s\n    env:\n      CASE: %q\n", name, app, name)
		if name == "timeout" {
			config.WriteString("    setup:\n      - cmd: sleep 30\n        timeout: 1s\n")
		} else {
			config.WriteString("    setup: mkdir node_modules && cp -R lib node_modules/lib && touch generated\n")
		}
		switch name {
		case "replaced":
			config.WriteString("    before_test: cp lib/index.js node_modules/lib/index.js\n")
		case "phase":
			config.WriteString("    build: node -e \"require('lib')\"\n    after_test: node -e \"require('lib')\"\n")
		case "unrelated":
			config.WriteString("    after_test: mkdir node_modules/extra && cp package.json node_modules/extra\n")
		}
		switch name {
		case "unrecognized":
			config.WriteString("    test: node -e \"require('lib')\"\n")
		case "esm":
			config.WriteString("    test: node --test esm.mjs\n")
		default:
			config.WriteString("    test: node --test --test-reporter=tap test.js\n")
		}
	}
	producer := releaseCheckout(t, tree{
		"package.json":                 regularFile([]byte(`{"private":true,"workspaces":["packages/*"]}`)),
		"packages/lib/package.json":    regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"packages/lib/entry.mjs":       regularFile([]byte("export default true")),
		"packages/lib/index.js":        regularFile([]byte("module.exports='first'")),
		"packages/unused/package.json": regularFile([]byte(`{"name":"unused","version":"1.0.0"}`)),
		".commitkin.yml":               regularFile([]byte(config.String())),
	})
	t.Chdir(producer)
	if err := os.WriteFile("packages/lib/index.js", []byte("module.exports='second'"), 0644); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := cliOutput(t, "check", "--allow-setup", "--json", "--concurrency", "3")
	var report downstreamCheckReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || len(report.Suites) != len(expected) {
		t.Fatal(code, report.Error, stderr)
	}
	for _, suite := range report.Suites {
		if suite.ElapsedMs <= 0 || suite.Verdict != expected[suite.Name] {
			t.Errorf("%s: want %s, got %s, reason %s, attempts %+v", suite.Name, expected[suite.Name], suite.Verdict, suite.Reason, suite.Attempts)
		}
	}
}

func TestDownstreamProducerFailures(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("requires node:24-bookworm")
	}
	app := releaseCheckout(t, tree{
		"package.json":     regularFile([]byte(`{"name":"app"}`)),
		"lib/package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"test.js":          regularFile([]byte(`require("lib");require("node:test")("loaded",()=>{});`)),
	})
	producer := releaseCheckout(t, tree{
		"package.json":   regularFile([]byte(`{"name":"lib","version":"1.0.0","files":["index.js"]}`)),
		"index.js":       regularFile([]byte("module.exports=true")),
		".commitkin.yml": regularFile([]byte("version: 1\nsuites:\n  app:\n    path: " + app + "\n    setup: mkdir node_modules && cp -R lib node_modules/lib\n    test: node --test test.js\n")),
	})
	t.Chdir(producer)
	for _, tc := range []struct {
		name, file, contents, verdict string
		offline                       bool
	}{
		{"stale", "src.ts", "export const ok=false", "setup_error", false},
		{"offline", "package-lock.json", "{}", "setup_error", true},
		{"malformed", "package.json", "{", "setup_error", false},
		{"dependency", "package.json", `{"name":"lib","version":"1.0.0","dependencies":{"new-dependency":"1.0.0"}}`, "unsupported", false},
		{"compile", "package.json", `{"name":"lib","version":"1.0.0","scripts":{"build":"echo compilation-failed && exit 1"}}`, "build_regression", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(tc.file, []byte(tc.contents), 0644); err != nil {
				t.Fatal(err)
			}
			args := []string{"check", "--allow-setup", "--json", "--cache-dir", filepath.Join(t.TempDir(), "cache")}
			if tc.offline {
				args = append(args, "--offline-setup")
			}
			code, out, _ := cliOutput(t, args...)
			var r downstreamCheckReport
			if json.Unmarshal([]byte(out), &r) != nil || r.Verdict != tc.verdict || (code == 1) != (tc.verdict == "build_regression") {
				t.Fatal(code, out)
			}
			if code == 1 && len(r.ProducerBuilds) != 4 {
				t.Fatal("missing confirmation", out)
			}
			if tc.file == "package.json" {
				runGit(t, producer, "restore", "--", tc.file)
			} else if err := os.Remove(tc.file); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDownstreamDiscoveryPreview(t *testing.T) {
	files := tree{}
	for file, data := range rubyAppFiles() {
		files["apps/web/"+file] = data
	}
	dir := releaseCheckout(t, files)
	web := localDiscovery(t, "ruby", "example-gem", dir).Consumers[0]
	producer := releaseCheckout(t, tree{"example-gem.gemspec": regularFile([]byte("Gem::Specification.new {}"))})
	t.Chdir(producer)
	args := []string{"check", dir, "--consumer-sha", web.Revision, "--consumer-workdir", web.Workdir, "--expect-config", web.ConfigSHA256, "--package", "example-gem", "--json"}
	code, out, _ := cliOutput(t, args...)
	var plan downstreamPlanReport
	if code != 0 || json.Unmarshal([]byte(out), &plan) != nil || len(plan.Suites) != 1 || plan.Suites[0].Workdir != "apps/web" || plan.Suites[0].Test[0].Shell != web.TestCommand {
		t.Fatal(code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, downstreamFile), []byte("version: 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := cliOutput(t, append(args, "--allow-setup")...); code != 2 || !strings.Contains(out, "changed or is unavailable") {
		t.Fatal(code, out)
	}
}

func TestDownstreamBridgeReplay(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("requires node:24-bookworm")
	}
	ctx := localOutput(t.Context(), false)
	srcSHA, appSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	app := map[string]string{
		"package.json":        `{"name":"app","scripts":{"build":"test -f before-build && touch built","test:framework":"node --test test.js"}}`,
		"vendor/package.json": `{"name":"lib","version":"1.0.0"}`,
		"test.js":             `const fs=require('node:fs');const test=require('node:test');const lib=require('lib');test("uses callbacks",()=>{if(!lib || !fs.existsSync("before-test") || !fs.existsSync("patched"))throw Error('missing callback')})`,
	}
	src := map[string]string{
		"utils.ts": `export async function runInRepo(opts: any) { return opts; }`,
		"tests/_shared.ts": `import { runInRepo } from '../utils.ts';
import fs from 'node:fs';
export async function test(options: any) {
  await runInRepo({...options, repo:'demo/app',branch:'main',
    beforeInstall(){fs.writeFileSync('installed','yes')},
    beforeBuild(){fs.writeFileSync('before-build','yes')},
    build:'build', patchFiles:{patched:'yes'},
    beforeTest(){if(!fs.existsSync('built'))throw Error('missing build');fs.writeFileSync('before-test','yes')},
    test:'test:framework'});
}`,
		"tests/one/demo.ts": `export { test } from '../_shared.ts';`,
		"tests/two/demo.ts": `export { test } from '../_shared.ts';`,
		"tests/multiple.ts": `import { runInRepo } from '../utils.ts';export async function test(){await runInRepo({repo:'demo/app'});await runInRepo({repo:'demo/other'})}`,
		"tests/helper.ts":   `import { runInRepo, cd } from '../utils.ts';export async function test(){await runInRepo({repo:'demo/app',branch:'main',beforeInstall(){cd('dir')},test:'test'})}`,
	}
	archive := func(prefix string, files map[string]string) []byte {
		tar, err := os.ReadFile(prefixedArchive(t, prefix+"/", files))
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err = gz.Write(tar); err != nil {
			t.Fatal(err)
		}
		if err = gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	archives := map[string][]byte{
		"/demo/suites/tar.gz/" + srcSHA: archive("suites-"+srcSHA, src),
		"/demo/app/tar.gz/" + appSHA:    archive("app-"+appSHA, app),
	}
	var replaying atomic.Bool
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		data, ok := archives[req.URL.Path]
		if !ok {
			if req.URL.Path != "/repos/demo/app/commits/main" || replaying.Load() {
				return nil, fmt.Errorf("unexpected mutable request %s", req.URL.Path)
			}
			data = []byte(`{"sha":"` + appSHA + `"}`)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"index.js":     regularFile([]byte("module.exports=true")),
		downstreamFile: regularFile([]byte(`version: 1
producer:
  env:
    MODE: verified
  build: test "$MODE" = verified
sources:
  - name: shared
    repo: demo/suites
    ref: ` + srcSHA + `
    overrides:
      setup: test -f installed && mkdir node_modules && cp -R vendor node_modules/lib
`)),
	})
	t.Chdir(producer)
	o := checkOptions{concurrency: 2, cacheDir: filepath.Join(t.TempDir(), "cache")}
	plan, _, err := buildStaticPlan(ctx, client, o.planOptions)
	if err != nil || len(plan.Suites) != 4 {
		t.Fatal(err, plan)
	}
	var rep downstreamCheckReport
	rep.Producer, rep.Sources = plan.Producer, plan.Sources
	if err := executeDownstreamPlan(ctx, client, o, plan, &rep); err != nil {
		t.Fatal(err)
	}
	for _, s := range rep.Suites {
		want := "pass"
		if s.Name == "shared:tests/multiple" || s.Name == "shared:tests/helper" {
			want = "unsupported"
		}
		if s.Verdict != want {
			t.Fatalf("%s want %s, got %s: %s (%+v)", s.Name, want, s.Verdict, s.Reason, s.Attempts)
		}
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var saved downstreamCheckReport
	if err = json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	replaying.Store(true)
	saved.Producer.Image = "example:unavailable"
	issues, pinned := validateReplayInputs(ctx, client, saved, []string{"shared:tests/two/demo"})
	if len(issues) != 0 || len(pinned.Suites) != 1 || pinned.Suites[0].Ref != appSHA {
		t.Fatal(issues, pinned)
	}
	o.offline = true
	var replay downstreamCheckReport
	if err := executeDownstreamPlan(ctx, client, o, pinned, &replay); err != nil || replay.Suites[0].Verdict != "pass" {
		t.Fatal(err, replay.Suites)
	}
	src["tests/_shared.ts"] += "\n// changed"
	archives["/demo/suites/tar.gz/"+srcSHA] = archive("suites-"+srcSHA, src)
	if issues, _ := validateReplayInputs(ctx, client, saved, nil); len(issues) == 0 || issues[0].Scope != "source:shared" {
		t.Fatal(issues)
	}
}

func TestDownstreamWorktreeReplay(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") || !hasLocalDockerImage(t, "redis:7") {
		t.Skip("requires Node and Redis images")
	}
	source := releaseCheckout(t, tree{
		"targets.yml":                       regularFile([]byte("targets:\n  - name: cart\n    path: fixtures/cart\n    test: node --test test.js\n    services: [redis:7]\n")),
		"fixtures/cart/package.json":        regularFile([]byte(`{"name":"cart"}`)),
		"fixtures/cart/vendor/package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"fixtures/cart/test.js":             regularFile([]byte(`require('lib'); require('node:test')('has cache',()=>{if(!process.env.REDIS_URL)throw Error('missing service')});`)),
	})
	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"index.js":     regularFile([]byte("module.exports=true")),
		downstreamFile: regularFile([]byte(`version: 1
sources:
  - name: inventory
    path: ` + source + `
    inventory:
      file: targets.yml
      entries_path: targets
      defaults:
        setup: mkdir node_modules && cp -R vendor node_modules/lib
`)),
	})
	t.Chdir(producer)
	cache := filepath.Join(t.TempDir(), "cache")
	code, out, _ := cliOutput(t, "check", "--allow-setup", "--json", "--cache-dir", cache, "--result-out", "result.json", "--summary-file", "summary.md")
	if code != 0 {
		t.Fatal(code, out)
	}
	code, out, _ = cliOutput(t, "replay", "result.json", "--allow-setup", "--json", "--cache-dir", cache, "--offline-setup", "--result-out", "rerun.json")
	var replay replayReport
	if code != 0 || json.Unmarshal([]byte(out), &replay) != nil || replay.VerdictComparison["inventory:cart"] != "matched" {
		t.Fatal(code, out)
	}
	if code, out, _ := cliOutput(t, "replay", "rerun.json", "--json"); code != 2 || !strings.Contains(out, "all recorded inputs verified") {
		t.Fatal(code, out)
	}
	if err := os.WriteFile("new-file", []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := cliOutput(t, "replay", "result.json", "--allow-setup", "--json"); code != 2 || !strings.Contains(out, "working tree content changed") {
		t.Fatal(code, out)
	}
}

func TestDownstreamRSpecProof(t *testing.T) {
	rspec, err := exec.LookPath("rspec")
	if err != nil {
		t.Skip("requires RSpec")
	}
	hook, err := filepath.Abs("assets/downstream/verify_ruby_load.rb")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	spec := `RSpec.describe("example") { it("executes") { raise "dry run must skip" if ENV["DRY"] } }`
	if err = os.WriteFile(filepath.Join(dir, "demo_spec.rb"), []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"normal", "flag", "config"} {
		args := []string{"demo_spec.rb"}
		proof := filepath.Join(dir, mode+".jsonl")
		if mode == "flag" {
			args = append(args, "--dry-run")
		}
		if mode == "config" {
			if err = os.WriteFile(filepath.Join(dir, ".rspec"), []byte("--dry-run\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), rspec, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "RUBYOPT=-r"+hook, "COMMITKIN_LOAD_PROOF="+proof)
		if mode != "normal" {
			cmd.Env = append(cmd.Env, "DRY=1")
		}
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(output))
		}
		events, err := os.ReadFile(proof)
		if err != nil || !strings.Contains(string(events), "example executes") || strings.Contains(string(events), `"dry_run":true`) != (mode != "normal") {
			t.Fatal(mode, err, string(events))
		}
	}
}

func TestDownstreamMaintainedRequirements(t *testing.T) {
	files := tree{downstreamFile: regularFile([]byte(`version: 1
ecosystem: npm
runtime: "22"
services: [postgres:18]
apt_packages: [libpq-dev]
setup: [npm ci]
dependencies:
  example: node --test
`))}
	s := resolvedSuite{Workdir: ".", Ecosystem: "npm", producerPackages: []string{"example", "unrelated"}}
	inferConsumerDefaultsFromTree(&s, files)
	if s.Image != "node:22-bookworm" || len(s.Services) != 1 || len(s.AptPackages) != 1 || len(s.Packages) > 0 || len(s.Test) != 1 || s.Test[0].Shell != "node --test" {
		t.Fatal(s)
	}
	for _, path := range []string{"lib.gemspec", "packages/app/package.json", "vendor/lib/index.js"} {
		base := tree{path: regularFile([]byte("before"))}
		candidate := tree{path: regularFile([]byte("after"))}
		if producerPrepareCacheKey("", "", "", base.digest(), nil) == producerPrepareCacheKey("", "", "", candidate.digest(), nil) {
			t.Fatal("producer cache ignored", path)
		}
	}
}

func TestDownstreamProducerTimeouts(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("requires node:24-bookworm")
	}
	app := releaseCheckout(t, tree{"package.json": regularFile([]byte(`{"name":"app"}`))})
	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"lib","version":"1.0.0"}`)),
		"index.js":     regularFile([]byte("module.exports=true")),
	})
	t.Chdir(producer)
	for _, spec := range []string{"timeout: 1s\n  build: sleep 30", "build:\n    - cmd: sleep 30\n      timeout: 200ms"} {
		cfg := "version: 1\nproducer:\n  " + spec + "\nsuites:\n  app:\n    path: " + app + "\n    test: node --test\n"
		if err := os.WriteFile(downstreamFile, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		code, out, _ := cliOutput(t, "check", "--allow-setup", "--json")
		var r downstreamCheckReport
		if code != 2 || json.Unmarshal([]byte(out), &r) != nil || r.Verdict != "timeout" || r.ElapsedMs >= 20000 {
			t.Fatal(code, out)
		}
	}
}

func TestExternalInventoryRejectsHostPaths(t *testing.T) {
	hostSecretDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(hostSecretDir, "secret.txt"), []byte("host-only"), 0600); err != nil {
		t.Fatal(err)
	}

	makeSource := func(appsYAML string) *resolvedSource {
		files := tree{
			"apps.yml":                    regularFile([]byte(appsYAML)),
			"fixtures/good/package.json":  regularFile([]byte(`{"name":"good"}`)),
			"fixtures/good/test/ok.test":  regularFile([]byte("ok\n")),
		}
		return &resolvedSource{
			Name:       "ext-inv",
			Kind:       "inventory_yaml",
			Revision:   "1111111111111111111111111111111111111111",
			FileHashes: map[string]string{},
			source:     downstreamSource{files: files, Digest: files.digest()},
		}
	}

	srcCfg := sourceConfig{
		Name: "ext-inv",
		Kind: "inventory_yaml",
		Inventory: &inventoryConfig{
			File:        "apps.yml",
			EntriesPath: "targets",
			Fields: map[string]string{
				"name": "name",
				"path": "path",
			},
		},
	}

	// Host absolute paths and parent traversal must be rejected at inventory expansion time.
	for _, bad := range []string{hostSecretDir, "/etc", "../outside", "fixtures/../../etc", `fixtures\good`} {
		rs := makeSource("targets:\n  - name: bad\n    path: " + strconv.Quote(bad) + "\n")
		if _, err := expandSourceSuites(srcCfg, rs, "npm", nil); err == nil {
			t.Fatalf("expected expandSourceSuites to reject inventory path %q", bad)
		}
	}

	// fetchConsumerSnapshot must never fall back to localDirSnapshot for external source suites.
	rs := makeSource("targets:\n  - name: good\n    path: fixtures/good\n")
	for _, bad := range []string{hostSecretDir, "/etc", "../outside"} {
		s := resolvedSuite{
			Name:       "ext-inv:bad",
			Origin:     "inventory_yaml",
			SourceName: "ext-inv",
			Path:       bad,
			sourceRef:  rs,
		}
		if _, err := fetchConsumerSnapshot(context.Background(), nil, s); err == nil {
			t.Fatalf("expected fetchConsumerSnapshot to reject source-scoped host path %q", bad)
		}
		sNoRef := s
		sNoRef.sourceRef = nil
		if _, err := fetchConsumerSnapshot(context.Background(), nil, sNoRef); err == nil {
			t.Fatalf("expected fetchConsumerSnapshot to reject missing sourceRef for %q", bad)
		}
	}

	// Valid relative fixture subtrees inside the source snapshot must succeed.
	for _, good := range []string{"fixtures/good", "./fixtures/good", "fixtures/good/"} {
		rsGood := makeSource("targets:\n  - name: good\n    path: " + strconv.Quote(good) + "\n")
		suites, err := expandSourceSuites(srcCfg, rsGood, "npm", nil)
		if err != nil || len(suites) != 1 || suites[0].Path != "fixtures/good" {
			t.Fatalf("expected %q to resolve to fixtures/good, got suites=%+v err=%v", good, suites, err)
		}
		snap, err := fetchConsumerSnapshot(context.Background(), nil, suites[0])
		if err != nil || snap.files["package.json"].data == nil {
			t.Fatalf("expected relative fixture %q to extract from source snapshot: err=%v files=%v", good, err, snap.files)
		}
	}
}

func TestWorkerAggregatesMultiCommandNodeSummaries(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	script := `
import json, os, sys
sys.path.insert(0, os.path.abspath("assets/downstream"))
os.environ["COMMITKIN_INPUT"] = "{}"
import worker

cases = []

# 1. Two passing Node spec commands
spec_two_pass = """✔ first test (0.4ms)
ℹ tests 1
ℹ suites 0
ℹ pass 1
ℹ fail 0
ℹ cancelled 0
ℹ skipped 0
ℹ todo 0
ℹ duration_ms 10.1
✔ second test (0.5ms)
ℹ tests 1
ℹ suites 0
ℹ pass 1
ℹ fail 0
ℹ cancelled 0
ℹ skipped 0
ℹ todo 0
ℹ duration_ms 12.2
"""
m1 = worker.parse_test_metrics(spec_two_pass, 0, [])
assert m1["recognized"] is True, m1
assert (m1["passed"], m1["failed"], m1["skipped"]) == (2, 0, 0), m1
assert len(m1["identities"]) == 2, m1

# 2. Two Node TAP commands including skipped & todo
tap_two = """TAP version 13
ok 1 - tap first
ok 2 - tap skipped # SKIP
1..2
# tests 2
# suites 0
# pass 1
# fail 0
# skipped 1
# todo 0
# duration_ms 5.0
TAP version 13
ok 1 - tap third
ok 2 - tap todo # TODO
1..2
# tests 2
# suites 0
# pass 1
# fail 0
# skipped 0
# todo 1
# duration_ms 6.0
"""
m2 = worker.parse_test_metrics(tap_two, 0, [])
assert m2["recognized"] is True, m2
assert (m2["passed"], m2["failed"], m2["skipped"]) == (2, 0, 2), m2
assert len(m2["identities"]) == 4, m2

# 3. Failing spec command (with failing tests detail block) followed by a second passing spec command
spec_fail_then_pass = """▶ outer
  ✔ ok (0.2ms)
  ✖ bad (0.3ms)
✖ outer (1.0ms)
ℹ tests 2
ℹ suites 1
ℹ pass 1
ℹ fail 1
ℹ cancelled 0
ℹ skipped 0
ℹ todo 0
ℹ duration_ms 45.0

✖ failing tests:

test at test/a.mjs:5:3
✖ bad (0.3ms)
  AssertionError [ERR_ASSERTION]: 1 !== 2
    at test/a.mjs:5:3

✔ second (0.4ms)
ℹ tests 1
ℹ suites 0
ℹ pass 1
ℹ fail 0
ℹ cancelled 0
ℹ skipped 0
ℹ todo 0
ℹ duration_ms 12.0
"""
m3 = worker.parse_test_metrics(spec_fail_then_pass, 1, [])
assert m3["recognized"] is True, m3
assert (m3["passed"], m3["failed"], m3["skipped"]) == (2, 1, 0), m3
assert len(m3["identities"]) == 4, m3

# 4. Inconsistent/truncated Node summary must remain unrecognized
truncated = """✔ first test (0.4ms)
✔ extra test (0.2ms)
ℹ tests 1
ℹ suites 0
ℹ pass 1
ℹ fail 0
ℹ skipped 0
ℹ todo 0
"""
m4 = worker.parse_test_metrics(truncated, 0, [])
assert m4["recognized"] is False, m4
print("OK")
`
	cmd := exec.Command(py, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "OK" {
		t.Fatalf("multi-command Node summary test failed: err=%v out=%s", err, out)
	}
}

func TestTypeScriptStaleCheckAllowsHandwrittenJS(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm not available")
	}
	script := `
import json, os, sys, tempfile
from pathlib import Path
sys.path.insert(0, os.path.abspath("assets/downstream"))
import pm_js

with tempfile.TemporaryDirectory() as td:
    root = Path(td)

    # 1. Mixed handwritten index.js + freshly compiled dist/impl.js must pass
    p1 = root / "mixed-ok"
    (p1 / "src").mkdir(parents=True)
    (p1 / "package.json").write_text(json.dumps({
        "name": "mixed-ok",
        "version": "1.0.0",
        "main": "index.js",
        "files": ["index.js", "dist"],
        "scripts": {"build": "mkdir -p dist && printf 'module.exports = 42;\\n' > dist/impl.js"},
    }))
    (p1 / "index.js").write_text("module.exports = require('./dist/impl.js');\n")
    (p1 / "src" / "impl.ts").write_text("export const answer: number = 42;\n")
    manifest = pm_js.producer_build(p1, root / "deps1", root / "out1", {"revision": "abc123"})
    assert len(manifest["packages"]) == 1, manifest

    # 2. Pre-committed stale dist/impl.js alongside handwritten index.js must still fail
    p2 = root / "mixed-stale-dist"
    (p2 / "src").mkdir(parents=True)
    (p2 / "dist").mkdir(parents=True)
    (p2 / "package.json").write_text(json.dumps({
        "name": "mixed-stale-dist",
        "version": "1.0.0",
        "main": "index.js",
        "files": ["index.js", "dist"],
        "scripts": {"build": "true"},
    }))
    (p2 / "index.js").write_text("module.exports = require('./dist/impl.js');\n")
    (p2 / "src" / "impl.ts").write_text("export const answer: number = 42;\n")
    (p2 / "dist" / "impl.js").write_text("module.exports = 0;\n")
    try:
        pm_js.producer_build(p2, root / "deps2", root / "out2", {"revision": "abc123"})
        raise AssertionError("expected stale dist/impl.js to fail")
    except RuntimeError as exc:
        assert "packed stale JavaScript: dist/impl.js" in str(exc), exc

    # 3. Custom tsconfig.json outDir (JSONC) catches stale output even when another output is fresh
    p3 = root / "custom-outdir-stale"
    (p3 / "src").mkdir(parents=True)
    (p3 / "lib").mkdir(parents=True)
    (p3 / "tsconfig.json").write_text("""{
      // JSONC comment with https://example.com
      "compilerOptions": {
        "outDir": "./lib",
      }
    }""")
    (p3 / "package.json").write_text(json.dumps({
        "name": "custom-outdir-stale",
        "version": "1.0.0",
        "files": ["index.js", "lib"],
        "scripts": {"build": "printf 'module.exports = 1;\\n' > lib/fresh.js"},
    }))
    (p3 / "index.js").write_text("module.exports = require('./lib/fresh.js');\n")
    (p3 / "src" / "a.ts").write_text("export const a: number = 1;\n")
    (p3 / "lib" / "stale.js").write_text("module.exports = 0;\n")
    try:
        pm_js.producer_build(p3, root / "deps3", root / "out3", {"revision": "abc123"})
        raise AssertionError("expected stale lib/stale.js to fail")
    except RuntimeError as exc:
        assert "packed stale JavaScript: lib/stale.js" in str(exc), exc

    # 4. In-place TS compilation: handwritten sibling passes; stale sibling matching .ts fails
    p4 = root / "inplace-ok"
    (p4 / "src").mkdir(parents=True)
    (p4 / "package.json").write_text(json.dumps({
        "name": "inplace-ok",
        "version": "1.0.0",
        "files": ["src/mod.js", "src/helper.js"],
        "scripts": {"build": "printf 'module.exports = 2;\\n' > src/mod.js"},
    }))
    (p4 / "src" / "mod.ts").write_text("export const x: number = 2;\n")
    (p4 / "src" / "mod.js").write_text("module.exports = 1;\n")
    (p4 / "src" / "helper.js").write_text("module.exports = 'handwritten';\n")
    manifest4 = pm_js.producer_build(p4, root / "deps4", root / "out4", {"revision": "abc123"})
    assert len(manifest4["packages"]) == 1, manifest4

print("OK")
`
	cmd := exec.Command(py, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "\nOK") {
		t.Fatalf("TypeScript stale-output check test failed: err=%v out=%s", err, out)
	}
}

func TestLockfileFreeNpmProducerPrepare(t *testing.T) {
	cases := []struct {
		name      string
		files     tree
		buildCmds commandList
		want      bool
	}{
		{
			name:  "devDependencies with scripts.build",
			files: tree{"package.json": regularFile([]byte(`{"name":"ts-lib","scripts":{"build":"tsc"},"devDependencies":{"typescript":"^5.0.0"}}`))},
			want:  true,
		},
		{
			name:      "dependencies with explicit producer.build",
			files:     tree{"package.json": regularFile([]byte(`{"name":"lib","dependencies":{"esbuild":"^0.24.0"}}`))},
			buildCmds: commandList{{Shell: "esbuild src/index.ts --outfile=dist/index.js"}},
			want:      true,
		},
		{
			name: "workspace package with devDependencies and build script",
			files: tree{
				"package.json":              regularFile([]byte(`{"name":"mono","private":true,"workspaces":["packages/*"]}`)),
				"packages/lib/package.json": regularFile([]byte(`{"name":"@mono/lib","scripts":{"build":"tsc"},"devDependencies":{"typescript":"^5.0.0"}}`)),
			},
			want: true,
		},
		{
			name:  "dependencies without build step",
			files: tree{"package.json": regularFile([]byte(`{"name":"plain-lib","dependencies":{"foo":"1.0.0"}}`))},
			want:  false,
		},
		{
			name:  "build script without dependencies",
			files: tree{"package.json": regularFile([]byte(`{"name":"zero-dep-lib","scripts":{"build":"node build.js"}}`))},
			want:  false,
		},
	}
	for _, tc := range cases {
		if got := needsProducerPrepare("npm", tc.files, tc.buildCmds); got != tc.want {
			t.Fatalf("%s: needsProducerPrepare=%v, want %v", tc.name, got, tc.want)
		}
	}

	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	script := `
import json, os, sys, tempfile
from pathlib import Path
sys.path.insert(0, os.path.abspath("assets/downstream"))
import pm_js

calls = []
def fake_run_cmd(args, cwd=None, env=None, capture=False):
    calls.append(args)
    if args[:2] in (["npm", "install"], ["pnpm", "install"], ["yarn", "install"]):
        (Path(cwd) / "node_modules" / ".bin").mkdir(parents=True, exist_ok=True)
        (Path(cwd) / "node_modules" / ".bin" / "tsc").write_text("#!/bin/sh\n")
    return "1.22.22"

pm_js.run_cmd = fake_run_cmd
pm_js.prepare_manager = lambda pm, root, deps_dir, env: (deps_dir / "manager-version").write_text("1.22.22") if pm in ("pnpm", "yarn") else None

with tempfile.TemporaryDirectory() as td:
    root = Path(td)

    # 1. Lockfile-free npm producer with devDependencies + scripts.build installs and preserves node_modules
    s1 = root / "npm-nolock"
    s1.mkdir()
    (s1 / "package.json").write_text(json.dumps({
        "name": "ts-lib",
        "scripts": {"build": "tsc"},
        "devDependencies": {"typescript": "^5.0.0"},
    }))
    d1 = root / "deps1"
    pm_js.producer_prepare(s1, d1, {})
    assert calls[-1] == ["npm", "install", "--include=dev", "--ignore-scripts", "--no-package-lock"], calls
    assert (d1 / "node_modules" / ".bin" / "tsc").is_file()

    # 2. Lockfile-free pnpm producer installs with pnpm install --ignore-scripts
    calls.clear()
    s2 = root / "pnpm-nolock"
    s2.mkdir()
    (s2 / "package.json").write_text(json.dumps({
        "name": "ts-pnpm",
        "packageManager": "pnpm@9.0.0",
        "devDependencies": {"typescript": "^5.0.0"},
    }))
    d2 = root / "deps2"
    pm_js.producer_prepare(s2, d2, {"producer_build": [{"shell": "tsc"}]})
    assert calls[-1] == ["pnpm", "install", "--ignore-scripts"], calls
    assert (d2 / "node_modules" / ".bin" / "tsc").is_file()

    # 3. Lockfile-free npm producer without build step skips install
    calls.clear()
    s3 = root / "npm-nobuild"
    s3.mkdir()
    (s3 / "package.json").write_text(json.dumps({
        "name": "plain-lib",
        "dependencies": {"foo": "1.0.0"},
    }))
    d3 = root / "deps3"
    pm_js.producer_prepare(s3, d3, {})
    assert calls == [], calls

print("OK")
`
	cmd := exec.Command(py, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "OK" {
		t.Fatalf("lockfile-free producer_prepare test failed: err=%v out=%s", err, out)
	}
}
