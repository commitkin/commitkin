package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v4"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestOverrideGoModAndRevert(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	oldUpstream := filepath.Join(root, "old-upstream")
	newUpstream := filepath.Join(root, "new-upstream")
	consumerDir := filepath.Join(root, "consumer")

	writeTestFile(t, filepath.Join(oldUpstream, "go.mod"), "module example.com/upstream\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(oldUpstream, "upstream.go"), "package upstream\n\nfunc Greeting() string { return \"from-old\" }\n")

	writeTestFile(t, filepath.Join(newUpstream, "go.mod"), "module example.com/upstream\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(newUpstream, "upstream.go"), "package upstream\n\nfunc Greeting() string { return \"from-override\" }\n")

	origGoMod := "module example.com/consumer\n\ngo 1.22\n\nrequire example.com/upstream v1.0.0\n\nreplace example.com/upstream => " + oldUpstream + "\n"
	writeTestFile(t, filepath.Join(consumerDir, "go.mod"), origGoMod)
	writeTestFile(t, filepath.Join(consumerDir, "consumer_test.go"), `package consumer

import (
	"testing"
	"example.com/upstream"
)

func TestGreeting(t *testing.T) {
	if got := upstream.Greeting(); got != "from-override" {
		t.Fatalf("Greeting() = %q, want from-override", got)
	}
}
`)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "go",
		Package:    "example.com/upstream",
		SourcePath: newUpstream,
		Workdir:    consumerDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(go): %v", err)
	}
	if !res.Verified || res.Method != "go.mod replace" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if canonicalPath(res.ResolvedPath) != canonicalPath(newUpstream) {
		t.Fatalf("ResolvedPath = %q, want %q", res.ResolvedPath, newUpstream)
	}

	// Verify consumer's real `go test` runs against the overridden module.
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test failed with override: %v\n%s", err, out)
	}

	// Revert and confirm exact restoration.
	rev, err := revertOverride(res.StateFile)
	if err != nil {
		t.Fatalf("revertOverride(go): %v", err)
	}
	if len(rev.Restored) == 0 {
		t.Fatalf("expected restored files, got %+v", rev)
	}
	afterGoMod, err := os.ReadFile(filepath.Join(consumerDir, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod after revert: %v", err)
	}
	if string(afterGoMod) != origGoMod {
		t.Fatalf("go.mod after revert mismatch:\ngot:\n%s\nwant:\n%s", string(afterGoMod), origGoMod)
	}
}

func TestOverrideGoWorkAndRevert(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	oldUpstream := filepath.Join(root, "old-upstream")
	newUpstream := filepath.Join(root, "new-upstream")
	workspaceDir := filepath.Join(root, "workspace")
	appDir := filepath.Join(workspaceDir, "app")

	writeTestFile(t, filepath.Join(oldUpstream, "go.mod"), "module example.com/upstream\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(oldUpstream, "upstream.go"), "package upstream\n\nfunc Value() int { return 1 }\n")
	writeTestFile(t, filepath.Join(newUpstream, "go.mod"), "module example.com/upstream\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(newUpstream, "upstream.go"), "package upstream\n\nfunc Value() int { return 2 }\n")

	writeTestFile(t, filepath.Join(appDir, "go.mod"), "module example.com/app\n\ngo 1.22\n\nrequire example.com/upstream v1.0.0\n\nreplace example.com/upstream => "+oldUpstream+"\n")
	writeTestFile(t, filepath.Join(appDir, "app.go"), "package app\n\nimport \"example.com/upstream\"\n\nfunc Got() int { return upstream.Value() }\n")

	origWork := "go 1.22\n\nuse ./app\n"
	writeTestFile(t, filepath.Join(workspaceDir, "go.work"), origWork)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "go",
		Package:    "example.com/upstream",
		SourcePath: newUpstream,
		Workdir:    workspaceDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(go.work): %v", err)
	}
	if res.Method != "go.work replace" || canonicalPath(res.ResolvedPath) != canonicalPath(newUpstream) {
		t.Fatalf("unexpected go.work result: %+v", res)
	}

	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(go.work): %v", err)
	}
	afterWork, err := os.ReadFile(filepath.Join(workspaceDir, "go.work"))
	if err != nil {
		t.Fatalf("read go.work: %v", err)
	}
	if string(afterWork) != origWork {
		t.Fatalf("go.work not restored: got %q want %q", string(afterWork), origWork)
	}
}

