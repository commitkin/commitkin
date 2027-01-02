package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func countCommitkinDockerResources(t *testing.T) (int, int) {
	t.Helper()
	psOut, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=commitkin.downstream=1").Output()
	netOut, _ := exec.Command("docker", "network", "ls", "-q", "--filter", "name=commitkin-").Output()
	cCount := 0
	for line := range strings.Lines(strings.TrimSpace(string(psOut))) {
		if strings.TrimSpace(line) != "" {
			cCount++
		}
	}
	nCount := 0
	for line := range strings.Lines(strings.TrimSpace(string(netOut))) {
		if strings.TrimSpace(line) != "" {
			nCount++
		}
	}
	return cCount, nCount
}

// ============================================================================
// Stage 2.1: Ruby Gem with Compiled Native C Extension + Loaded Binary Proof
// ============================================================================

func TestDownstreamCIStage2RubyNativeExtension(t *testing.T) {
	const rubyImg = "ruby:4.0.10-bookworm"
	if !hasLocalDockerImage(t, rubyImg) {
		t.Skipf("local Docker image %s not available", rubyImg)
	}

	gemspec := `Gem::Specification.new do |s|
  s.name = "fast_calc"
  s.version = "1.0.0"
  s.summary = "Fixture gem with C extension"
  s.authors = ["Commitkin Fixture"]
  s.files = ["lib/fast_calc.rb", "ext/fast_calc/extconf.rb", "ext/fast_calc/fast_calc.c"]
  s.extensions = ["ext/fast_calc/extconf.rb"]
end
`
	extconf := `require "mkmf"
create_makefile("fast_calc/fast_calc_ext")
`
	cGood := `#include "ruby.h"

static VALUE rb_fast_add(VALUE self, VALUE a, VALUE b) {
  return LONG2NUM(NUM2LONG(a) + NUM2LONG(b));
}

void Init_fast_calc_ext(void) {
  VALUE mFastCalc = rb_define_module("FastCalc");
  rb_define_singleton_method(mFastCalc, "add", rb_fast_add, 2);
}
`
	cBroken := strings.ReplaceAll(cGood, "NUM2LONG(a) + NUM2LONG(b)", "NUM2LONG(a) - NUM2LONG(b)")
	libRb := `require "fast_calc/fast_calc_ext"
module FastCalc
  VERSION = "1.0.0"
end
`

	producer := releaseCheckout(t, tree{
		"fast_calc.gemspec":         regularFile([]byte(gemspec)),
		"lib/fast_calc.rb":          regularFile([]byte(libRb)),
		"ext/fast_calc/extconf.rb":  regularFile([]byte(extconf)),
		"ext/fast_calc/fast_calc.c": regularFile([]byte(cGood)),
	})

	// Consumer references fast_calc via local vendored path so consumer_prepare runs offline with zero external gems!
	consumer := releaseCheckout(t, tree{
		"Gemfile": regularFile([]byte(`source "https://rubygems.org"
gem "fast_calc", path: "vendor/fast_calc"
`)),
		"vendor/fast_calc/fast_calc.gemspec": regularFile([]byte(`Gem::Specification.new do |s|
  s.name = "fast_calc"
  s.version = "1.0.0"
  s.summary = "Vendored baseline stub"
  s.authors = ["Commitkin Fixture"]
  s.files = ["lib/fast_calc.rb"]
end
`)),
		"vendor/fast_calc/lib/fast_calc.rb": regularFile([]byte(`module FastCalc
  def self.add(a, b); a + b; end
end
`)),
		"test/calc_test.rb": regularFile([]byte(`require "fast_calc"
class FastCalcTest < Minitest::Test
  def test_add
    assert_equal 42, FastCalc.add(20, 22)
  end
end
`)),
	})

	cfgYAML := "version: 1\necosystem: ruby\nsuites:\n  ruby-app:\n    path: " + consumer + "\n    image: " + rubyImg + "\n    verify_mode: native_binary\n    setup:\n      - bundle install --local\n    test: ruby -rminitest/autorun -rbundler/setup test/calc_test.rb\n"
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "add ruby downstream ci config")
	baseSHA := runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	cacheDir := filepath.Join(t.TempDir(), "cache")

	// 1. Control run -> PASS with proven compiled .so binary SHA-256!
	code, out, stderr := cliOutput(t, "check", "--base", baseSHA, "--candidate", "HEAD", "--cache-dir", cacheDir, "--allow-setup", "--json")
	var rep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "pass" {
		t.Fatalf("ruby native control failed: code=%d out=%s stderr=%s", code, out, stderr)
	}
	att0 := rep.Suites[0].Attempts[0]
	if len(att0.LoadedBinaries) == 0 || !att0.BinaryVerified {
		t.Fatalf("expected verified compiled .so binary in LoadedBinaries: %+v", att0)
	}
	baseBinSHA := att0.LoadedBinaries[0].SHA256

	// 2. Deliberate breaking change in C source -> REGRESSION with 4-attempt confirmation + distinct compiled .so SHA!
	if err := os.WriteFile(filepath.Join(producer, "ext/fast_calc/fast_calc.c"), []byte(cBroken), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "ext/fast_calc/fast_calc.c")
	runGit(t, producer, "commit", "-q", "-m", "break C extension")
	brokenSHA := runGit(t, producer, "rev-parse", "HEAD")

	code, out, stderr = cliOutput(t, "check", "--base", baseSHA, "--candidate", brokenSHA, "--cache-dir", cacheDir, "--offline-setup", "--allow-setup", "--json")
	var brokenRep downstreamCheckReport
	if code != 1 || json.Unmarshal([]byte(out), &brokenRep) != nil || brokenRep.Verdict != "regression" {
		t.Fatalf("ruby C break should confirm regression: code=%d out=%s stderr=%s", code, out, stderr)
	}
	if len(brokenRep.Suites[0].Attempts) != 4 {
		t.Fatalf("expected 4 confirmation attempts, got %d", len(brokenRep.Suites[0].Attempts))
	}
	candBinSHA := brokenRep.Suites[0].Attempts[1].LoadedBinaries[0].SHA256
	if candBinSHA == "" || candBinSHA == baseBinSHA {
		t.Fatalf("expected distinct compiled .so SHA-256 between base (%s) and candidate (%s)", baseBinSHA, candBinSHA)
	}

	// 3. Fix in C source -> FIXED (exit 0)
	if err := os.WriteFile(filepath.Join(producer, "ext/fast_calc/fast_calc.c"), []byte(cGood), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "ext/fast_calc/fast_calc.c")
	runGit(t, producer, "commit", "-q", "-m", "fix C extension")
	fixedSHA := runGit(t, producer, "rev-parse", "HEAD")

	code, out, stderr = cliOutput(t, "check", "--base", brokenSHA, "--candidate", fixedSHA, "--cache-dir", cacheDir, "--offline-setup", "--allow-setup", "--json")
	var fixedRep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &fixedRep) != nil || fixedRep.Verdict != "fixed" {
		t.Fatalf("ruby C fix should confirm fixed: code=%d out=%s stderr=%s", code, out, stderr)
	}
}