func TestOverrideRustConfigMergeWorkspaceAndRevert(t *testing.T) {
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-ws")
	crateDir := filepath.Join(upstreamDir, "crates", "demo-crate")
	consumerDir := filepath.Join(root, "consumer")

	writeTestFile(t, filepath.Join(upstreamDir, "Cargo.toml"), "[workspace]\nmembers = [\"crates/*\"]\n")
	writeTestFile(t, filepath.Join(crateDir, "Cargo.toml"), "[package]\nname = \"demo-crate\"\nversion = \"0.2.0\"\n")
	writeTestFile(t, filepath.Join(crateDir, "src", "lib.rs"), "pub fn answer() -> u32 { 42 }\n")

	writeTestFile(t, filepath.Join(consumerDir, "Cargo.toml"), "[package]\nname = \"consumer\"\nversion = \"0.1.0\"\n\n[dependencies]\ndemo-crate = \"0.2\"\n")
	origLock := "version = 3\n\n[[package]]\nname = \"consumer\"\nversion = \"0.1.0\"\n"
	writeTestFile(t, filepath.Join(consumerDir, "Cargo.lock"), origLock)
	origCargoConfig := "[build]\njobs = 4\n\n[patch.crates-io]\nother-crate = { path = \"/tmp/other\" }\n"
	cargoConfigPath := filepath.Join(consumerDir, ".cargo", "config.toml")
	writeTestFile(t, cargoConfigPath, origCargoConfig)

	// Write a deterministic cargo shim that checks config.toml and emits valid cargo metadata JSON.
	fakeCargo := filepath.Join(root, "fake-cargo")
	manifestJSON, _ := json.Marshal(filepath.Join(crateDir, "Cargo.toml"))
	shim := "#!/bin/sh\nset -eu\nif [ \"$1\" = \"metadata\" ]; then\n  printf '{\"packages\":[{\"id\":\"demo-crate 0.2.0\",\"name\":\"demo-crate\",\"source\":null,\"manifest_path\":%s}]}\\n' '" + string(manifestJSON) + "'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(fakeCargo, []byte(shim), 0755); err != nil {
		t.Fatalf("write fake cargo: %v", err)
	}

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "rust",
		Package:    "demo-crate",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
		CargoBin:   fakeCargo,
	})
	if err != nil {
		t.Fatalf("applyOverride(rust): %v", err)
	}
	if !res.Verified || canonicalPath(res.ResolvedPath) != canonicalPath(crateDir) {
		t.Fatalf("unexpected rust result: %+v", res)
	}

	// Verify existing [build] and [patch.crates-io].other-crate were preserved alongside demo-crate.
	var cfg map[string]any
	cfgData, err := os.ReadFile(cargoConfigPath)
	if err != nil {
		t.Fatalf("read merged .cargo/config.toml: %v", err)
	}
	if err := toml.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatalf("parse merged .cargo/config.toml: %v", err)
	}
	buildTbl, _ := cfg["build"].(map[string]any)
	if buildTbl["jobs"] != int64(4) {
		t.Fatalf("expected build.jobs=4 preserved, got %#v", cfg)
	}
	patchTbl, _ := cfg["patch"].(map[string]any)
	cratesIO, _ := patchTbl["crates-io"].(map[string]any)
	other, _ := cratesIO["other-crate"].(map[string]any)
	demo, _ := cratesIO["demo-crate"].(map[string]any)
	if other["path"] != "/tmp/other" {
		t.Fatalf("expected other-crate preserved, got %#v", cratesIO)
	}
	if canonicalPath(demo["path"].(string)) != canonicalPath(crateDir) {
		t.Fatalf("demo-crate path = %v, want %s", demo["path"], crateDir)
	}

	// Revert and confirm original config.toml restored.
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(rust): %v", err)
	}
	afterCfg, err := os.ReadFile(cargoConfigPath)
	if err != nil {
		t.Fatalf("read config after revert: %v", err)
	}
	if string(afterCfg) != origCargoConfig {
		t.Fatalf(".cargo/config.toml not restored:\ngot:\n%s\nwant:\n%s", string(afterCfg), origCargoConfig)
	}

	// Also test fresh creation when .cargo/ does not exist, ensuring revert removes .cargo/.
	freshConsumer := filepath.Join(root, "fresh-consumer")
	writeTestFile(t, filepath.Join(freshConsumer, "Cargo.toml"), "[package]\nname = \"fresh\"\nversion = \"0.1.0\"\n")
	res2, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "rust",
		Package:    "demo-crate",
		SourcePath: upstreamDir,
		Workdir:    freshConsumer,
		VerifyLoad: false,
	})
	if err != nil {
		t.Fatalf("applyOverride(rust fresh): %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshConsumer, ".cargo", "config.toml")); err != nil {
		t.Fatalf("expected .cargo/config.toml created: %v", err)
	}
	if _, err := revertOverride(res2.StateFile); err != nil {
		t.Fatalf("revertOverride(rust fresh): %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshConsumer, ".cargo")); !os.IsNotExist(err) {
		t.Fatalf("expected newly created .cargo directory removed on revert, err=%v", err)
	}
}

func TestOverrideNpmBuildSwapScopedAndRevert(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm not installed")
	}
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-npm")
	consumerDir := filepath.Join(root, "consumer-npm")

	writeTestFile(t, filepath.Join(upstreamDir, "package.json"), `{
  "name": "@acme/greeter",
  "version": "2.0.0",
  "main": "dist/index.js",
  "scripts": {
    "build": "node build.js"
  }
}
`)
	writeTestFile(t, filepath.Join(upstreamDir, "build.js"), `const fs = require("node:fs");
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/index.js", "module.exports = () => 'from-override';\n");
`)

	origConsumerPkg := "{\n  \"name\": \"consumer\",\n  \"version\": \"1.0.0\",\n  \"dependencies\": {\n    \"@acme/greeter\": \"1.0.0\"\n  }\n}\n"
	writeTestFile(t, filepath.Join(consumerDir, "package.json"), origConsumerPkg)
	writeTestFile(t, filepath.Join(consumerDir, "yarn.lock"), "# yarn lockfile v1\n")
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "@acme", "greeter", "package.json"), `{"name":"@acme/greeter","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "@acme", "greeter", "index.js"), `module.exports = () => 'from-old';`)
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "helper", "node_modules", "@acme", "greeter", "package.json"), `{"name":"@acme/greeter","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "helper", "node_modules", "@acme", "greeter", "index.js"), `module.exports = () => 'from-old-nested';`)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "npm",
		Package:    "@acme/greeter",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(npm): %v", err)
	}
	if !res.Verified || !strings.HasSuffix(res.ResolvedPath, filepath.Join("dist", "index.js")) {
		t.Fatalf("unexpected npm result: %+v", res)
	}

	// Verify overrides & resolutions injected into consumer package.json.
	var pkgJSON map[string]any
	pkgData, err := os.ReadFile(filepath.Join(consumerDir, "package.json"))
	if err != nil {
		t.Fatalf("read consumer package.json: %v", err)
	}
	if err := json.Unmarshal(pkgData, &pkgJSON); err != nil {
		t.Fatalf("parse consumer package.json: %v", err)
	}
	overrides, _ := pkgJSON["overrides"].(map[string]any)
	resolutions, _ := pkgJSON["resolutions"].(map[string]any)
	if overrides["@acme/greeter"] == nil || resolutions["@acme/greeter"] == nil {
		t.Fatalf("expected overrides and resolutions for @acme/greeter, got %#v", pkgJSON)
	}

	// Verify consumer runtime loads the built override both top-level and nested.
	cmd := exec.Command("node", "-e", `
const assert = require("node:assert");
assert.strictEqual(require("@acme/greeter")(), "from-override");
assert.strictEqual(require("./node_modules/helper/node_modules/@acme/greeter")(), "from-override");
`)
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node runtime check failed: %v\n%s", err, out)
	}

	// Revert and verify original package.json & node_modules restored.
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(npm): %v", err)
	}
	afterPkg, err := os.ReadFile(filepath.Join(consumerDir, "package.json"))
	if err != nil {
		t.Fatalf("read package.json after revert: %v", err)
	}
	if string(afterPkg) != origConsumerPkg {
		t.Fatalf("package.json not restored:\ngot:\n%s\nwant:\n%s", string(afterPkg), origConsumerPkg)
	}
	cmdOld := exec.Command("node", "-e", `
const assert = require("node:assert");
assert.strictEqual(require("@acme/greeter")(), "from-old");
assert.strictEqual(require("./node_modules/helper/node_modules/@acme/greeter")(), "from-old-nested");
`)
	cmdOld.Dir = consumerDir
	if out, err := cmdOld.CombinedOutput(); err != nil {
		t.Fatalf("node runtime check after revert failed: %v\n%s", err, out)
	}
}