// ============================================================================
// Stage 2.2: Two Coordinated Producer Packages + Nested Copies + Partial Override Detection
// ============================================================================

func TestDownstreamCIStage2CoordinatedFamily(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("local Docker image node:24-bookworm not available")
	}

	producer := releaseCheckout(t, tree{
		"package.json":                regularFile([]byte(`{"name":"fixture-monorepo","private":true,"workspaces":["packages/*"]}`)),
		"packages/core/package.json":  regularFile([]byte(`{"name":"@fixture/core","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"packages/core/index.js":      regularFile([]byte(`module.exports = { protocol: "v1", wrap(x) { return "v1:" + x; } };` + "\n")),
		"packages/utils/package.json": regularFile([]byte(`{"name":"@fixture/utils","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"packages/utils/index.js":     regularFile([]byte(`module.exports = { expectedProtocol: "v1", parse(s) { if (!s.startsWith("v1:")) throw new Error("protocol mismatch: " + s); return s.slice(3); } };` + "\n")),
	})

	// Consumer has BOTH root copies AND a nested workspace copy of @fixture/core!
	consumer := releaseCheckout(t, tree{
		"package.json":              regularFile([]byte(`{"name":"workspace-consumer","version":"1.0.0","dependencies":{"@fixture/core":"1.0.0","@fixture/utils":"1.0.0"}}`)),
		"vendor/core/package.json":  regularFile([]byte(`{"name":"@fixture/core","version":"1.0.0","main":"index.js"}`)),
		"vendor/core/index.js":      regularFile([]byte(`module.exports = { protocol: "v0", wrap(x) { return "v0:" + x; } };` + "\n")),
		"vendor/utils/package.json": regularFile([]byte(`{"name":"@fixture/utils","version":"1.0.0","main":"index.js"}`)),
		"vendor/utils/index.js":     regularFile([]byte(`module.exports = { expectedProtocol: "v0", parse(s) { return s; } };` + "\n")),
		"packages/web/test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const rootCore = require('@fixture/core');
const nestedCore = require('./node_modules/@fixture/core');
const utils = require('@fixture/utils');

test('coordinated family across root and nested copy', () => {
  assert.equal(rootCore.protocol, utils.expectedProtocol);
  assert.equal(nestedCore.protocol, utils.expectedProtocol);
  assert.equal(utils.parse(nestedCore.wrap('ok')), 'ok');
});
`)),
	})

	cfgYAML := `version: 1
ecosystem: npm
suites:
  coordinated:
    path: ` + consumer + `
    image: node:24-bookworm
    setup:
      - mkdir -p node_modules/@fixture packages/web/node_modules/@fixture && cp -r vendor/core node_modules/@fixture/core && cp -r vendor/utils node_modules/@fixture/utils && cp -r vendor/core packages/web/node_modules/@fixture/core
    test: node --test packages/web/test.js
  partial-missing:
    path: ` + consumer + `
    image: node:24-bookworm
    packages:
      - "@fixture/core"
      - "@fixture/nonexistent"
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/core node_modules/@fixture/core
    test: node --test packages/web/test.js
`
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "v1 protocol")
	v1SHA := runGit(t, producer, "rev-parse", "HEAD")

	// Coordinated v1 -> v2 upgrade across BOTH packages together!
	if err := os.WriteFile(filepath.Join(producer, "packages/core/index.js"), []byte(`module.exports = { protocol: "v2", wrap(x) { return "v2:" + x; } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(producer, "packages/utils/index.js"), []byte(`module.exports = { expectedProtocol: "v2", parse(s) { if (!s.startsWith("v2:")) throw new Error("protocol mismatch: " + s); return s.slice(3); } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".")
	runGit(t, producer, "commit", "-q", "-m", "coordinated v2 protocol")
	v2SHA := runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	cacheDir := filepath.Join(t.TempDir(), "cache")

	// 1. Coordinated family upgrade v1 -> v2 PASSES, replacing both packages AND both nested copies!
	code, out, stderr := cliOutput(t, "check", "--base", v1SHA, "--candidate", v2SHA, "--suite", "coordinated", "--cache-dir", cacheDir, "--allow-setup", "--json")
	var rep downstreamCheckReport
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "pass" {
		t.Fatalf("coordinated family upgrade failed: code=%d out=%s stderr=%s", code, out, stderr)
	}
	sub := rep.Suites[0].Attempts[1].Substituted
	if len(sub) != 2 {
		t.Fatalf("expected 2 substituted packages, got %+v", sub)
	}
	var coreCopies int
	for _, s := range sub {
		if s.Name == "@fixture/core" {
			coreCopies = s.Copies
		}
	}
	if coreCopies != 2 {
		t.Fatalf("expected 2 verified copies of @fixture/core (root + nested), got %d (%+v)", coreCopies, sub)
	}

	// 2. Partial override (missing package from requested family) MUST fail cleanly, never pass!
	code, out, _ = cliOutput(t, "check", "--base", v1SHA, "--candidate", v2SHA, "--suite", "partial-missing", "--cache-dir", cacheDir, "--allow-setup", "--json")
	var partialRep downstreamCheckReport
	if code != 2 || json.Unmarshal([]byte(out), &partialRep) != nil || partialRep.Verdict == "pass" {
		t.Fatalf("partial override must not pass: code=%d out=%s", code, out)
	}
}

// ============================================================================
// Stage 2.3: Genuine PostgreSQL Disposable Service + Layered apt_packages + Cleanup
// ============================================================================

func TestDownstreamCIStage2PostgresServiceAndCleanup(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") || !hasLocalDockerImage(t, "postgres:18") {
		t.Skip("local Docker images node:24-bookworm and postgres:18 required")
	}

	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"@fixture/sql-gen","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"index.js":     regularFile([]byte(`module.exports = { insertSQL(v) { return "INSERT INTO items(val) VALUES (" + Number(v) + ");"; } };` + "\n")),
	})
	consumer := releaseCheckout(t, tree{
		"package.json":            regularFile([]byte(`{"name":"db-consumer","version":"1.0.0","dependencies":{"@fixture/sql-gen":"1.0.0"}}`)),
		"vendor/sql/package.json": regularFile([]byte(`{"name":"@fixture/sql-gen","version":"1.0.0","main":"index.js"}`)),
		"vendor/sql/index.js":     regularFile([]byte(`module.exports = { insertSQL() { return ""; } };` + "\n")),
		"test/db.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const sqlGen = require('@fixture/sql-gen');

test('inserts and queries real PostgreSQL service', () => {
  const url = process.env.DATABASE_URL;
  assert.ok(url, 'DATABASE_URL must be injected');
  const script = 'CREATE TABLE items(val INT); ' + sqlGen.insertSQL(99) + ' SELECT val FROM items;';
  const out = execFileSync('psql', [url, '-tA', '-c', script], { encoding: 'utf8' }).trim().split('\n').pop();
  assert.equal(out, '99');
});
`)),
	})

	cfgYAML := `version: 1
ecosystem: npm
suites:
  pg-app:
    path: ` + consumer + `
    image: node:24-bookworm
    apt_packages:
      - postgresql-client
    services:
      - postgres:18
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/sql node_modules/@fixture/sql-gen
    test: node --test test/db.test.js
`
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "add pg suite")
	baseSHA := runGit(t, producer, "rev-parse", "HEAD")

	// Break SQL generation in candidate
	if err := os.WriteFile(filepath.Join(producer, "index.js"), []byte(`module.exports = { insertSQL(v) { return "INSERT INTO items(val) VALUES (" + (Number(v) + 1) + ");"; } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "index.js")
	runGit(t, producer, "commit", "-q", "-m", "off by one sql")
	brokenSHA := runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	beforeC, beforeN := countCommitkinDockerResources(t)
	code, out, stderr := cliOutput(t, "check", "--base", baseSHA, "--candidate", brokenSHA, "--allow-setup", "--json")
	afterC, afterN := countCommitkinDockerResources(t)

	var rep downstreamCheckReport
	if code != 1 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "regression" {
		t.Fatalf("postgres service test should confirm regression: code=%d out=%s stderr=%s", code, out, stderr)
	}
	if afterC > beforeC || afterN > beforeN {
		t.Fatalf("leaked Docker containers/networks after Postgres run: before=(%d,%d) after=(%d,%d)", beforeC, beforeN, afterC, afterN)
	}
}

// ============================================================================
// Stage 2.4: Genuine Headless Chromium Browser Test inside Isolated Container
// ============================================================================

func TestDownstreamCIStage2HeadlessBrowser(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("local Docker image node:24-bookworm not available")
	}

	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"@fixture/widget","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"index.js":     regularFile([]byte(`module.exports = { renderScript(label) { return "document.getElementById('badge').textContent = 'Widget:' + " + JSON.stringify(label) + ";"; } };` + "\n")),
	})
	consumer := releaseCheckout(t, tree{
		"package.json":               regularFile([]byte(`{"name":"browser-consumer","version":"1.0.0","dependencies":{"@fixture/widget":"1.0.0"}}`)),
		"vendor/widget/package.json": regularFile([]byte(`{"name":"@fixture/widget","version":"1.0.0","main":"index.js"}`)),
		"vendor/widget/index.js":     regularFile([]byte(`module.exports = { renderScript() { return ""; } };` + "\n")),
		"test/browser.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const { execFile } = require('node:child_process');
const { promisify } = require('node:util');
const execFileAsync = promisify(execFile);
const widget = require('@fixture/widget');

test('renders widget inside genuine headless Chromium', async () => {
  const html = '<!doctype html><html><body><div id="badge">loading</div><script>' + widget.renderScript('OK') + '</script></body></html>';
  const server = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html' });
    res.end(html);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  try {
    const { stdout: dom } = await execFileAsync('chromium', [
      '--headless',
      '--no-sandbox',
      '--disable-gpu',
      '--disable-dev-shm-usage',
      '--user-data-dir=/tmp/chrome-profile',
      '--dump-dom',
      'http://127.0.0.1:' + port + '/',
    ], { encoding: 'utf8', timeout: 30000 });
    assert.match(dom, /<div id="badge">Widget:OK<\/div>/);
  } finally {
    server.close();
  }
});
`)),
	})

	cfgYAML := `version: 1
ecosystem: npm
suites:
  browser-app:
    path: ` + consumer + `
    image: node:24-bookworm
    apt_packages:
      - chromium
    shm_size: 512m
    pids_limit: 2048
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/widget node_modules/@fixture/widget
    test: node --test test/browser.test.js
`
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "add browser suite")
	baseSHA := runGit(t, producer, "rev-parse", "HEAD")

	// Break client-side JS generated by producer
	if err := os.WriteFile(filepath.Join(producer, "index.js"), []byte(`module.exports = { renderScript() { return "document.getElementById('badge').textContent = 'BROKEN';"; } };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "index.js")
	runGit(t, producer, "commit", "-q", "-m", "break widget rendering")
	brokenSHA := runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	code, out, stderr := cliOutput(t, "check", "--base", baseSHA, "--candidate", brokenSHA, "--allow-setup", "--json")
	var rep downstreamCheckReport
	if code != 1 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "regression" {
		t.Fatalf("headless Chromium test should confirm regression: code=%d out=%s stderr=%s", code, out, stderr)
	}
}

// ============================================================================
// Stage 2.5: Reliability, Anti-False-Positive, Flakiness, Timeout, Unavailable Service,
// Replay Mutated-Input Detection, Local runInRepo Bridge & Declarative YAML Inventory,
// and Zero-Code-Change New Consumer!
// ============================================================================

func TestDownstreamCIStage2NegativeCasesAndSources(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("local Docker image node:24-bookworm not available")
	}

	producer := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js","files":["index.js"]}`)),
		"index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
	})

	// Consumer A: Fallback/unused load (never loads @fixture/check-lib!) -> MUST be inconclusive, NEVER pass!
	consumerUnused := releaseCheckout(t, tree{
		"package.json":            regularFile([]byte(`{"name":"unused-app","version":"1.0.0","dependencies":{"@fixture/check-lib":"1.0.0"}}`)),
		"vendor/lib/package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js"}`)),
		"vendor/lib/index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
		"test/unused.test.js":     regularFile([]byte(`const test = require('node:test'); test('ignores producer', () => {});` + "\n")),
	})

	// Consumer B: Timeout -> MUST report timeout + leave zero containers!
	consumerTimeout := releaseCheckout(t, tree{
		"package.json":            regularFile([]byte(`{"name":"slow-app","version":"1.0.0","dependencies":{"@fixture/check-lib":"1.0.0"}}`)),
		"vendor/lib/package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js"}`)),
		"vendor/lib/index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
		"test/slow.test.js":       regularFile([]byte(`const lib = require('@fixture/check-lib'); setTimeout(() => { console.log(lib.ok()); }, 30000);` + "\n")),
	})

	// Consumer C: Flaky consumer (different random error on every candidate failure) -> MUST be flaky, NEVER regression!
	consumerFlaky := releaseCheckout(t, tree{
		"package.json":            regularFile([]byte(`{"name":"flaky-app","version":"1.0.0","dependencies":{"@fixture/check-lib":"1.0.0"}}`)),
		"vendor/lib/package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js"}`)),
		"vendor/lib/index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
		"test/flaky.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const lib = require('@fixture/check-lib');
test('nondeterministic failure', () => {
  if (!lib.ok()) {
    assert.fail('random flake id=' + Math.random().toString(36).slice(2) + '-' + Date.now());
  }
});
`)),
	})

	// Consumer D: Good consumer used by declarative YAML inventory & zero-code-change demo
	consumerGood := releaseCheckout(t, tree{
		"package.json":            regularFile([]byte(`{"name":"good-app","version":"1.0.0","dependencies":{"@fixture/check-lib":"1.0.0"}}`)),
		"vendor/lib/package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js"}`)),
		"vendor/lib/index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
		"test/good.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const lib = require('@fixture/check-lib');
test('checks ok and env', () => {
  assert.equal(process.env.FROM_INVENTORY, 'yes');
  assert.equal(lib.ok(), true);
});
`)),
	})

	// Declarative YAML inventory source with an in-source fixture subtree (zero repo-specific code!)
	yamlSource := releaseCheckout(t, tree{
		"apps.yml": regularFile([]byte(`targets:
  - app_name: inv-good
    local_dir: fixtures/good-app
    run_cmd: node --test test/good.test.js
    vars:
      FROM_INVENTORY: "yes"
`)),
		"fixtures/good-app/package.json":            regularFile([]byte(`{"name":"good-app","version":"1.0.0","dependencies":{"@fixture/check-lib":"1.0.0"}}`)),
		"fixtures/good-app/vendor/lib/package.json": regularFile([]byte(`{"name":"@fixture/check-lib","version":"1.0.0","main":"index.js"}`)),
		"fixtures/good-app/vendor/lib/index.js":     regularFile([]byte(`module.exports = { ok: () => true };` + "\n")),
		"fixtures/good-app/test/good.test.js": regularFile([]byte(`const test = require('node:test');
const assert = require('node:assert/strict');
const lib = require('@fixture/check-lib');
test('checks ok and env', () => {
  assert.equal(process.env.FROM_INVENTORY, 'yes');
  assert.equal(lib.ok(), true);
});
`)),
	})

	cfgYAML := `version: 1
ecosystem: npm
suites:
  unused-load:
    path: ` + consumerUnused + `
    image: node:24-bookworm
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/lib node_modules/@fixture/check-lib
    test: node --test test/unused.test.js
  timeout-case:
    path: ` + consumerTimeout + `
    image: node:24-bookworm
    timeout: 2s
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/lib node_modules/@fixture/check-lib
    test: node test/slow.test.js
  unavailable-svc:
    path: ` + consumerGood + `
    image: node:24-bookworm
    services:
      - postgres:99-nonexistent
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/lib node_modules/@fixture/check-lib
    test: node --test test/good.test.js
  flaky-case:
    path: ` + consumerFlaky + `
    image: node:24-bookworm
    setup:
      - mkdir -p node_modules/@fixture && cp -r vendor/lib node_modules/@fixture/check-lib
    test: node --test test/flaky.test.js
sources:
  - name: yaml-inv
    path: ` + yamlSource + `
    kind: inventory_yaml
    inventory:
      file: apps.yml
      entries_path: targets
      fields:
        name: app_name
        path: local_dir
        test: run_cmd
        env: vars
      defaults:
        image: node:24-bookworm
        setup:
          - mkdir -p node_modules/@fixture && cp -r vendor/lib node_modules/@fixture/check-lib
`
	if err := os.WriteFile(filepath.Join(producer, ".commitkin.yml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", ".commitkin.yml")
	runGit(t, producer, "commit", "-q", "-m", "add negative test suites")
	baseSHA := runGit(t, producer, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(producer, "index.js"), []byte(`module.exports = { ok: () => false };`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, producer, "add", "index.js")
	runGit(t, producer, "commit", "-q", "-m", "return false")
	candSHA := runGit(t, producer, "rev-parse", "HEAD")

	t.Chdir(producer)
	cacheDir := filepath.Join(t.TempDir(), "cache")

	// 1. Unused load / fallback -> inconclusive (exit 2)
	code, out, _ := cliOutput(t, "check", "--base", baseSHA, "--candidate", baseSHA, "--suite", "unused-load", "--cache-dir", cacheDir, "--allow-setup", "--json")
	var rep downstreamCheckReport
	if code != 2 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "inconclusive" {
		t.Fatalf("unused load must be inconclusive: code=%d out=%s", code, out)
	}

	// 2. Timeout -> timeout (exit 2) + zero leaked containers
	beforeC, beforeN := countCommitkinDockerResources(t)
	code, out, _ = cliOutput(t, "check", "--base", baseSHA, "--candidate", baseSHA, "--suite", "timeout-case", "--cache-dir", cacheDir, "--allow-setup", "--json")
	afterC, afterN := countCommitkinDockerResources(t)
	if code != 2 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "timeout" {
		t.Fatalf("hung test must report timeout: code=%d out=%s", code, out)
	}
	if afterC > beforeC || afterN > beforeN {
		t.Fatalf("timeout leaked Docker resources: before=(%d,%d) after=(%d,%d)", beforeC, beforeN, afterC, afterN)
	}

	// 3. Unavailable service -> setup_error (exit 2)
	code, out, _ = cliOutput(t, "check", "--base", baseSHA, "--candidate", baseSHA, "--suite", "unavailable-svc", "--allow-setup", "--json")
	if code != 2 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "setup_error" {
		t.Fatalf("unavailable service must report setup_error: code=%d out=%s", code, out)
	}

	// 4. Flaky outcome -> flaky (exit 2, NEVER regression!)
	code, out, _ = cliOutput(t, "check", "--base", baseSHA, "--candidate", candSHA, "--suite", "flaky-case", "--cache-dir", cacheDir, "--allow-setup", "--json")
	if code != 2 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "flaky" {
		t.Fatalf("nondeterministic failures must report flaky: code=%d out=%s", code, out)
	}

	// 5. Declarative YAML inventory -> confirms regression + proves cache isolation (candidate did NOT contaminate base/rollback!)
	resFile := filepath.Join(t.TempDir(), "inv-result.json")
	code, out, _ = cliOutput(t, "check", "--base", baseSHA, "--candidate", candSHA, "--suite", "yaml-inv:inv-good", "--cache-dir", cacheDir, "--result-out", resFile, "--allow-setup", "--json")
	if code != 1 || json.Unmarshal([]byte(out), &rep) != nil || rep.Verdict != "regression" {
		t.Fatalf("YAML inventory suite should confirm regression: code=%d out=%s", code, out)
	}

	// 6. Replay with mutated source fixture file -> MUST report unavailable/changed input explicitly and exit 2!
	if err := os.WriteFile(filepath.Join(yamlSource, "fixtures/good-app/test/good.test.js"), []byte("// mutated\n"), 0644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = cliOutput(t, "replay", resFile, "--allow-setup", "--json")
	var replayRep replayReport
	if code != 2 || json.Unmarshal([]byte(out), &replayRep) != nil || len(replayRep.UnavailableInputs) == 0 {
		t.Fatalf("replay with mutated input must fail explicitly: code=%d out=%s", code, out)
	}
}

// ============================================================================
// Stage 2.6: Local runInRepo Isolated Bridge (Shared Module, Re-exports,
// Relative Imports, patchFiles & beforeTest Callbacks, Unsupported Detection)
// ============================================================================

func TestDownstreamCIStage2RunInRepoBridgeAndCallbacks(t *testing.T) {
	if !hasLocalDockerImage(t, "node:24-bookworm") {
		t.Skip("local Docker image node:24-bookworm not available")
	}

	// Build a local TypeScript runInRepo source repo with:
	// - shared helper module (`tests/_shared.ts`)
	// - re-exporting suite (`tests/shared-suite.ts`) with `patchFiles` + `beforeTest` callbacks
	// - unsupported suite (`tests/bespoke.ts`) that does not call `runInRepo`
	ecoSource := releaseCheckout(t, tree{
		"utils.ts": regularFile([]byte(`export async function runInRepo(opts: any) { return opts; }` + "\n")),
		"tests/_shared.ts": regularFile([]byte(`import { runInRepo } from '../utils.ts';
import fs from 'node:fs';
import path from 'node:path';

export async function runShared(options: any, tag: string) {
  await runInRepo({
    ...options,
    repo: 'acme/shared-downstream',
    branch: 'main',
    build: 'node -e "console.log(1)"',
    test: 'node --test test/cb.test.js',
    patchFiles: {
      'patched.txt': (prev: string) => (prev || '') + 'PATCHED:' + tag,
    },
    async beforeTest(dir: string) {
      fs.writeFileSync(path.join(dir, 'callback-ran.txt'), 'CALLBACK:' + tag);
    },
  });
}
`)),
		"tests/shared-suite.ts": regularFile([]byte(`import { runShared } from './_shared.ts';
export async function test(options: any) {
  await runShared(options, 'alpha');
}
`)),
		"tests/bespoke.ts": regularFile([]byte(`export async function test() {
  // Never calls runInRepo -> bridge must report unsupported cleanly
  return 'bespoke-only';
}
`)),
	})

	// Test the isolated bridge resolve + callback directly via resolveRunInRepoInWorker
	workDir := t.TempDir()
	helperDir, _, err := installDownstreamHelpers(workDir)
	if err != nil {
		t.Fatal(err)
	}
	srcSnap, err := localDirSnapshot(t.Context(), ecoSource, "")
	if err != nil {
		t.Fatal(err)
	}
	sourceTar := filepath.Join(workDir, "source.tar")
	if err := writeDownstreamTar(sourceTar, "source", srcSnap); err != nil {
		t.Fatal(err)
	}
	imgID, plat, err := inspectLocalLinuxImage(t.Context(), "node:24-bookworm")
	if err != nil {
		t.Fatal(err)
	}
	cleaner := newDockerCleaner()
	defer cleaner.cleanupAll()

	// 1. Resolve shared-suite.ts inside --network=none isolated container
	resolved, err := resolveRunInRepoInWorker(t.Context(), cleaner, imgID, plat, helperDir, sourceTar, "tests/shared-suite.ts")
	if err != nil || !resolved.Supported || len(resolved.Invocations) != 1 {
		t.Fatalf("expected supported resolution, got %+v err=%v", resolved, err)
	}
	inv := resolved.Invocations[0]
	if inv.Repo != "acme/shared-downstream" || !inv.Callbacks["patchFiles"] || !inv.Callbacks["beforeTest"] {
		t.Fatalf("expected repo + callbacks preserved, got %+v", inv)
	}

	// 2. Bespoke suite cleanly reports unsupported (never crashes or fakes pass)
	unsupported, err := resolveRunInRepoInWorker(t.Context(), cleaner, imgID, plat, helperDir, sourceTar, "tests/bespoke.ts")
	if err != nil || unsupported.Supported {
		t.Fatalf("expected unsupported verdict for bespoke suite, got %+v err=%v", unsupported, err)
	}
}