func TestOverrideNpmESMOnly(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "esm-upstream")
	consumerDir := filepath.Join(root, "esm-consumer")

	writeTestFile(t, filepath.Join(upstreamDir, "package.json"), `{
  "name": "esm-only-lib",
  "version": "1.0.0",
  "type": "module",
  "exports": {
    ".": {
      "import": "./index.mjs"
    }
  }
}
`)
	writeTestFile(t, filepath.Join(upstreamDir, "index.mjs"), `export const value = "esm-ok";`)
	writeTestFile(t, filepath.Join(consumerDir, "package.json"), `{"name":"consumer","type":"module"}`)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "npm",
		Package:    "esm-only-lib",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(npm ESM): %v", err)
	}
	if !res.Verified || !strings.HasSuffix(res.ResolvedPath, "index.mjs") {
		t.Fatalf("unexpected ESM result: %+v", res)
	}
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(npm ESM): %v", err)
	}
}

func TestOverrideNpmPnpmDirectorySymlinkAndRevert(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-pnpm")
	consumerDir := filepath.Join(root, "consumer-pnpm")
	pnpmNodeModules := filepath.Join(consumerDir, "node_modules", ".pnpm", "demo-lib@1.0.0", "node_modules")
	pnpmStoreDir := filepath.Join(pnpmNodeModules, "demo-lib")
	pnpmSiblingDep := filepath.Join(pnpmNodeModules, "strict-sibling-dep")

	writeTestFile(t, filepath.Join(upstreamDir, "package.json"), `{"name":"demo-lib","version":"2.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(upstreamDir, "index.js"), `const sib = require("strict-sibling-dep"); module.exports = () => "from-override:" + sib();`)

	writeTestFile(t, filepath.Join(consumerDir, "package.json"), `{"name":"consumer","version":"1.0.0","dependencies":{"demo-lib":"1.0.0"}}`)
	writeTestFile(t, filepath.Join(pnpmSiblingDep, "package.json"), `{"name":"strict-sibling-dep","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(pnpmSiblingDep, "index.js"), `module.exports = () => "from-pnpm-sibling";`)
	writeTestFile(t, filepath.Join(pnpmStoreDir, "package.json"), `{"name":"demo-lib","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(pnpmStoreDir, "index.js"), `const sib = require("strict-sibling-dep"); module.exports = () => "from-pnpm-old:" + sib();`)

	linkPath := filepath.Join(consumerDir, "node_modules", "demo-lib")
	relTarget := filepath.Join(".pnpm", "demo-lib@1.0.0", "node_modules", "demo-lib")
	if err := os.Symlink(relTarget, linkPath); err != nil {
		t.Fatalf("create pnpm symlink: %v", err)
	}

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "npm",
		Package:    "demo-lib",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(pnpm symlink): %v", err)
	}
	if !res.Verified {
		t.Fatalf("expected verified override, got %+v", res)
	}
	// Symlink must stay intact so Node resolves non-hoisted sibling dependencies in .pnpm/.../node_modules.
	infoDuring, err := os.Lstat(linkPath)
	if err != nil || infoDuring.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected pnpm symlink preserved during override at %s, err=%v mode=%v", linkPath, err, infoDuring)
	}
	cmd := exec.Command("node", "-e", `const out = require("demo-lib")(); if (out !== "from-override:from-pnpm-sibling") { console.error(out); process.exit(1); }`)
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node check failed under pnpm override: %v\n%s", err, out)
	}

	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(pnpm symlink): %v", err)
	}
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink restored at %s, err=%v mode=%v", linkPath, err, info)
	}
	gotTarget, err := os.Readlink(linkPath)
	if err != nil || gotTarget != relTarget {
		t.Fatalf("restored symlink target = %q, want %q (err=%v)", gotTarget, relTarget, err)
	}
	cmdRevert := exec.Command("node", "-e", `const out = require("demo-lib")(); if (out !== "from-pnpm-old:from-pnpm-sibling") { console.error(out); process.exit(1); }`)
	cmdRevert.Dir = consumerDir
	if out, err := cmdRevert.CombinedOutput(); err != nil {
		t.Fatalf("node check failed after pnpm revert: %v\n%s", err, out)
	}
}

func TestOverrideNpmPreservesNestedNodeModulesAndRevert(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-nested")
	consumerDir := filepath.Join(root, "consumer-nested")

	// Upstream package requires two dependencies that live in the installed package's nested node_modules.
	writeTestFile(t, filepath.Join(upstreamDir, "package.json"), `{"name":"demo-lib","version":"2.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(upstreamDir, "index.js"), `
const shared = require("shared-dep");
const onlyNested = require("only-nested-dep");
module.exports = () => "override:" + shared() + ":" + onlyNested();
`)

	// Consumer root has shared-dep@1.0.0 hoisted; demo-lib has shared-dep@2.0.0 and only-nested-dep nested inside its own node_modules.
	writeTestFile(t, filepath.Join(consumerDir, "package.json"), `{"name":"consumer","version":"1.0.0","dependencies":{"demo-lib":"1.0.0","shared-dep":"1.0.0"}}`)
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "shared-dep", "package.json"), `{"name":"shared-dep","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(consumerDir, "node_modules", "shared-dep", "index.js"), `module.exports = () => "hoisted-v1";`)

	installedPkg := filepath.Join(consumerDir, "node_modules", "demo-lib")
	writeTestFile(t, filepath.Join(installedPkg, "package.json"), `{"name":"demo-lib","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(installedPkg, "index.js"), `
const shared = require("shared-dep");
const onlyNested = require("only-nested-dep");
module.exports = () => "original:" + shared() + ":" + onlyNested();
`)
	writeTestFile(t, filepath.Join(installedPkg, "node_modules", "shared-dep", "package.json"), `{"name":"shared-dep","version":"2.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(installedPkg, "node_modules", "shared-dep", "index.js"), `module.exports = () => "nested-v2";`)
	writeTestFile(t, filepath.Join(installedPkg, "node_modules", "only-nested-dep", "package.json"), `{"name":"only-nested-dep","version":"1.0.0","main":"index.js"}`)
	writeTestFile(t, filepath.Join(installedPkg, "node_modules", "only-nested-dep", "index.js"), `module.exports = () => "nested-only";`)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "npm",
		Package:    "demo-lib",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
	})
	if err != nil {
		t.Fatalf("applyOverride(npm nested node_modules): %v", err)
	}
	if !res.Verified {
		t.Fatalf("expected verified override, got %+v", res)
	}

	cmd := exec.Command("node", "-e", `const out = require("demo-lib")(); if (out !== "override:nested-v2:nested-only") { console.error(out); process.exit(1); }`)
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node runtime check failed under nested node_modules override: %v\n%s", err, out)
	}

	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(npm nested node_modules): %v", err)
	}

	cmdRevert := exec.Command("node", "-e", `const out = require("demo-lib")(); if (out !== "original:nested-v2:nested-only") { console.error(out); process.exit(1); }`)
	cmdRevert.Dir = consumerDir
	if out, err := cmdRevert.CombinedOutput(); err != nil {
		t.Fatalf("node runtime check failed after revert: %v\n%s", err, out)
	}
}

func TestOverridePythonAndRevert(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	venvDir := filepath.Join(root, "venv")
	// Create a lightweight virtualenv without pip (fast, offline) so the .pth + PYTHONPATH path is exercised deterministically.
	if out, err := exec.Command(pyBin, "-m", "venv", "--without-pip", venvDir).CombinedOutput(); err != nil {
		t.Skipf("python venv unavailable: %v (%s)", err, out)
	}
	venvPy := filepath.Join(venvDir, "bin", "python")
	if !fileExists(venvPy) {
		t.Skip("venv python binary not found")
	}

	upstreamDir := filepath.Join(root, "upstream-py")
	consumerDir := filepath.Join(root, "consumer-py")
	writeTestFile(t, filepath.Join(upstreamDir, "pyproject.toml"), "[project]\nname = \"demo-pypkg\"\nversion = \"2.0.0\"\n")
	writeTestFile(t, filepath.Join(upstreamDir, "src", "demo_pypkg", "__init__.py"), "VALUE = 'from-override'\n")
	if err := os.MkdirAll(consumerDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Pre-install an older copy inside the venv's site-packages to ensure override takes precedence over installed copy.
	siteDir := detectPythonSitePackages(context.Background(), venvPy)
	if siteDir == "" {
		t.Fatal("could not locate venv site-packages")
	}
	writeTestFile(t, filepath.Join(siteDir, "demo_pypkg", "__init__.py"), "VALUE = 'from-old'\n")

	envFile := filepath.Join(root, "github_env")
	outFile := filepath.Join(root, "github_output")

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "python",
		Package:    "demo-pypkg",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
		PythonBin:  venvPy,
		EnvFile:    envFile,
		OutputFile: outFile,
	})
	if err != nil {
		t.Fatalf("applyOverride(python): %v", err)
	}
	if !res.Verified || !isPathWithin(res.ResolvedPath, upstreamDir) {
		t.Fatalf("unexpected python result: %+v", res)
	}

	// Confirm the venv loads from upstream even WITHOUT passing PYTHONPATH (via the .pth hook).
	cmd := exec.Command(venvPy, "-c", "import demo_pypkg; assert demo_pypkg.VALUE == 'from-override', demo_pypkg.VALUE")
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python import check failed: %v\n%s", err, out)
	}

	// Confirm GITHUB_ENV and GITHUB_OUTPUT were populated (including UV_NO_SYNC=1).
	outBytes, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(outBytes), "verified=true") {
		t.Fatalf("unexpected github output file: err=%v content=%q", err, string(outBytes))
	}
	envBytes, err := os.ReadFile(envFile)
	if err != nil || !strings.Contains(string(envBytes), "PYTHONPATH=") || !strings.Contains(string(envBytes), "UV_NO_SYNC=1") {
		t.Fatalf("unexpected github env file: err=%v content=%q", err, string(envBytes))
	}
	if res.Env["UV_NO_SYNC"] != "1" {
		t.Fatalf("expected UV_NO_SYNC=1 in Python override env, got %#v", res.Env)
	}

	// Revert and confirm the venv returns to loading the original site-packages copy.
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(python): %v", err)
	}
	cmdOld := exec.Command(venvPy, "-c", "import demo_pypkg; assert demo_pypkg.VALUE == 'from-old', demo_pypkg.VALUE")
	cmdOld.Dir = consumerDir
	if out, err := cmdOld.CombinedOutput(); err != nil {
		t.Fatalf("python import check after revert failed: %v\n%s", err, out)
	}
}

func TestOverrideRubyScopedGemfileAndRevert(t *testing.T) {
	bundleBin, err := exec.LookPath("bundle")
	if err != nil {
		t.Skip("bundle not installed")
	}
	root := t.TempDir()
	oldGem := filepath.Join(root, "old-gem")
	newGem := filepath.Join(root, "new-gem")
	consumerDir := filepath.Join(root, "consumer-rb")

	writeTestFile(t, filepath.Join(oldGem, "demo_gem.gemspec"), `Gem::Specification.new do |s|
  s.name = "demo_gem"
  s.version = "1.0.0"
  s.authors = ["Test"]
  s.summary = "Old"
  s.files = ["lib/demo_gem.rb"]
end
`)
	writeTestFile(t, filepath.Join(oldGem, "lib", "demo_gem.rb"), "module DemoGem\n  SOURCE = 'from-old'\nend\n")

	writeTestFile(t, filepath.Join(newGem, "demo_gem.gemspec"), `Gem::Specification.new do |s|
  s.name = "demo_gem"
  s.version = "1.0.0"
  s.authors = ["Test"]
  s.summary = "Override"
  s.files = ["lib/demo_gem.rb"]
end
`)
	writeTestFile(t, filepath.Join(newGem, "lib", "demo_gem.rb"), "module DemoGem\n  SOURCE = 'from-override'\nend\n")

	gemfile := "source 'https://rubygems.org'\ngem 'demo_gem', path: " + `"` + oldGem + `"` + "\n"
	writeTestFile(t, filepath.Join(consumerDir, "Gemfile"), gemfile)

	lockCmd := exec.Command(bundleBin, "lock", "--local")
	lockCmd.Dir = consumerDir
	lockCmd.Env = cleanBundlerEnv(os.Environ())
	if out, err := lockCmd.CombinedOutput(); err != nil {
		t.Skipf("bundle lock --local unavailable: %v (%s)", err, out)
	}
	origLock, err := os.ReadFile(filepath.Join(consumerDir, "Gemfile.lock"))
	if err != nil {
		t.Fatalf("read Gemfile.lock: %v", err)
	}

	// Clear any inherited BUNDLE_GEMFILE so test exercises the consumer directory directly.
	t.Setenv("BUNDLE_GEMFILE", "")
	t.Setenv("BUNDLE_FROZEN", "")
	t.Setenv("BUNDLE_DEPLOYMENT", "")

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "ruby",
		Package:    "demo_gem",
		SourcePath: newGem,
		Workdir:    consumerDir,
		VerifyLoad: true,
		BundleBin:  bundleBin,
	})
	if err != nil {
		t.Fatalf("applyOverride(ruby): %v", err)
	}
	if !res.Verified || res.Method != "scoped BUNDLE_GEMFILE path override" {
		t.Fatalf("unexpected ruby result: %+v", res)
	}
	if !isPathWithin(res.ResolvedPath, newGem) {
		t.Fatalf("ResolvedPath %q not inside %q", res.ResolvedPath, newGem)
	}
	if !strings.HasSuffix(res.Env["BUNDLE_GEMFILE"], ".commitkin.Gemfile") {
		t.Fatalf("expected BUNDLE_GEMFILE export, got %#v", res.Env)
	}

	// Run real `bundle exec ruby` using the exported BUNDLE_GEMFILE.
	runCmd := exec.Command(bundleBin, "exec", "ruby", "-rdemo_gem", "-e", "raise DemoGem::SOURCE unless DemoGem::SOURCE == 'from-override'")
	runCmd.Dir = consumerDir
	runCmd.Env = mergeEnv(cleanBundlerEnv(os.Environ()), []string{"BUNDLE_GEMFILE=" + res.Env["BUNDLE_GEMFILE"]})
	if out, err := runCmd.CombinedOutput(); err != nil {
		t.Fatalf("bundle exec check failed: %v\n%s", err, out)
	}

	// Revert and confirm .commitkin.Gemfile + .bundle/config are removed and Gemfile.lock is untouched.
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride(ruby): %v", err)
	}
	if fileExists(filepath.Join(consumerDir, ".commitkin.Gemfile")) {
		t.Fatalf("expected .commitkin.Gemfile removed on revert")
	}
	afterLock, err := os.ReadFile(filepath.Join(consumerDir, "Gemfile.lock"))
	if err != nil {
		t.Fatalf("read Gemfile.lock after revert: %v", err)
	}
	if string(afterLock) != string(origLock) {
		t.Fatalf("Gemfile.lock changed across override/revert")
	}
}

func cleanBundlerEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "BUNDLE_") || strings.HasPrefix(k, "BUNDLER_") || k == "RUBYOPT" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestOverrideRubyGitLocalConfig(t *testing.T) {
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-gem")
	consumerDir := filepath.Join(root, "consumer-git-gem")
	logFile := filepath.Join(root, "bundle.log")

	writeTestFile(t, filepath.Join(upstreamDir, "demo_gem.gemspec"), "Gem::Specification.new { |s| s.name = 'demo_gem' }\n")
	writeTestFile(t, filepath.Join(upstreamDir, "lib", "demo_gem.rb"), "module DemoGem; end\n")
	writeTestFile(t, filepath.Join(consumerDir, "Gemfile"), "source 'https://rubygems.org'\ngem 'demo_gem', git: 'https://github.com/example/demo_gem.git'\n")

	fakeBundle := filepath.Join(root, "fake-bundle")
	loadedPath := filepath.Join(upstreamDir, "lib", "demo_gem.rb")
	payload, _ := json.Marshal(map[string]string{"gem_path": upstreamDir, "loaded_feature": loadedPath})
	shim := "#!/bin/sh\nset -eu\necho \"$*\" >> " + logFile + "\nif [ \"$1\" = \"exec\" ]; then\n  printf 'COMMITKIN_VERIFY_JSON:%s\\n' '" + string(payload) + "'\nfi\n"
	if err := os.WriteFile(fakeBundle, []byte(shim), 0755); err != nil {
		t.Fatalf("write fake bundle: %v", err)
	}

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "rubygems",
		Package:    "demo_gem",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
		BundleBin:  fakeBundle,
	})
	if err != nil {
		t.Fatalf("applyOverride(ruby git): %v", err)
	}
	if res.Ecosystem != "ruby" || res.Method != "bundle config local.demo_gem" {
		t.Fatalf("unexpected result: %+v", res)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read bundle log: %v", err)
	}
	if !strings.Contains(string(logged), "config set --local local.demo_gem "+upstreamDir) {
		t.Fatalf("expected bundle config set --local local.demo_gem, got:\n%s", string(logged))
	}
	if !strings.Contains(string(logged), "config set --local disable_local_branch_check true") {
		t.Fatalf("expected disable_local_branch_check, got:\n%s", string(logged))
	}
}

func TestOverrideRepoRefCheckoutAndValidation(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	workRepo := filepath.Join(root, "work")
	bareRepo := filepath.Join(root, "upstream.git")
	consumerDir := filepath.Join(root, "consumer")

	writeTestFile(t, filepath.Join(workRepo, "go.mod"), "module example.com/lib\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(workRepo, "lib.go"), "package lib\n\nfunc Version() string { return \"base\" }\n")
	mustGit(t, workRepo, "init", "-q")
	mustGit(t, workRepo, "add", ".")
	mustGit(t, workRepo, "commit", "-q", "-m", "base")

	writeTestFile(t, filepath.Join(workRepo, "lib.go"), "package lib\n\nfunc Version() string { return \"head\" }\n")
	mustGit(t, workRepo, "add", ".")
	mustGit(t, workRepo, "commit", "-q", "-m", "head")
	headSHA := strings.TrimSpace(mustGit(t, workRepo, "rev-parse", "HEAD"))

	mustGit(t, root, "clone", "--bare", "-q", workRepo, bareRepo)

	writeTestFile(t, filepath.Join(consumerDir, "go.mod"), "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.0.0\n")
	writeTestFile(t, filepath.Join(consumerDir, "app_test.go"), `package app

import (
	"testing"
	"example.com/lib"
)

func TestVersion(t *testing.T) {
	if lib.Version() != "head" {
		t.Fatalf("got %q, want head", lib.Version())
	}
}
`)

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:      "go",
		Package:        "example.com/lib",
		Repo:           "example/lib",
		Ref:            headSHA,
		Workdir:        consumerDir,
		VerifyLoad:     true,
		GitRepoURLFunc: func(string) string { return bareRepo },
	})
	if err != nil {
		t.Fatalf("applyOverride(repo+ref): %v", err)
	}
	if !res.Verified {
		t.Fatalf("expected verified override, got %+v", res)
	}
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = consumerDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test after repo+ref override failed: %v\n%s", err, out)
	}

	checkoutDir := res.SourcePath
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride: %v", err)
	}
	if _, err := os.Stat(checkoutDir); !os.IsNotExist(err) {
		t.Fatalf("expected temporary upstream checkout removed on revert, err=%v", err)
	}

	// Validation checks.
	invalidCases := []overrideOptions{
		{Ecosystem: "unknown", Package: "foo", SourcePath: root, Workdir: consumerDir},
		{Ecosystem: "go", Package: "example.com/lib", Workdir: consumerDir},
		{Ecosystem: "go", Package: "example.com/lib", SourcePath: root, Repo: "owner/repo", Workdir: consumerDir},
		{Ecosystem: "go", Package: "example.com/lib", Repo: "../evil", Ref: "main", Workdir: consumerDir},
		{Ecosystem: "go", Package: "example.com/lib", Repo: "owner/repo", Ref: "--upload-pack=evil", Workdir: consumerDir},
		{Ecosystem: "npm", Package: "../traversal", SourcePath: root, Workdir: consumerDir},
	}
	for i, tc := range invalidCases {
		if _, err := applyOverride(context.Background(), tc); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, tc)
		}
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), dir, nil, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return string(out)
}

func TestOverrideActionYAMLStructureAndSecurity(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "actions", "override", "action.yml"))
	if err != nil {
		t.Fatalf("read actions/override/action.yml: %v", err)
	}
	var action struct {
		Name    string         `yaml:"name"`
		Inputs  map[string]any `yaml:"inputs"`
		Outputs map[string]any `yaml:"outputs"`
		Runs    struct {
			Using string `yaml:"using"`
			Steps []struct {
				ID    string            `yaml:"id"`
				Shell string            `yaml:"shell"`
				Env   map[string]string `yaml:"env"`
				Run   string            `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(data, &action); err != nil {
		t.Fatalf("parse actions/override/action.yml: %v", err)
	}
	if action.Runs.Using != "composite" {
		t.Fatalf("runs.using = %q, want composite", action.Runs.Using)
	}
	for _, input := range []string{"ecosystem", "package", "source-path", "repo", "ref", "workdir", "verify-load"} {
		if _, ok := action.Inputs[input]; !ok {
			t.Errorf("missing required action input %q", input)
		}
	}
	for _, output := range []string{"source-path", "state-file", "verified", "resolved-path"} {
		if _, ok := action.Outputs[output]; !ok {
			t.Errorf("missing action output %q", output)
		}
	}
	for _, step := range action.Runs.Steps {
		if strings.Contains(step.Run, "${{ inputs.") {
			t.Errorf("step %q interpolates ${{ inputs.* }} directly into run script; pass via env instead", step.ID)
		}
		if step.Shell != "bash" {
			t.Errorf("step %q shell = %q, want bash", step.ID, step.Shell)
		}
	}
}

func TestOverridePythonPipNoDepsInvocation(t *testing.T) {
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream-py")
	consumerDir := filepath.Join(root, "consumer-py")
	logFile := filepath.Join(root, "py.log")

	writeTestFile(t, filepath.Join(upstreamDir, "pyproject.toml"), "[project]\nname = \"demo-py\"\nversion = \"1.0.0\"\n")
	writeTestFile(t, filepath.Join(upstreamDir, "demo_py", "__init__.py"), "X = 1\n")
	if err := os.MkdirAll(consumerDir, 0755); err != nil {
		t.Fatal(err)
	}

	fakePy := filepath.Join(root, "fake-python")
	modFile := filepath.Join(upstreamDir, "demo_py", "__init__.py")
	verifyJSON, _ := json.Marshal(map[string]string{"file": modFile, "direct_url": "file://" + upstreamDir})
	shim := `#!/bin/sh
set -eu
echo "$*" >> ` + logFile + `
if [ "$1" = "-m" ] && [ "$2" = "pip" ] && [ "$3" = "--version" ]; then
  echo "pip 25.0"
  exit 0
fi
if [ "$1" = "-m" ] && [ "$2" = "pip" ] && [ "$3" = "install" ]; then
  exit 0
fi
if [ "$1" = "-c" ]; then
  if [ -n "${COMMITKIN_SNAP_PKG:-}" ]; then
    echo "[]"
    exit 0
  fi
  if [ -n "${COMMITKIN_VERIFY_MOD:-}" ]; then
    printf 'COMMITKIN_VERIFY_JSON:%s\n' '` + string(verifyJSON) + `'
    exit 0
  fi
fi
exit 0
`
	if err := os.WriteFile(fakePy, []byte(shim), 0755); err != nil {
		t.Fatalf("write fake python: %v", err)
	}

	res, err := applyOverride(context.Background(), overrideOptions{
		Ecosystem:  "python",
		Package:    "demo-py",
		SourcePath: upstreamDir,
		Workdir:    consumerDir,
		VerifyLoad: true,
		PythonBin:  fakePy,
	})
	if err != nil {
		t.Fatalf("applyOverride(python pip): %v", err)
	}
	if !res.Verified || res.Method != "pip install --no-deps --no-build-isolation --editable" {
		t.Fatalf("unexpected result: %+v", res)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read py.log: %v", err)
	}
	if !strings.Contains(string(logged), "-m pip install --no-deps --no-build-isolation --editable "+upstreamDir) {
		t.Fatalf("expected pip install --no-deps --no-build-isolation --editable call, got:\n%s", string(logged))
	}
	if _, err := revertOverride(res.StateFile); err != nil {
		t.Fatalf("revertOverride: %v", err)
	}
}

func TestOverrideCLIApplyAndRevert(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	upstreamDir := filepath.Join(root, "upstream")
	consumerDir := filepath.Join(root, "consumer")
	stateFile := filepath.Join(root, "state.json")

	writeTestFile(t, filepath.Join(upstreamDir, "go.mod"), "module example.com/cliup\n\ngo 1.22\n")
	writeTestFile(t, filepath.Join(upstreamDir, "up.go"), "package cliup\n")
	origMod := "module example.com/cliapp\n\ngo 1.22\n\nrequire example.com/cliup v1.0.0\n"
	writeTestFile(t, filepath.Join(consumerDir, "go.mod"), origMod)

	code := runOverride(context.Background(), []string{
		"apply",
		"--ecosystem", "go",
		"--package", "example.com/cliup",
		"--source-path", upstreamDir,
		"--workdir", consumerDir,
		"--state-file", stateFile,
		"--verify-load=true",
		"--human",
	})
	if code != 0 {
		t.Fatalf("runOverride(apply) exit = %d, want 0", code)
	}
	code = runOverride(context.Background(), []string{
		"revert",
		"--state-file", stateFile,
		"--human",
	})
	if code != 0 {
		t.Fatalf("runOverride(revert) exit = %d, want 0", code)
	}
	after, err := os.ReadFile(filepath.Join(consumerDir, "go.mod"))
	if err != nil || string(after) != origMod {
		t.Fatalf("go.mod not restored via CLI revert: err=%v got=%q", err, string(after))
	}
}
