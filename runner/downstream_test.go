package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.yaml.in/yaml/v4"
)

const downstreamSample = `version: 1
ecosystem: python
setup:
  - pip install -e ".[test]"
dependencies:
  sample-cost: pytest
  other_math: python -m pytest -k "small or large" tests/test_invoice.py
`

func TestDownstreamConfig(t *testing.T) {
	c, err := parseDownstream([]byte(downstreamSample + "workdir: apps/billing\nruntime: \"3.13\"\nservices: [postgres:18]\n"))
	if err != nil || c.Workdir != "apps/billing" || c.Runtime != "3.13" || c.Dependencies["sample-cost"] != "pytest" {
		t.Fatal(c, err)
	}
	if args, err := commandArgs("python", c.Dependencies["other-math"], false); err != nil || !slices.Equal(args, []string{"-k", "small or large", "tests/test_invoice.py"}) {
		t.Fatal(args, err)
	}
	if args, err := commandArgs("python", c.Setup[0], true); err != nil || !slices.Equal(args, []string{"-e", ".[test]"}) {
		t.Fatal(args, err)
	}
	for _, bad := range []string{"account: example", "sha: next", "services: [redis]", "runtime: 2.7", "runtime: null", "runtime: &tag '3.12'", "workdir: ../outside", "version: 2", "  Other.Math: pytest", "  sample-cost: pytest", "---\nversion: 1"} {
		if _, err := parseDownstream([]byte(downstreamSample + bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{"pytest; touch marker", "sh -c pytest", "python -m pytest $(pwd)", "pytest | tee output", "pip install . && whoami", "pip install https://example.invalid/x", "pip install -e ../..", "pip install --target=/tmp .", "pytest 'broken"} {
		for _, setup := range []bool{true, false} {
			if _, err := commandArgs("python", bad, setup); err == nil {
				t.Errorf("accepted %q", bad)
			}
		}
	}
}

func TestDownstreamInitAndLocalSelection(t *testing.T) {
	const ci = `name: Tests
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/setup-python@v5
        with:
          python-version: "3.13"
      - run: touch should-not-exist
      - run: pip install -e ".[dev]"
      - run: python -m pytest tests/test_invoice.py
`
	root := releaseCheckout(t, tree{".github/workflows/ci.yml": regularFile([]byte(ci))})
	t.Chdir(root)
	t.Setenv("COMMITKIN_URL", "invalid")
	args := []string{"init", "--ecosystem", "python", "--package", "sample-cost", "--package", "other-math"}
	code, out, _ := cliOutput(t, args...)
	var report downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Targets[0].Source != "ci" || fileExists(downstreamFile) || fileExists("should-not-exist") {
		t.Fatal(code, out)
	}
	c, err := parseDownstream([]byte(report.Preview))
	if err != nil || len(c.Dependencies) != 2 || c.Runtime != "3.13" || !strings.Contains(c.Setup[0], "dev") || !strings.Contains(c.Dependencies["sample-cost"], "test_invoice") {
		t.Fatal(err, out)
	}
	if code, out, _ = cliOutput(t, append(args, "--write")...); code != 0 {
		t.Fatal(out)
	}
	if code, out, _ = cliOutput(t, append(args, "--write")...); code != 2 {
		t.Fatal(out)
	}
	data, err := os.ReadFile(downstreamFile)
	if err != nil || string(data) != report.Preview {
		t.Fatal(err, string(data))
	}
	if code, out, _ = cliOutput(t, "verify", "--ecosystem", "python", "--package", "sample-cost"); code != 2 || !strings.Contains(out, "--allow-setup") {
		t.Fatal(out)
	}
	if err = os.WriteFile(downstreamFile, append(data, []byte("# edited")...), 0644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = cliOutput(t, "verify", "--ecosystem", "python", "--package", "sample-cost", "--allow-setup", "--expect-config", checksum(data)); code != 2 || !strings.Contains(out, "stale") {
		t.Fatal(out)
	}
	if err = os.WriteFile(downstreamFile, []byte("unsupported: true"), 0644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = cliOutput(t, "verify", ".", "--ecosystem", "python", "--package", "Sample.Cost"); code != 2 || !strings.Contains(out, "manifest") || !strings.Contains(out, "invalid .commitkin.yml") {
		t.Fatal(out)
	}
}

func TestDownstreamChecksReviewedDigestBeforeInference(t *testing.T) {
	const reviewed = "version: 1\necosystem: npm\nsetup: [npm ci]\ndependencies:\n  '@example/measures': npm test\n"
	const replacement = "version: 1\necosystem: ruby\nsetup: [bundle install]\ndependencies:\n  money: bundle exec ruby -Itest test/invoice_test.rb\n"
	consumer := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(reviewed))})
	producer := releaseCheckout(t, tree{"package.json": regularFile([]byte(`{"name":"@example/measures"}`))})
	t.Chdir(producer)
	if err := os.WriteFile(filepath.Join(consumer, downstreamFile), []byte(replacement), 0644); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(t.TempDir(), "invalid.yml")
	if err := os.WriteFile(overlay, []byte("invalid: ["), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		data string
	}{
		{[]string{"verify"}, replacement},
		{[]string{"verify", "--ecosystem", "npm"}, replacement},
		{[]string{"verify", "--config", overlay}, "invalid: ["},
		{[]string{"check"}, replacement},
	} {
		args := append(tc.args, consumer, "--package", "@example/measures", "--expect-config", checksum([]byte(reviewed)))
		code, out, _ := cliOutput(t, args...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Error != "stale verification: .commitkin.yml changed" ||
			len(report.Targets) != 1 || report.Targets[0].Manifest != checksum([]byte(tc.data)) || report.Targets[0].Config != nil || report.Execution != nil {
			t.Errorf("%v: expected stale config with the replacement digest, got %d %s", tc.args, code, out)
		}
	}
}

func TestDownstreamEcosystems(t *testing.T) {
	for _, tc := range []struct {
		eco, name, other, version, command, unsupported string
	}{
		{"npm", "@example/measures", "@example/rates", "1.2.3", "node --test test/invoice.test.ts", "node --test --eval foo"},
		{"python", "example-measures", "example-rates", "1.2.3", "pytest tests/test_invoice.py", "pytest ../test.py"},
		{"go", "example.org/measures/v2", "example.org/rates", "v2.0.0", "go test -run TestInvoice ./app", "go test -exec custom"},
		{"rust", "example-measures", "example-rates", "1.2.3", "cargo test --test invoice", "cargo test --no-run"},
		{"ruby", "example_measures", "example_rates", "1.2.3", "bundle exec ruby -Itest test/invoice_test.rb", "bundle exec ruby -e command"},
	} {
		t.Run(tc.eco, func(t *testing.T) {
			adapter := downstreamAdapters[tc.eco]
			if !validDownstreamRelease(tc.eco, tc.version) || validDownstreamRelease(tc.eco, "latest") {
				t.Fatal("expected an exact release")
			}
			for _, command := range []string{tc.unsupported, tc.command + " && true", "bash test", adapter.setup + " --extra"} {
				for _, setup := range []bool{true, false} {
					if _, err := commandArgs(tc.eco, command, setup); err == nil {
						t.Errorf("accepted %q", command)
					}
				}
			}
			ci := fmt.Sprintf(`jobs:
  test:
    defaults:
      run:
        working-directory: apps/invoices
    steps:
      - uses: %s@v1
        with:
          %s: "%s"
      - run: %s
      - run: %s
`, adapter.action, adapter.versionKey, adapter.runtime, adapter.setup, tc.command)
			root := releaseCheckout(t, tree{".github/workflows/ci.yml": regularFile([]byte(ci))})
			args := []string{"init", "--dir", root, "--ecosystem", tc.eco, "--package", tc.name, "--package", tc.other}
			code, out, _ := cliOutput(t, args...)
			var report downstreamReport
			if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Targets[0].Source != "ci" || fileExists(filepath.Join(root, downstreamFile)) {
				t.Fatal(code, out)
			}
			config, err := parseDownstream([]byte(report.Preview))
			if err != nil || config.Workdir != "apps/invoices" || config.Runtime != adapter.runtime ||
				config.Dependencies[tc.name] != tc.command || config.Dependencies[tc.other] != tc.command {
				t.Fatal(err, out)
			}
			if code, out, _ := cliOutput(t, append(args, "--write")...); code != 0 {
				t.Fatal(code, out)
			}
			digest := checksum([]byte(report.Preview))
			local := []string{"verify", root, "--package", tc.other, "--ecosystem", tc.eco, "--expect-config", digest}
			if code, out, _ := cliOutput(t, local...); code != 2 || !strings.Contains(out, digest) || !strings.Contains(out, "--allow-setup") {
				t.Fatal(code, out)
			}
			local[len(local)-1] = "stale"
			if code, out, _ := cliOutput(t, local...); code != 2 || !strings.Contains(out, "stale verification") {
				t.Fatal(code, out)
			}
			sha := strings.Repeat("a", 40)
			requests := 0
			client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.Method != "GET" || req.Header.Get("Authorization") != "" ||
					req.URL.String() != "https://raw.githubusercontent.com/example/invoices/"+sha+"/.commitkin.yml" {
					t.Fatalf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(report.Preview))}, nil
			})}
			var discovery downstreamReport
			err = discovery.run(t.Context(), client, downstreamOptions{command: "discover", eco: tc.eco, packages: []string{tc.name},
				repos: []string{"example/invoices"}, sha: sha, expected: digest})
			if err != nil || requests != 1 || discovery.Verdict != "discovered" || discovery.Execution != nil || discovery.Targets[0].Manifest != digest {
				t.Fatal(discovery, err)
			}
		})
	}
}

func TestDownstreamNativeProducer(t *testing.T) {
	for _, tc := range []struct{ eco, file, manifest, name string }{
		{"npm", "package.json", `{"name":"@example/measures"}`, "@example/measures"},
		{"go", "go.mod", "module example.org/measures/v2\n", "example.org/measures/v2"},
		{"rust", "Cargo.toml", "[package]\nname='example-measures'\n", "example-measures"},
		{"ruby", "example_measures.gemspec", "Gem::Specification.new\n", "example_measures"},
	} {
		t.Run(tc.eco, func(t *testing.T) {
			t.Chdir(releaseCheckout(t, tree{tc.file: regularFile([]byte(tc.manifest))}))
			side, name, err := producerInputs(t.Context(), downstreamOptions{eco: tc.eco})
			if err != nil || name != tc.name || side.Base.Digest != side.Candidate.Digest {
				t.Fatal(side, name, err)
			}
			if _, _, err := producerInputs(t.Context(), downstreamOptions{eco: tc.eco, pkg: "other"}); err == nil {
				t.Fatal("accepted a different producer")
			}
		})
	}
}

func TestDownstreamRecipePrecedence(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, eco := range []string{"npm", "python", "go", "rust", "ruby"} {
		t.Run(eco, func(t *testing.T) {
			recipe := sampleSetupRecipe(eco, "example/invoices", sha, []string{"sample-cost", "other-math"})
			recipe.BaseImage = "python:3.13-bookworm"
			recipe.AptPackages = nil
			recipe.Env = nil
			recipe.TestCmd = "pytest -q"
			recipe.SetupCmds = []string{"pip install pytest"}
			registry := setupRecipeBundle{SchemaVersion: setupRecipeSchemaVersion, Recipes: []setupRecipe{recipe}}
			files := tree{}
			selectSource := func(expected string, stale bool) {
				t.Helper()
				source, found, err := selectDownstream(eco, "example/invoices", sha, []string{"other-math"}, files, registry)
				if (err != nil) != stale || source != expected || (!stale && expected == "registry") != (found != nil) {
					t.Fatal(source, found, err)
				}
			}
			selectSource("registry", false)
			registry.Recipes[0].PinnedSHA = strings.Repeat("b", 40)
			selectSource("registry", true)
			files[downstreamFile] = regularFile([]byte("malformed"))
			selectSource("manifest", false)
			delete(files, downstreamFile)
			registry.Recipes = nil
			selectSource("fallback", false)
			if eco == "python" {
				c, source, err := downstreamProposal("python", files, []string{"other-math"}, &recipe)
				if source != "registry" || err != nil || c.Dependencies["other-math"] != "pytest -q" {
					t.Fatal(c, source, err)
				}
			}
		})
	}
}

func TestDownstreamRecipeCLI(t *testing.T) {
	root := releaseCheckout(t, tree{"README.md": regularFile([]byte("example"))})
	sha, err := git(t.Context(), root, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, eco := range setupRecipeEcosystems {
		name := "sample-cost"
		if eco == "go" {
			name = "example.org/cost"
		}
		adapter := downstreamAdapters[eco]
		recipe := sampleSetupRecipe(eco, "example/invoices", strings.TrimSpace(string(sha)), []string{name})
		recipe.BaseImage = adapter.image + ":" + adapter.runtime + "-bookworm"
		recipe.AptPackages, recipe.Env = nil, nil
		recipe.TestCmd, recipe.SetupCmds = adapter.test, []string{adapter.setup}
		path := filepath.Join(t.TempDir(), "recipe.json")
		if err := createJSON(path, recipe); err != nil {
			t.Fatal(err)
		}
		args := []string{"--package", name, "--dir", root, "--repo", "example/invoices", "--recipes", path, "--ecosystem", eco}
		var report downstreamReport
		code, out, _ := cliOutput(t, append([]string{"init"}, args...)...)
		if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Targets[0].Source != "registry" || !strings.Contains(report.Preview, adapter.test) {
			t.Fatal(eco, out)
		}
		if eco == "python" {
			for _, packages := range [][]string{
				{"--package", "other-math", "--package", "Sample.Cost"},
				{"--package", "Sample.Cost", "--package", "other-math"},
			} {
				multi := append(append([]string{"init"}, packages...), args[2:]...)
				if code, out, _ := cliOutput(t, multi...); code != 2 || !strings.Contains(out, "review registry targets one at a time") {
					t.Fatal(code, out)
				}
			}
			file := filepath.Join(root, "edit.py")
			if err := os.WriteFile(file, []byte("cost=2"), 0600); err != nil {
				t.Fatal(err)
			}
			code, out, _ = cliOutput(t, append([]string{"init"}, args...)...)
			if code != 2 || !strings.Contains(out, "stale setup recipe") {
				t.Fatal(out)
			}
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			recipe.PinnedSHA = strings.Repeat("b", 40)
			stale := filepath.Join(t.TempDir(), "stale.json")
			if err := createJSON(stale, recipe); err != nil {
				t.Fatal(err)
			}
			code, out, _ = cliOutput(t, "init", "--ecosystem", "python", "--dir", root, "--repo", "example/invoices", "--recipes", stale, "--package", "other-math", "--package", name)
			if code != 2 || !strings.Contains(out, "stale setup recipe") {
				t.Fatal(code, out)
			}
		}
	}
}

func TestDownstreamPublicArchive(t *testing.T) {
	sha := strings.Repeat("a", 40)
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": sha}}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "invoices-" + sha + "/" + downstreamFile, Mode: 0644, Size: int64(len(downstreamSample))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, downstreamSample); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "codeload.github.com" || req.Header.Get("Authorization") != "" {
			t.Fatal(req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(archive.Bytes()))}, nil
	})}
	source, err := publicDownstream(t.Context(), client, "example/invoices", sha, false)
	if err != nil || string(source.files[downstreamFile].data) != downstreamSample || source.Digest == "" {
		t.Fatal(source, err)
	}
	if _, err = publicDownstream(t.Context(), client, "example/invoices", strings.Repeat("b", 40), false); err == nil {
		t.Fatal("accepted a different pin")
	}
}

func TestDownstreamAnonymousDiscovery(t *testing.T) {
	sha := strings.Repeat("f", 40)
	var requests []string
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request %s", req.URL)
		}
		requests = append(requests, req.URL.Host+req.URL.Path)
		status, body := 200, downstreamSample
		switch req.URL.Path {
		case "/repos/example/invoices/commits/HEAD", "/repos/example/gap/commits/HEAD":
			body = fmt.Sprintf(`{"sha":%q}`, sha)
		case "/example/invoices/" + sha + "/.commitkin.yml":
		case "/example/gap/" + sha + "/.commitkin.yml":
			status = 404
		default:
			t.Fatalf("unexpected request %s", req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var r downstreamReport
	err := r.run(t.Context(), client, downstreamOptions{command: "discover", eco: "python", packages: []string{"sample-cost"}, repos: []string{"example/invoices", "example/gap"}})
	if err != nil || r.Verdict != "gaps" || r.Execution != nil || len(r.Targets) != 2 || r.Targets[0].Revision != sha || r.Targets[0].Gap != "" || r.Targets[1].Gap == "" || len(requests) != 4 {
		t.Fatal(r, requests, err)
	}
	if _, err := publicDownstream(t.Context(), client, "example/invoices", "main", false); err == nil {
		t.Fatal("unpinned execution")
	}
}

func TestDownstreamRunEvidence(t *testing.T) {
	pass := downstreamAttempt{Loaded: []string{"sample.py"}, Passed: 1, Artifact: "base", Installed: "base-files", Status: "pass", Tests: "one", Dependencies: "same"}
	fail := pass
	fail.Installed = "candidate-files"
	fail.Artifact, fail.Status, fail.Failure, fail.Code, fail.Passed, fail.Failed, fail.Failures = "candidate", "fail", "assert", 1, 0, 1, []string{"assert"}
	if pass.status() != "pass" || fail.status() != "fail" {
		t.Fatal("bad completed test status")
	}
	for _, item := range []struct {
		a    downstreamAttempt
		want string
	}{
		{downstreamAttempt{Skipped: 1}, "skipped"},
		{downstreamAttempt{Passed: 1}, "unverified_load"},
		{downstreamAttempt{Loaded: pass.Loaded, Errors: 1, Code: 1}, "inconclusive"},
		{downstreamAttempt{Loaded: pass.Loaded, Code: 5}, "inconclusive"},
	} {
		if item.a.status() != item.want {
			t.Fatal(item)
		}
	}
	check := func(want string, attempts ...downstreamAttempt) {
		t.Helper()
		if got := (downstreamRun{Attempts: attempts}).verdict("check"); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check("pass", pass, pass)
	check("base_failed", fail)
	check("inconclusive", pass, fail)
	check("inconclusive", pass, fail, pass, pass)
	check("inconclusive", pass, fail, fail, fail)
	check("regression", pass, fail, fail, pass)
	unchanged := fail
	unchanged.Installed = pass.Installed
	check("inconclusive", pass, unchanged, unchanged, pass)
	unchanged.Artifact = pass.Artifact
	check("inconclusive", pass, unchanged, unchanged, pass)
	unchanged.Installed = fail.Installed
	check("inconclusive", pass, unchanged, unchanged, pass)
	for _, change := range []func(*downstreamAttempt){
		func(a *downstreamAttempt) { a.Tests = "other" }, func(a *downstreamAttempt) { a.Artifact = "other" }, func(a *downstreamAttempt) { a.Failure = "other" }, func(a *downstreamAttempt) { a.Dependencies = "other" },
		func(a *downstreamAttempt) { a.Runtime = "other" }, func(a *downstreamAttempt) { a.ReleaseSHA = "other" },
	} {
		other := fail
		change(&other)
		check("inconclusive", pass, fail, other, pass)
	}
}

func TestDownstreamProducerSources(t *testing.T) {
	root := releaseCheckout(t, tree{"pyproject.toml": regularFile([]byte("[project]\nname = 'Sample_Cost'\n")), "cost.py": regularFile([]byte("value=1\n"))})
	t.Chdir(root)
	if err := os.WriteFile("cost.py", []byte("value=2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	p, pkg, err := producerInputs(t.Context(), downstreamOptions{eco: "python"})
	if err != nil || p.Base.Digest == p.Candidate.Digest || pkg != "sample-cost" || !p.Candidate.Local {
		t.Fatal(p, pkg, err)
	}
	if _, _, err = producerInputs(t.Context(), downstreamOptions{eco: "python", pkg: "wrong"}); err == nil {
		t.Fatal("accepted another package")
	}
	pinned, _, err := producerInputs(t.Context(), downstreamOptions{eco: "python", base: p.Base.Revision, head: p.Base.Revision})
	if err != nil || pinned.Base.Digest != pinned.Candidate.Digest {
		t.Fatal(pinned, err)
	}
	if err = os.Symlink("../outside", "link"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = producerInputs(t.Context(), downstreamOptions{eco: "python"}); err == nil {
		t.Fatal("accepted escaping link")
	}
}

func TestDownstreamBuildRequirementsByRevision(t *testing.T) {
	manifest := "[project]\nname='sample-cost'\n[build-system]\nrequires=['example-backend==1']\n"
	root := releaseCheckout(t, tree{"pyproject.toml": regularFile([]byte(manifest))})
	t.Chdir(root)
	if err := os.WriteFile("pyproject.toml", []byte(strings.Replace(manifest, "==1", "==2", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	p, _, err := producerInputs(t.Context(), downstreamOptions{eco: "python"})
	if err != nil || !slices.Equal(p.Base.Build, []string{"example-backend==1"}) || !slices.Equal(p.Candidate.Build, []string{"example-backend==2"}) {
		t.Fatal(p.Base.Build, p.Candidate.Build, err)
	}
}

func TestDownstreamCheckReportsExcludedProducerChanges(t *testing.T) {
	consumer := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(downstreamSample))})
	root := releaseCheckout(t, tree{"pyproject.toml": regularFile([]byte("[project]\nname='sample-cost'\n"))})
	t.Chdir(root)
	const path = "data/auth.json"
	if err := (tree{path: regularFile([]byte("original"))}).write(root); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", "-f", path)
	mustGit(t, root, "commit", "-qm", "add data")
	base := strings.TrimSpace(mustGit(t, root, "rev-parse", "HEAD"))
	checkGap := func(args ...string) {
		t.Helper()
		code, out, _ := cliOutput(t, append([]string{"check", consumer, "--json"}, args...)...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "incomplete" || report.Package != "sample-cost" || report.Execution != nil ||
			len(report.Targets) != 1 || report.Targets[0].Gap != report.Error || !strings.Contains(report.Error, "excluded") ||
			!strings.Contains(report.Error, path) || strings.Contains(out, "private-value") {
			t.Fatalf("expected an excluded producer change before setup, got %d %s", code, out)
		}
	}
	if err := os.WriteFile(path, []byte("private-value"), 0600); err != nil {
		t.Fatal(err)
	}
	checkGap()
	if _, _, err := producerInputs(t.Context(), downstreamOptions{eco: "python", base: base, head: base}); err != nil {
		t.Fatal("working changes affected a pinned comparison", err)
	}
	mustGit(t, root, "add", path)
	if err := os.WriteFile("pyproject.toml", []byte("[project]\nname='sample-cost'\nversion='2.0'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	checkGap()
	mustGit(t, root, "commit", "-qm", "change data")
	head := strings.TrimSpace(mustGit(t, root, "rev-parse", "HEAD"))
	checkGap("--base", base)
	checkGap("--base", base, "--head", head)

	// An unchanged exclusion must not block other work or enter either snapshot.
	p, _, err := producerInputs(t.Context(), downstreamOptions{eco: "python"})
	if err != nil || p.Base.Digest == p.Candidate.Digest {
		t.Fatal(err, p.Base.Digest, p.Candidate.Digest)
	}
	for _, side := range []downstreamRevision{p.Base, p.Candidate} {
		if _, ok := side.files[path]; ok {
			t.Fatal("excluded file in producer snapshot")
		}
	}
	mustGit(t, root, "rm", "-q", path)
	checkGap()
	mustGit(t, root, "commit", "-qm", "remove data")
	if err := (tree{
		path:         regularFile([]byte("private-value")),
		".gitignore": regularFile([]byte("!data/\n!data/auth.json\n")),
	}).write(root); err != nil {
		t.Fatal(err)
	}
	checkGap()
	if err := os.WriteFile(".gitignore", []byte("data/auth.json\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := producerInputs(t.Context(), downstreamOptions{eco: "python"}); err != nil {
		t.Fatal("ignored untracked file blocked the comparison", err)
	}
}

func TestDownstreamCacheIntegrity(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "snapshot")
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyDependencyArchive(file, filepath.Join(dir, "copy"), checksum([]byte("original"))); err == nil {
		t.Fatal("expected mismatch")
	}
}

func TestDownstreamConcurrentCachePublication(t *testing.T) {
	cache := t.TempDir()
	entry := filepath.Join(cache, "same-key")
	start := make(chan struct{})
	var writers sync.WaitGroup
	for i := range 12 {
		payload := []byte(fmt.Sprintf("prepared archive %d", i))
		file := filepath.Join(t.TempDir(), "local.tar")
		if err := os.WriteFile(file, payload, 0600); err != nil {
			t.Fatal(err)
		}
		writers.Go(func() {
			<-start
			if err := publishDependencyArchive(entry, file, checksum(payload)); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	writers.Wait()
	digest, err := readBoundedFile(filepath.Join(entry, "archive.sha256"), 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDependencyArchive(filepath.Join(entry, "archive.tar"), filepath.Join(t.TempDir(), "copy"), string(digest)); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestDownstreamWorkflowStepDirectories(t *testing.T) {
	workflow := `defaults:
  run:
    working-directory: apps/invoices
jobs:
  test:
    steps:
      - run: pip install -r requirements.txt
      - run: pip install -r tools.txt
        working-directory: deps
      - run: pytest tests
`
	for _, tc := range []struct{ ci, source, dir, setup, test string }{
		{workflow, "ci", "apps/invoices", "pip install -r requirements.txt", "pytest tests"},
		{strings.Replace(workflow, "    steps:", "    defaults:\n      run:\n        working-directory: ./billing/\n    steps:", 1),
			"ci", "billing", "pip install -r requirements.txt", "pytest tests"},
		{strings.Replace(strings.Replace(workflow, "apps/invoices", ".", 1), "      - run: pip install -r requirements.txt\n", "", 1),
			"fallback", "", downstreamAdapters["python"].setup, "pytest"},
		{workflow + "        working-directory: ./deps/\n", "ci", "deps", "pip install -r tools.txt", "pytest tests"},
	} {
		files := tree{".github/workflows/ci.yml": regularFile([]byte(tc.ci))}
		c, source, err := downstreamProposal("python", files, []string{"sample-cost"}, nil)
		if err != nil || source != tc.source || c.Workdir != tc.dir || !slices.Equal(c.Setup, []string{tc.setup}) || c.Dependencies["sample-cost"] != tc.test {
			t.Fatalf("workflow %s got %+v %q %v", tc.ci, c, source, err)
		}
	}
}

func TestDownstreamExistingRoutes(t *testing.T) {
	for _, args := range [][]string{
		{"--connected"},
		{"--consumer", "example/invoices", "--verbose"},
		{"--consumer=example/invoices", "--human"},
		{"--discover-gaps"},
	} {
		if !isConnectedCheckArgs(args) {
			t.Fatal("expected connected check route", args)
		}
	}
	for _, args := range [][]string{
		{"acme/invoices"},
		{"../invoices"},
		{"--verbose", "acme/invoices"},
		{"acme/invoices", "--json"},
		{"--", "../invoices"},
	} {
		if isConnectedCheckArgs(args) || !hasPositionalTarget(args) {
			t.Fatal("expected direct positional check route", args)
		}
	}
}

func TestDownstreamNativeSelectorsAndProposals(t *testing.T) {
	for _, cmd := range []string{
		"cargo test --features a,b",
		`cargo test --features "a b"`,
		"cargo test --features=a,b",
		"cargo test --test=invoice",
		"cargo test billing::test_total -- --exact",
		"cargo test -- --ignored",
	} {
		if _, err := commandArgs("rust", cmd, false); err != nil {
			t.Errorf("rejected valid Cargo command %q: %v", cmd, err)
		}
	}
	for _, cmd := range []string{
		"cargo test foo bar",
		"cargo test -- --nocapture",
		"cargo test --features=-bad",
		"cargo test --lib=1",
	} {
		if _, err := commandArgs("rust", cmd, false); err == nil {
			t.Errorf("accepted invalid Cargo command %q", cmd)
		}
	}
	if _, err := commandArgs("ruby", "bundle exec ruby -Ilib:test test/invoice_test.rb", false); err != nil {
		t.Fatalf("rejected valid Ruby -Ilib:test command: %v", err)
	}

	// Patch Python version, ./workdir/, and repeated native setup steps should still produce valid manifests.
	pyCI := `jobs:
  test:
    defaults:
      run:
        working-directory: ./apps/billing/
    steps:
      - uses: actions/setup-python@v5
        with:
          python-version: "3.13.1"
      - run: pip install -e ".[test]"
      - run: pytest
`
	pyRoot := releaseCheckout(t, tree{".github/workflows/ci.yml": regularFile([]byte(pyCI))})
	code, out, _ := cliOutput(t, "init", "--ecosystem", "python", "--dir", pyRoot, "--package", "Sample_Cost")
	var pyReport downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &pyReport) != nil {
		t.Fatalf("python init failed: %d %s", code, out)
	}
	pyCfg, err := parseDownstream([]byte(pyReport.Preview))
	if err != nil || pyCfg.Runtime != "3.13" || pyCfg.Workdir != "apps/billing" || pyCfg.Dependencies["sample-cost"] != "pytest" {
		t.Fatalf("unexpected python proposal: %+v %v", pyCfg, err)
	}

	oldPyCI := strings.Replace(pyCI, `"3.13.1"`, `"3.10"`, 1)
	oldRoot := releaseCheckout(t, tree{".github/workflows/ci.yml": regularFile([]byte(oldPyCI))})
	code, out, _ = cliOutput(t, "init", "--ecosystem", "python", "--dir", oldRoot, "--package", "sample-cost")
	if code != 0 || json.Unmarshal([]byte(out), &pyReport) != nil {
		t.Fatalf("unsupported python CI version broke init: %d %s", code, out)
	}
	if pyCfg, err := parseDownstream([]byte(pyReport.Preview)); err != nil || pyCfg.Runtime != "3.12" {
		t.Fatalf("expected default runtime fallback, got %+v %v", pyCfg, err)
	}

	npmCI := `jobs:
  test:
    steps:
      - run: npm ci
      - run: npm ci
      - run: npm test
`
	npmRoot := releaseCheckout(t, tree{".github/workflows/ci.yml": regularFile([]byte(npmCI))})
	code, out, _ = cliOutput(t, "init", "--ecosystem", "npm", "--dir", npmRoot, "--package", "@example/measures")
	var npmReport downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &npmReport) != nil {
		t.Fatalf("npm init with repeated setup failed: %d %s", code, out)
	}
	if cfg, err := parseDownstream([]byte(npmReport.Preview)); err != nil || len(cfg.Setup) != 1 {
		t.Fatalf("expected single npm setup step, got %+v %v", cfg, err)
	}

	// check without --package against a consumer lacking .commitkin.yml should still populate the inferred package in the proposal.
	producer := releaseCheckout(t, tree{"package.json": regularFile([]byte(`{"name":"@example/measures"}`))})
	t.Chdir(producer)
	checkArgs := []string{"check", npmRoot, "--ecosystem", "npm"}
	if code, out, _ = cliOutput(t, checkArgs...); code != 2 || !strings.Contains(out, "does not appear to depend") {
		t.Fatalf("CI alone cannot establish a dependency: %d %s", code, out)
	}
	manifests := tree{
		"package.json":      regularFile([]byte(`{"dependencies":{"@example/measures":"^1"},"scripts":{"test":"node --test"}}`)),
		"package-lock.json": regularFile([]byte(`{"lockfileVersion":3,"packages":{"node_modules/@example/measures":{"version":"1.0.0"}}}`)),
	}
	if err := manifests.write(npmRoot); err != nil {
		t.Fatal(err)
	}
	code, out, _ = cliOutput(t, checkArgs...)
	var checkReport downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &checkReport) != nil || len(checkReport.Targets) != 1 || checkReport.Targets[0].Config == nil ||
		checkReport.Targets[0].Config.Dependencies["@example/measures"] != "npm test" {
		t.Fatalf("expected inferred package in missing-manifest proposal, got %d %s", code, out)
	}
}

func TestDownstreamRegistryRequiresPinBeforeSearch(t *testing.T) {
	called := false
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		called = true
		return nil, fmt.Errorf("unexpected network request: %s", req.URL)
	})}
	var r downstreamReport
	err := r.run(t.Context(), client, downstreamOptions{command: "discover", eco: "python", packages: []string{"sample-cost"}, registry: "recipes.json"})
	if err == nil || called {
		t.Fatalf("expected fast error without network call, got err=%v called=%v", err, called)
	}
}

func TestDownstreamSandboxSkipsUnusedSuiteAndSetsReadablePerms(t *testing.T) {
	r := runtime{label: "test", config: inputs{packageFields: packageFields{Ecosystem: "npm"}}}
	args := r.sandbox("c", "none", "4g")
	if slices.Contains(args, "-v") {
		t.Fatalf("expected no suite bind mount when r.suite is empty, got %v", args)
	}
	dir := t.TempDir()
	src := downstreamSource{files: tree{"a.txt": regularFile([]byte("hello"))}, links: map[string]bool{}}
	if err := writeDownstreamArchive(dir, "consumer.tar", "consumer", src); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "consumer.tar"))
	if err != nil || info.Mode().Perm() != 0444 {
		t.Fatalf("expected 0444 mode on archive, got %v %v", info, err)
	}
}

func TestDownstreamAdapterHelpers(t *testing.T) {
	if out, err := exec.Command("python3", "-B", "downstream_adapter_test.py").CombinedOutput(); err != nil {
		t.Fatalf("adapter helper tests failed:\n%s", out)
	}
}

func TestDownstreamRequiresEcosystem(t *testing.T) {
	empty := releaseCheckout(t, tree{"README.md": regularFile([]byte("hi\n"))})
	t.Chdir(empty)
	for _, args := range [][]string{
		{"init", "--package", "sample-cost"},
	} {
		code, out, _ := cliOutput(t, args...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "supply --ecosystem") || report.Ecosystem != "" {
			t.Fatalf("%v: expected missing-ecosystem error, got code=%d out=%s", args, code, out)
		}
	}
}

func testTarGzArchive(t *testing.T, repo, sha string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": sha}}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Base(repo) + "-" + sha
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: root + "/" + name, Mode: 0644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func runDownstreamWithClient(t *testing.T, client *http.Client, args ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	capture := func(name string) *os.File {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	read := func(f *os.File) string {
		t.Helper()
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	out, diagnostics := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = out, diagnostics }()
	os.Stdout, os.Stderr = capture("stdout"), capture("stderr")
	code := run(t.Context(), args, client)
	return code, read(os.Stdout), read(os.Stderr)
}

func TestDownstreamCheckPositionalAndFlagParsing(t *testing.T) {
	producer := releaseCheckout(t, tree{"money.gemspec": regularFile([]byte("Gem::Specification.new\n"))})
	t.Chdir(producer)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"check", "acme/invoices", "other/app"}, "expected at most one consumer target"},
		{[]string{"check", "not-a-repo"}, "expected owner/repo or an existing local directory"},
		{[]string{"check", "acme/invoices", "--human", "--json"}, "choose either --human or --json"},
	} {
		code, out, _ := cliOutput(t, tc.args...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, tc.want) {
			t.Fatalf("%v: want %q, got code=%d out=%s", tc.args, tc.want, code, out)
		}
	}

	// Existing local directory with owner/repo shape resolves locally.
	localNamed := filepath.Join(producer, "acme", "invoices")
	if err := os.MkdirAll(localNamed, 0755); err != nil {
		t.Fatal(err)
	}
	opts := downstreamOptions{command: "check"}
	if err := resolveDownstreamPositional(&opts, []string{"acme/invoices"}); err != nil || opts.dir != "acme/invoices" || opts.public {
		t.Fatalf("expected existing local dir to resolve locally, got %+v %v", opts, err)
	}
	for _, command := range []string{"check", "verify"} {
		pinned := downstreamOptions{command: command, sha: strings.Repeat("a", 40)}
		if err := resolveDownstreamPositional(&pinned, []string{"acme/invoices"}); err != nil || !pinned.public || pinned.dir != "" || !slices.Equal(pinned.repos, []string{"acme/invoices"}) {
			t.Fatalf("expected pinned public repository, got %+v %v", pinned, err)
		}
		code, out, _ := cliOutput(t, command, "./acme/invoices", "--consumer-sha", pinned.sha, "--package", "money")
		if code != 2 || !strings.Contains(out, "choose a local checkout or a public revision") {
			t.Fatalf("expected explicit local path to reject SHA, got %d %s", code, out)
		}
	}
}

func TestDownstreamCheckEcosystemAutoDetection(t *testing.T) {
	const rubyConfig = `version: 1
ecosystem: ruby
runtime: "4.0.10"
setup:
  - bundle install
dependencies:
  money: bundle exec ruby -Itest test/invoice_test.rb
`
	// Producer has both money.gemspec and package.json (e.g. docs tooling); .commitkin.yml disambiguates to ruby.
	producer := releaseCheckout(t, tree{
		"money.gemspec": regularFile([]byte("Gem::Specification.new\n")),
		"package.json":  regularFile([]byte(`{"name":"money-docs"}`)),
	})
	consumer := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(rubyConfig))})
	t.Chdir(producer)

	code, out, _ := cliOutput(t, "check", consumer)
	var report downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("expected JSON report, got code=%d out=%s", code, out)
	}
	if report.Ecosystem != "ruby" || report.Package != "money" || !strings.Contains(report.Error, "--allow-setup") {
		t.Fatalf("expected ruby/money auto-detection, got %+v", report)
	}

	// Explicit --ecosystem mismatch must still be rejected.
	code, out, _ = cliOutput(t, "check", consumer, "--ecosystem", "npm")
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "does not opt in") {
		t.Fatalf("expected mismatch error, got code=%d out=%s", code, out)
	}

	// Missing .commitkin.yml with ambiguous multi-manifest producer requires --ecosystem.
	noManifest := releaseCheckout(t, tree{"README.md": regularFile([]byte("hello"))})
	code, out, _ = cliOutput(t, "check", noManifest)
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "multiple ecosystems detected") {
		t.Fatalf("expected multiple ecosystems error, got code=%d out=%s", code, out)
	}

	// Missing .commitkin.yml with single-manifest producer infers ecosystem and builds proposal.
	singleProducer := releaseCheckout(t, tree{"money.gemspec": regularFile([]byte("Gem::Specification.new\n"))})
	t.Chdir(singleProducer)
	code, out, _ = cliOutput(t, "check", noManifest)
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Ecosystem != "ruby" || report.Package != "money" ||
		len(report.Targets) != 1 || report.Targets[0].Config == nil || report.Targets[0].Config.Dependencies["money"] == "" {
		t.Fatalf("expected fallback ruby proposal, got code=%d out=%s", code, out)
	}
}

func TestDownstreamCheckPinnedRetry(t *testing.T) {
	producer := releaseCheckout(t, tree{"pyproject.toml": regularFile([]byte("[project]\nname='sample-cost'\n"))})
	t.Chdir(producer)
	base := strings.TrimSpace(mustGit(t, producer, "rev-parse", "HEAD"))
	sha := strings.Repeat("a", 40)
	config := filepath.Join(t.TempDir(), "team's config.yml")
	cache := filepath.Join(t.TempDir(), "local $cache")
	if err := os.WriteFile(config, []byte(downstreamSample), 0600); err != nil {
		t.Fatal(err)
	}
	original := isInteractive
	t.Cleanup(func() { isInteractive = original })
	isInteractive = func() bool { return false }

	args := []string{"check", "example/invoices", "--consumer-sha", sha,
		"--ecosystem", "python", "--package", "sample-cost", "--config", config,
		"--base", base, "--head", base, "--release", "1.2.3", "--consumer-version", "2.0", "--producer-version", "1.3",
		"--image", "sha256:" + strings.Repeat("1", 64), "--cache-dir", cache, "--offline-setup", "--json", "--verbose"}
	code, out, _ := cliOutput(t, args...)
	var report downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || len(report.Targets) != 1 {
		t.Fatalf("expected an approval request, got %d %s", code, out)
	}
	target := report.Targets[0]
	if !target.Overlay || target.Manifest != checksum([]byte(downstreamSample)) || target.Digest != "" {
		t.Errorf("only the config is available before downloading the archive: %+v", target)
	}
	_, command, ok := strings.Cut(report.Error, "\n  ")
	if !ok {
		t.Fatal(report.Error)
	}
	// Parse the suggested arguments with a shell without invoking the CLI or Docker.
	raw, err := exec.Command("sh", "-c", "printf '%s\\000' "+command).Output()
	if err != nil {
		t.Fatalf("cannot parse %q: %v", command, err)
	}
	got := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	want := append([]string{"commitkin"}, args...)
	want = append(want, "--expect-config", target.Manifest, "--allow-setup")
	if !slices.Equal(got, want) {
		t.Fatalf("retry arguments:\n got %q\nwant %q", got, want)
	}
}

func TestDownstreamCheckPublicInteractiveAndSecurity(t *testing.T) {
	const rubyConfig = `version: 1
ecosystem: ruby
runtime: "4.0.10"
setup:
  - bundle install
dependencies:
  money: bundle exec ruby -Itest test/invoice_test.rb
`
	sha := strings.Repeat("a", 40)
	digest := checksum([]byte(rubyConfig))
	producer := releaseCheckout(t, tree{
		"money.gemspec": regularFile([]byte("Gem::Specification.new\n")),
		"lib/money.rb":  regularFile([]byte("module Money; end\n")),
	})
	t.Chdir(producer)
	if err := os.WriteFile("lib/money.rb", []byte("module Money; VERSION = '2'; end\n"), 0644); err != nil {
		t.Fatal(err)
	}

	archiveBody := testTarGzArchive(t, "acme/invoices", sha, map[string]string{
		downstreamFile:         rubyConfig,
		"test/invoice_test.rb": "class InvoiceTest; end\n",
	})
	tamperedArchive := testTarGzArchive(t, "acme/invoices", sha, map[string]string{
		downstreamFile:         strings.Replace(rubyConfig, "invoice_test.rb", "other_test.rb", 1),
		"test/invoice_test.rb": "class InvoiceTest; end\n",
	})

	var mu sync.Mutex
	var requests []string
	useTampered := false
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request %s", req.URL)
		}
		mu.Lock()
		requests = append(requests, req.URL.Host+req.URL.Path)
		tampered := useTampered
		mu.Unlock()
		switch req.URL.Host + req.URL.Path {
		case "api.github.com/repos/acme/invoices/commits/HEAD":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sha":%q}`, sha)))}, nil
		case "raw.githubusercontent.com/acme/invoices/" + sha + "/.commitkin.yml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(rubyConfig))}, nil
		case "codeload.github.com/acme/invoices/tar.gz/" + sha:
			body := archiveBody
			if tampered {
				body = tamperedArchive
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
		default:
			t.Fatalf("unexpected request %s", req.URL)
			return nil, nil
		}
	})}
	resetRequests := func() {
		mu.Lock()
		requests = nil
		useTampered = false
		mu.Unlock()
	}

	// 1. Strict --allow-setup rejection without pins (zero network requests).
	resetRequests()
	for _, args := range [][]string{
		{"check", "acme/invoices", "--allow-setup"},
		{"check", "acme/invoices", "--consumer-sha", sha, "--allow-setup"},
	} {
		code, out, _ := runDownstreamWithClient(t, client, args...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "--allow-setup with a public consumer requires") {
			t.Fatalf("%v: expected strict pin error, got code=%d out=%s", args, code, out)
		}
	}
	if len(requests) != 0 {
		t.Fatalf("expected zero network requests on unpinned --allow-setup, got %v", requests)
	}

	// 2. Non-interactive public check discovers HEAD & .commitkin.yml without downloading tarball or checking Docker.
	origInteractive := isInteractive
	origEnv := resolveDownstreamEnv
	origExec := executeDownstreamRun
	origPromptIn, origPromptOut := promptInput, promptOutput
	t.Cleanup(func() {
		isInteractive = origInteractive
		resolveDownstreamEnv = origEnv
		executeDownstreamRun = origExec
		promptInput, promptOutput = origPromptIn, origPromptOut
	})

	isInteractive = func() bool { return false }
	envChecks := 0
	resolveDownstreamEnv = func(ctx context.Context, eco string, c *downstreamConfig, imageOverride string) (environment, error) {
		envChecks++
		return environment{Image: "sha256:" + strings.Repeat("1", 64), Platform: "linux/arm64"}, nil
	}
	resetRequests()
	code, out, _ := runDownstreamWithClient(t, client, "check", "acme/invoices")
	var report downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("expected JSON report, got code=%d out=%s", code, out)
	}
	wantCmd := fmt.Sprintf("commitkin check acme/invoices --consumer-sha %s --ecosystem ruby --package money --expect-config %s --allow-setup", sha, digest)
	if report.Ecosystem != "ruby" || report.Package != "money" || len(report.Targets) != 1 ||
		report.Targets[0].Revision != sha || report.Targets[0].Manifest != digest ||
		!strings.Contains(report.Error, wantCmd) || envChecks != 0 || len(requests) != 2 {
		t.Fatalf("unexpected non-interactive result: report=%+v envChecks=%d requests=%v", report, envChecks, requests)
	}

	// 3. Interactive TTY: missing local Docker image fails BEFORE prompting and BEFORE tarball download.
	isInteractive = func() bool { return true }
	var promptBuf bytes.Buffer
	promptOutput = &promptBuf
	promptInput = strings.NewReader("y\n")
	resolveDownstreamEnv = func(ctx context.Context, eco string, c *downstreamConfig, imageOverride string) (environment, error) {
		envChecks++
		return environment{}, errors.New("local Docker image not available; review and pull before running:\n  docker pull ruby:4.0.10-bookworm")
	}
	resetRequests()
	code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices")
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "docker pull ruby:4.0.10-bookworm") || promptBuf.Len() != 0 || len(requests) != 2 {
		t.Fatalf("expected early missing-image failure without prompt or tarball, got code=%d err=%q prompt=%q requests=%v", code, report.Error, promptBuf.String(), requests)
	}

	// 4. Interactive TTY: declined prompt exits cleanly without downloading tarball or executing Docker.
	verifiedEnv := environment{Image: "sha256:" + strings.Repeat("2", 64), Platform: "linux/arm64"}
	resolveDownstreamEnv = func(ctx context.Context, eco string, c *downstreamConfig, imageOverride string) (environment, error) {
		return verifiedEnv, nil
	}
	executed := 0
	executeDownstreamRun = func(run *downstreamRun, ctx context.Context, o downstreamOptions, target downstreamTarget, p *downstreamProducer, preflight environment) error {
		executed++
		return nil
	}
	for _, reply := range []string{"n\n", "\n", ""} {
		promptBuf.Reset()
		promptInput = strings.NewReader(reply)
		resetRequests()
		code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices")
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Error != "setup not approved" || len(requests) != 2 || executed != 0 {
			t.Fatalf("reply %q: expected setup not approved without tarball, got code=%d err=%q requests=%v executed=%d", reply, code, report.Error, requests, executed)
		}
		promptText := promptBuf.String()
		for _, want := range []string{
			"acme/invoices @ " + sha,
			"https://github.com/acme/invoices/blob/" + sha + "/.commitkin.yml",
			digest,
			"ruby:4.0.10-bookworm",
			"bundle install",
			"bundle exec ruby -Itest test/invoice_test.rb",
			"uncommitted changes",
			"Run setup and tests in Docker? [y/N]:",
		} {
			if !strings.Contains(promptText, want) {
				t.Fatalf("prompt missing %q:\n%s", want, promptText)
			}
		}
	}

	// 5. Interactive TTY: approved prompt downloads pinned tarball, verifies digest, and passes full source + preflight env.
	promptBuf.Reset()
	promptInput = strings.NewReader("yes\n")
	resetRequests()
	var gotTarget downstreamTarget
	var gotEnv environment
	executeDownstreamRun = func(run *downstreamRun, ctx context.Context, o downstreamOptions, target downstreamTarget, p *downstreamProducer, preflight environment) error {
		executed++
		gotTarget = target
		gotEnv = preflight
		pass := downstreamAttempt{Side: "base", Status: "pass", Passed: 1, Loaded: []string{"money.rb"}, Artifact: "a", Installed: "i", Dependencies: "d", Tests: "t", Selected: "1.0", ReleaseSHA: "r", Runtime: "4.0.10"}
		cand := pass
		cand.Side = "candidate"
		run.Attempts = []downstreamAttempt{pass, cand}
		return nil
	}
	code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices")
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "pass" || executed != 1 || len(requests) != 3 {
		t.Fatalf("expected passing approved run, got code=%d out=%s executed=%d requests=%v", code, out, executed, requests)
	}
	if gotEnv != verifiedEnv || gotTarget.files["test/invoice_test.rb"].data == nil || gotTarget.Digest == "" {
		t.Fatalf("expected pre-verified env and full tarball files, got env=%+v target=%+v", gotEnv, gotTarget)
	}

	// 6. Interactive TTY: TOCTOU mismatch between raw.githubusercontent.com and codeload tarball aborts before execution.
	promptBuf.Reset()
	promptInput = strings.NewReader("y\n")
	resetRequests()
	useTampered = true
	executed = 0
	code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices")
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "stale verification") || executed != 0 {
		t.Fatalf("expected stale verification abort on TOCTOU mismatch, got code=%d out=%s executed=%d", code, out, executed)
	}

	// 7. Context cancellation during interactive prompt returns promptly.
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close(); _ = pr.Close() })
	promptBuf.Reset()
	promptInput = pr
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if approved, err := confirmDownstreamSetup(ctx, report, report.Targets[0], verifiedEnv, downstreamOptions{command: "check", public: true}); approved || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got approved=%v err=%v", approved, err)
	}

	// 8. Pinned non-interactive --allow-setup succeeds without prompting.
	isInteractive = func() bool { return false }
	promptBuf.Reset()
	resetRequests()
	executed = 0
	code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices", "--consumer-sha", sha, "--expect-config", digest, "--allow-setup")
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "pass" || executed != 1 || promptBuf.Len() != 0 {
		t.Fatalf("expected pinned non-interactive pass, got code=%d out=%s executed=%d prompt=%q", code, out, executed, promptBuf.String())
	}

	overlay := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(overlay, []byte(rubyConfig), 0600); err != nil {
		t.Fatal(err)
	}
	resetRequests()
	useTampered = true
	code, out, _ = runDownstreamWithClient(t, client, "check", "acme/invoices", "--consumer-sha", sha, "--config", overlay, "--allow-setup")
	wantTree := tree{downstreamFile: regularFile([]byte(rubyConfig)), "test/invoice_test.rb": regularFile([]byte("class InvoiceTest; end\n"))}
	if code != 0 || !gotTarget.Overlay || gotTarget.Digest != wantTree.digest() || len(requests) != 1 {
		t.Fatalf("expected the full archive with the local config, got %d %s requests=%v", code, out, requests)
	}
}

func TestDownstreamCheckLocalShorthandAndTTYOutput(t *testing.T) {
	const rubyConfig = `version: 1
ecosystem: ruby
runtime: "4.0.10"
setup:
  - bundle install
dependencies:
  money: bundle exec ruby -Itest test/invoice_test.rb
`
	producer := releaseCheckout(t, tree{"money.gemspec": regularFile([]byte("Gem::Specification.new\n"))})
	consumer := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(rubyConfig))})
	if _, err := git(t.Context(), consumer, nil, "remote", "add", "origin", "https://github.com/acme/invoices.git"); err != nil {
		t.Fatal(err)
	}
	consumerNoOrigin := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(rubyConfig))})
	t.Chdir(producer)

	origTerminal := isTerminal
	origInteractive := isInteractive
	origEnv := resolveDownstreamEnv
	origExec := executeDownstreamRun
	origPromptIn, origPromptOut := promptInput, promptOutput
	t.Cleanup(func() {
		isTerminal = origTerminal
		isInteractive = origInteractive
		resolveDownstreamEnv = origEnv
		executeDownstreamRun = origExec
		promptInput, promptOutput = origPromptIn, origPromptOut
	})

	resolveDownstreamEnv = func(ctx context.Context, eco string, c *downstreamConfig, imageOverride string) (environment, error) {
		return environment{Image: "sha256:" + strings.Repeat("3", 64), Platform: "linux/arm64"}, nil
	}
	executeDownstreamRun = func(run *downstreamRun, ctx context.Context, o downstreamOptions, target downstreamTarget, p *downstreamProducer, preflight environment) error {
		pass := downstreamAttempt{Side: "base", Status: "pass", Passed: 1, Loaded: []string{"money.rb"}, Artifact: "a", Installed: "i", Dependencies: "d", Tests: "t", Selected: "1.0", ReleaseSHA: "r", Runtime: "4.0.10"}
		cand := pass
		cand.Side = "candidate"
		run.Attempts = []downstreamAttempt{pass, cand}
		return nil
	}

	// Interactive TTY stdout defaults to human-readable output and infers repo from origin.
	isTerminal = func(f *os.File) bool { return f == os.Stdout || f == os.Stderr || f == os.Stdin }
	isInteractive = func() bool { return true }
	var promptBuf bytes.Buffer
	promptOutput = &promptBuf
	promptInput = strings.NewReader("y\n")
	code, out, _ := cliOutput(t, "check", consumer)
	if code != 0 || strings.HasPrefix(strings.TrimSpace(out), "{") || !strings.Contains(out, "acme/invoices") || !strings.Contains(out, "pass") {
		t.Fatalf("expected human output on TTY, got code=%d out=%q", code, out)
	}

	// --json forces valid JSON even when stdout is a TTY, while prompt stays on stderr.
	promptBuf.Reset()
	promptInput = strings.NewReader("y\n")
	code, out, _ = cliOutput(t, "check", consumer, "--json")
	var report downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "pass" || report.Targets[0].Repository != "acme/invoices" || promptBuf.Len() == 0 {
		t.Fatalf("expected JSON output with --json on TTY, got code=%d out=%q prompt=%q", code, out, promptBuf.String())
	}
	for _, want := range []string{consumer, "local working tree", "uncommitted changes", "unignored new files", report.Targets[0].Digest, "no uncommitted changes"} {
		if !strings.Contains(promptBuf.String(), want) {
			t.Errorf("local prompt missing %q:\n%s", want, promptBuf.String())
		}
	}

	// Local checkout without GitHub origin also works with --allow-setup and interspersed flags.
	isTerminal = func(f *os.File) bool { return false }
	isInteractive = func() bool { return false }
	code, out, _ = cliOutput(t, "check", consumerNoOrigin, "--allow-setup")
	var noOriginReport downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &noOriginReport) != nil || noOriginReport.Verdict != "pass" || noOriginReport.Targets[0].Repository != "" {
		t.Fatalf("expected local checkout without origin to pass, got code=%d out=%q", code, out)
	}
}

func TestDownstreamCheckOfflinePromptWithExplicitBase(t *testing.T) {
	producer := releaseCheckout(t, tree{"pyproject.toml": regularFile([]byte("[project]\nname='sample-cost'\n"))})
	consumer := releaseCheckout(t, tree{downstreamFile: regularFile([]byte(downstreamSample))})
	t.Chdir(producer)
	base := strings.TrimSpace(mustGit(t, producer, "rev-parse", "HEAD"))
	if err := os.WriteFile("cost.py", []byte("value=2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, producer, "add", "cost.py")
	mustGit(t, producer, "commit", "-qm", "newer commit")
	head := strings.TrimSpace(mustGit(t, producer, "rev-parse", "HEAD"))

	interactive, preflight := isInteractive, resolveDownstreamEnv
	in, out := promptInput, promptOutput
	t.Cleanup(func() {
		isInteractive, resolveDownstreamEnv = interactive, preflight
		promptInput, promptOutput = in, out
	})
	isInteractive = func() bool { return true }
	resolveDownstreamEnv = func(context.Context, string, *downstreamConfig, string) (environment, error) {
		return environment{}, nil
	}
	var prompt bytes.Buffer
	promptInput, promptOutput = strings.NewReader("n\n"), &prompt
	code, result, _ := cliOutput(t, "check", consumer, "--base", base, "--offline-setup", "--cache-dir", t.TempDir())
	if code != 2 || !strings.Contains(result, "setup not approved") {
		t.Fatalf("expected a declined prompt, got %d %s", code, result)
	}
	text := prompt.String()
	for _, want := range []string{"base " + shortRev(base), "working tree (HEAD " + shortRev(head), "cache only", "cache miss", "Use cached dependencies"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ToLower(text), "networked") || strings.Contains(text, "HEAD ("+shortRev(base)) || strings.Contains(text, "working tree (uncommitted changes)") {
		t.Fatalf("incorrect preparation or producer description:\n%s", text)
	}
}

func TestDownstreamDockerDiagnostics(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\necho \"$DOCKER_ERROR\" >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct{ message, want, unwanted string }{
		{"Cannot connect to the Docker daemon at unix:///var/run/docker.sock: permission denied", "Docker access denied", "start Docker"},
		{"Cannot connect to the Docker daemon", "start Docker", "docker pull"},
		{"No such image", "docker pull", "start Docker"},
	} {
		t.Setenv("DOCKER_ERROR", tc.message)
		_, err := checkDownstreamImages(t.Context(), "python", &downstreamConfig{Runtime: "3.12"}, "")
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), tc.unwanted) {
			t.Errorf("%q: expected %q without %q, got %v", tc.message, tc.want, tc.unwanted, err)
		}
	}
}

func TestDownstreamInitUsesDeclaredUpstreamNames(t *testing.T) {
	const cargo = `[dependencies]
json = { package = "example_json", version = "1" }
plain = "1"
[dev-dependencies]
helper = { package = "example-helper", version = "1" }
[build-dependencies]
builder = { version = "1" }
[target.'cfg(unix)'.dependencies]
unix_lib = { package = "example-unix", version = "1" }
[target.'cfg(windows)'.dev-dependencies]
win_test = "1"
[target.x86_64-unknown-linux-gnu.build-dependencies]
linux_build = { package = "example-build", version = "1" }
`
	const gemspec = `Gem::Specification.new do |spec|
  # spec.add_dependency "commented"
  spec.add_runtime_dependency("active") # spec.add_dependency "also-commented"
end
`
	for _, tc := range []struct {
		file, contents, ecosystem string
		declared, ambiguous       []string
	}{
		{"Cargo.toml", cargo, "rust",
			[]string{"example_json", "plain", "example-helper", "builder", "example-unix", "win_test", "example-build"},
			[]string{"json", "helper", "unix_lib", "linux_build"}},
		{"example.gemspec", gemspec, "ruby", []string{"active"}, []string{"commented", "also-commented"}},
	} {
		t.Run(tc.ecosystem, func(t *testing.T) {
			t.Chdir(releaseCheckout(t, tree{
				"package.json": regularFile([]byte(`{"private":true}`)),
				tc.file:        regularFile([]byte(tc.contents)),
			}))
			code, out, _ := cliOutput(t, append([]string{"init"}, tc.declared...)...)
			var report downstreamReport
			if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Ecosystem != tc.ecosystem || report.Verdict != "preview" {
				t.Errorf("expected %s from %v, got %d %s", tc.ecosystem, tc.declared, code, out)
			}
			for _, name := range tc.ambiguous {
				code, out, _ := cliOutput(t, "init", name)
				if code != 2 || !strings.Contains(out, "multiple ecosystems detected") {
					t.Errorf("expected ambiguity for %s, got %d %s", name, code, out)
				}
			}
		})
	}
}

func TestDownstreamInitRequiresExplicitEcosystemForConflictingDeclarations(t *testing.T) {
	root := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"dependencies":{"@example/measures":"1","url":"1"}}`)),
		"Gemfile":      regularFile([]byte("gem 'rack'\n")),
		"Cargo.toml":   regularFile([]byte("[target.'cfg(unix)'.dependencies]\nurl = '2'\n")),
	})
	t.Chdir(root)
	for _, packages := range [][]string{{"@example/measures", "rack"}, {"rack", "@example/measures"}, {"url"}} {
		code, out, _ := cliOutput(t, append([]string{"init", "--write"}, packages...)...)
		if code != 2 || !strings.Contains(out, "multiple ecosystems detected") || !strings.Contains(out, "--ecosystem") || fileExists(downstreamFile) {
			t.Fatalf("expected ambiguity for %v, got %d %s", packages, code, out)
		}
	}
	code, out, _ := cliOutput(t, "init", "url", "--ecosystem", "rust")
	var report downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Ecosystem != "rust" || report.Verdict != "preview" {
		t.Fatal(code, out)
	}
}

func TestDownstreamInitDetectsEcosystemAndPositionalPackages(t *testing.T) {
	t.Setenv("COMMITKIN_URL", "invalid")

	for _, tc := range []struct {
		name  string
		files tree
		args  []string
		want  string
		deps  []string
	}{
		{
			name:  "npm private app without name",
			files: tree{"package.json": regularFile([]byte(`{"private":true,"dependencies":{"@example/measures":"1.0.0"}}`))},
			args:  []string{"init", "@example/measures", "example-rates"},
			want:  "npm",
			deps:  []string{"@example/measures", "example-rates"},
		},
		{
			name:  "python requirements.txt",
			files: tree{"requirements.txt": regularFile([]byte("sample-cost==1.0.0\n"))},
			args:  []string{"init", "Sample_Cost"},
			want:  "python",
			deps:  []string{"sample-cost"},
		},
		{
			name:  "python pyproject without project name",
			files: tree{"pyproject.toml": regularFile([]byte("[tool.pytest.ini_options]\n"))},
			args:  []string{"init", "--package", "sample-cost"},
			want:  "python",
			deps:  []string{"sample-cost"},
		},
		{
			name:  "go module",
			files: tree{"go.mod": regularFile([]byte("module example.org/app\n\ngo 1.27\n"))},
			args:  []string{"init", "example.org/measures/v2"},
			want:  "go",
			deps:  []string{"example.org/measures/v2"},
		},
		{
			name:  "rust crate",
			files: tree{"Cargo.toml": regularFile([]byte("[package]\nname = \"app\"\nversion = \"0.1.0\"\n"))},
			args:  []string{"init", "example-measures"},
			want:  "rust",
			deps:  []string{"example-measures"},
		},
		{
			name:  "ruby app with Gemfile",
			files: tree{"Gemfile": regularFile([]byte("source 'https://rubygems.org'\ngem 'railtree'\n"))},
			args:  []string{"init", "railtree"},
			want:  "ruby",
			deps:  []string{"railtree"},
		},
		{
			name: "multi-ecosystem disambiguated by Gemfile dependency",
			files: tree{
				"package.json": regularFile([]byte(`{"private":true,"dependencies":{"vite":"6.0.0"}}`)),
				"Gemfile":      regularFile([]byte("source 'https://rubygems.org'\ngem 'railtree'\n")),
			},
			args: []string{"init", "railtree"},
			want: "ruby",
			deps: []string{"railtree"},
		},
		{
			name: "multi-ecosystem disambiguated by npm scope syntax",
			files: tree{
				"package.json": regularFile([]byte(`{"private":true}`)),
				"Gemfile":      regularFile([]byte("source 'https://rubygems.org'\n")),
			},
			args: []string{"init", "@example/measures"},
			want: "npm",
			deps: []string{"@example/measures"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := releaseCheckout(t, tc.files)
			t.Chdir(root)
			code, out, _ := cliOutput(t, tc.args...)
			var report downstreamReport
			if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Ecosystem != tc.want || report.Verdict != "preview" {
				t.Fatalf("expected ecosystem=%s preview, got code=%d out=%s", tc.want, code, out)
			}
			cfg, err := parseDownstream([]byte(report.Preview))
			if err != nil || cfg.Ecosystem != tc.want || len(cfg.Dependencies) != len(tc.deps) {
				t.Fatalf("unexpected preview: err=%v preview=%s", err, report.Preview)
			}
			for _, dep := range tc.deps {
				if cfg.Dependencies[dep] == "" {
					t.Errorf("missing dependency %q in preview:\n%s", dep, report.Preview)
				}
			}
		})
	}

	// Ambiguous multi-ecosystem repo asks for --ecosystem.
	ambiguous := releaseCheckout(t, tree{
		"package.json": regularFile([]byte(`{"private":true}`)),
		"Gemfile":      regularFile([]byte("source 'https://rubygems.org'\n")),
	})
	t.Chdir(ambiguous)
	code, out, _ := cliOutput(t, "init", "shared-name")
	if code != 2 || !strings.Contains(out, "multiple ecosystems detected (npm, ruby)") {
		t.Fatalf("expected ambiguous error, got code=%d out=%s", code, out)
	}

	// Repo with no root manifests asks for --ecosystem.
	empty := releaseCheckout(t, tree{"README.md": regularFile([]byte("hi\n"))})
	t.Chdir(empty)
	code, out, _ = cliOutput(t, "init", "railtree")
	if code != 2 || !strings.Contains(out, "could not detect ecosystem") {
		t.Fatalf("expected undetected error, got code=%d out=%s", code, out)
	}

	// Running init without a package inside a Ruby gem prints consumer-vs-producer guidance without "No tests ran."
	gemRepo := releaseCheckout(t, tree{"railtree.gemspec": regularFile([]byte("Gem::Specification.new { |s| s.name = 'railtree' }\n"))})
	t.Chdir(gemRepo)
	code, out, errOut := cliOutput(t, "init", "--human")
	if code != 2 || strings.Contains(out, "No tests ran.") || !strings.Contains(errOut, "downstream consumer app") {
		t.Fatalf("expected consumer-vs-producer hint without 'No tests ran.', got code=%d out=%q err=%q", code, out, errOut)
	}
	hint := errOut
	for _, step := range []string{"commitkin init railtree", "review", "commitkin init railtree --write", "commitkin check <app>"} {
		var found bool
		_, hint, found = strings.Cut(hint, step)
		if !found {
			t.Fatalf("expected %q in order in the initialization hint: %s", step, errOut)
		}
	}

	// Write + verify without --ecosystem infers ecosystem from .commitkin.yml, and refuses to overwrite existing file.
	rubyApp := releaseCheckout(t, tree{"Gemfile": regularFile([]byte("source 'https://rubygems.org'\ngem 'railtree'\n"))})
	t.Chdir(rubyApp)
	code, out, _ = cliOutput(t, "init", "railtree", "--write", "--human")
	if code != 0 || strings.Contains(out, "No tests ran.") || !fileExists(downstreamFile) {
		t.Fatalf("expected clean human write without 'No tests ran.', got code=%d out=%q", code, out)
	}
	code, out, _ = cliOutput(t, "init", "railtree")
	if code != 2 || !strings.Contains(out, "already exists") {
		t.Fatalf("expected existing file refusal, got code=%d out=%s", code, out)
	}
	code, out, _ = cliOutput(t, "verify", "--package", "railtree")
	var verifyReport downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &verifyReport) != nil || verifyReport.Ecosystem != "ruby" || !strings.Contains(verifyReport.Error, "--allow-setup") {
		t.Fatalf("expected verify to infer ruby from .commitkin.yml, got code=%d out=%s", code, out)
	}
}

func TestDownstreamExcludesAgentCachesAndCredentials(t *testing.T) {
	t.Setenv("COMMITKIN_URL", "invalid")
	files := tree{
		"Gemfile":                          regularFile([]byte("source 'https://rubygems.org'\ngem 'railtree'\n")),
		".env.example":                     regularFile([]byte("PORT=3000\n")),
		".github/workflows/ci.yml":         regularFile([]byte("name: CI\n")),
		".agents/mcp_config.json":          regularFile([]byte(`{"mcpServers":{}}`)),
		".codex/config.toml":               regularFile([]byte("model = 'gpt-5'\n")),
		".claude/settings.json":            regularFile([]byte(`{}`)),
		".cursor/rules/style.mdc":          regularFile([]byte("rule\n")),
		".windsurf/rules/style.md":         regularFile([]byte("rule\n")),
		".gemini/settings.json":            regularFile([]byte(`{}`)),
		".kiro/steering/rules.md":          regularFile([]byte("rule\n")),
		".cline/rules.md":                  regularFile([]byte("rule\n")),
		".roo/rules.md":                    regularFile([]byte("rule\n")),
		"node_modules/pkg/index.js":        regularFile([]byte("module.exports = {}\n")),
		".venv/bin/python":                 regularFile([]byte("#!/bin/sh\n")),
		"__pycache__/app.pyc":              regularFile([]byte("pyc")),
		".pytest_cache/README.md":          regularFile([]byte("cache")),
		".env.development":                 regularFile([]byte("SECRET=dev\n")),
		".npmrc":                           regularFile([]byte("//registry.npmjs.org/:_authToken=secret\n")),
		".bundle/config":                   regularFile([]byte("---\nBUNDLE_PATH: vendor/bundle\n")),
		"config/dev.pem":                   regularFile([]byte("PRIVATE KEY\n")),
		"config/dev.key":                   regularFile([]byte("PRIVATE KEY\n")),
		".netrc":                           regularFile([]byte("machine github.com\n")),
		"sub/.agents/skills/test/SKILL.md": regularFile([]byte("skill\n")),
	}
	root := releaseCheckout(t, files)
	// Also place a symlink inside .agents to confirm it is skipped rather than failing validation.
	if err := os.Symlink("../Gemfile", filepath.Join(root, ".agents", "link.md")); err != nil {
		t.Fatal(err)
	}
	// Track every fixture even when the developer's global ignore file excludes it.
	mustGit(t, root, "add", "-f", "--", ".")
	mustGit(t, root, "commit", "-qm", "add agent symlink")
	sha := strings.TrimSpace(mustGit(t, root, "rev-parse", "HEAD"))

	local, err := localDownstream(t.Context(), root, "example/app")
	if err != nil {
		t.Fatalf("localDownstream failed on excluded files: %v", err)
	}
	committed, err := committedDownstream(t.Context(), root, sha)
	if err != nil {
		t.Fatalf("committedDownstream failed on excluded files: %v", err)
	}
	if len(committed.links) != 0 {
		t.Fatalf("expected agent symlink to be skipped, got links=%v", committed.links)
	}
	archiveMap := map[string]string{}
	for name, src := range files {
		archiveMap[name] = string(src.data)
	}
	archive := testTarGzArchive(t, "example/app", sha, archiveMap)
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(archive))}, nil
	})}
	pub, err := publicDownstream(t.Context(), client, "example/app", sha, false)
	if err != nil {
		t.Fatalf("publicDownstream failed on excluded files: %v", err)
	}

	wantIncluded := []string{"Gemfile", ".env.example", ".github/workflows/ci.yml"}
	for label, snap := range map[string]tree{"local": local.files, "committed": committed.files, "public": pub.files} {
		if len(snap) != len(wantIncluded) {
			t.Fatalf("%s snapshot expected %d files, got %d: %v", label, len(wantIncluded), len(snap), slices.Sorted(maps.Keys(snap)))
		}
		for _, want := range wantIncluded {
			if _, ok := snap[want]; !ok {
				t.Errorf("%s snapshot missing %q", label, want)
			}
		}
	}
	if local.Digest != committed.Digest || local.Digest != pub.Digest {
		t.Fatalf("digest mismatch across snapshot readers: local=%s committed=%s public=%s", local.Digest, committed.Digest, pub.Digest)
	}

	// commitkin init works cleanly in this checkout without --ecosystem.
	t.Chdir(root)
	code, out, _ := cliOutput(t, "init", "railtree")
	var report downstreamReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Ecosystem != "ruby" || report.Verdict != "preview" {
		t.Fatalf("expected init preview to succeed, got code=%d out=%s", code, out)
	}

	// Security invariants: safeSource rejects all excluded paths, traversal is never skipped,
	// symlinks into excluded paths fail, and .git / probe files remain hard errors.
	for _, blocked := range []string{
		".agents/mcp_config.json", ".codex/config.toml", ".claude/settings.json", ".cursor/rules/a.mdc",
		".env.local", ".npmrc", ".bundle/config", "certs/dev.pem", "certs/dev.key", "node_modules/a/b.js",
	} {
		if safeSource(blocked) {
			t.Errorf("safeSource(%q) should be false", blocked)
		}
	}
	if excludedSource("../.agents/mcp_config.json") || excludedSource(".git/config") || excludedSource("commitkin_probe.rb") {
		t.Fatal("excludedSource must not skip traversal, .git, or probe files")
	}

	// Symlink outside .agents pointing into .agents must still fail.
	leakRepo := releaseCheckout(t, tree{"Gemfile": regularFile([]byte("source 'https://rubygems.org'\n"))})
	if err := os.Symlink(".agents/mcp_config.json", filepath.Join(leakRepo, "leak.json")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, leakRepo, "add", "-f", "--", "leak.json")
	if _, err := localDownstream(t.Context(), leakRepo, ""); err == nil || !strings.Contains(err.Error(), "unsupported source link") {
		t.Fatalf("expected symlink targeting .agents to be rejected, got %v", err)
	}

	// Malicious .git/config inside public tarball must still fail.
	badArchive := testTarGzArchive(t, "example/app", sha, map[string]string{
		"Gemfile":     "source 'https://rubygems.org'\n",
		".git/config": "[core]\n",
	})
	badClient := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(badArchive))}, nil
	})}
	if _, err := publicDownstream(t.Context(), badClient, "example/app", sha, false); err == nil {
		t.Fatal("expected .git/config in archive to be rejected")
	}
}

func TestDownstreamInitCrossEcosystemInference(t *testing.T) {
	t.Run("ruby rails CI with postgres 18 and ruby-version", func(t *testing.T) {
		files := tree{
			"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'rails', '~> 8.1'\ngem 'pg'\ngem 'example-gem'\n")),
			".ruby-version":         regularFile([]byte("ruby-4.0.10\n")),
			"bin/rails":             regularFile([]byte("#!/usr/bin/env ruby\n")),
			"config/application.rb": regularFile([]byte("module SampleApp; end\n")),
			"config/database.yml":   regularFile([]byte("default: &default\n  adapter: postgresql\ntest:\n  <<: *default\n  database: sample_test\n")),
			"db/schema.rb":          regularFile([]byte("ActiveRecord::Schema.define {}\n")),
			"test/models/a_test.rb": regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
			"test/system/b_test.rb": regularFile([]byte("class BTest < ApplicationSystemTestCase; end\n")),
			".github/workflows/ci.yml": regularFile([]byte(`name: CI
jobs:
  system_test:
    runs-on: ubuntu-latest
    steps:
      - uses: ruby/setup-ruby@v1
        with:
          bundler-cache: true
      - run: bin/rails test:system
  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:18
    steps:
      - name: Install packages
        run: |
          apt_options=(-o Acquire::Retries=1)
          sudo apt-get "${apt_options[@]}" update --error-on=any
          sudo apt-get "${apt_options[@]}" install --no-install-recommends -y libpq-dev libvips
      - uses: ruby/setup-ruby@v1
        with:
          bundler-cache: true
      - run: bin/rails db:test:prepare test
`)),
		}
		cfg, source, err := downstreamProposal("ruby", files, []string{"example-gem"}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if source != "ci" || cfg.Runtime != "4.0.10" || !slices.Equal(cfg.Services, []string{"postgres:18"}) ||
			!slices.Equal(cfg.AptPackages, []string{"libpq-dev", "libvips"}) ||
			!slices.Equal(cfg.Setup, []string{"bundle install"}) || cfg.Dependencies["example-gem"] != "bin/rails db:test:prepare test" {
			t.Fatalf("unexpected rails CI proposal: source=%q cfg=%+v", source, cfg)
		}
		rendered, err := yaml.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseDownstream(rendered); err != nil {
			t.Fatalf("generated config must validate cleanly: %v\n%s", err, rendered)
		}
	})

	t.Run("ruby rails split CI db prepare and test steps", func(t *testing.T) {
		files := tree{
			"Gemfile":                  regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
			"Gemfile.lock":             regularFile([]byte("GEM\n  specs:\n    rails (8.1.0)\n\nRUBY VERSION\n   ruby 3.4.5p0\n")),
			"bin/rails":                regularFile([]byte("#!/usr/bin/env ruby\n")),
			"config/application.rb":    regularFile([]byte("module SampleApp; end\n")),
			"test/models/item_test.rb": regularFile([]byte("class ItemTest < ActiveSupport::TestCase; end\n")),
			".github/workflows/ci.yml": regularFile([]byte(`name: CI
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: bundle install
      - run: bin/rails db:test:prepare
      - run: bin/rails test test/models
`)),
		}
		cfg, source, err := downstreamProposal("ruby", files, []string{"example-gem"}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if source != "ci" || cfg.Runtime != "3.4.5" || cfg.Dependencies["example-gem"] != "bin/rails db:test:prepare test test/models" {
			t.Fatalf("unexpected split-step proposal: source=%q cfg=%+v", source, cfg)
		}
	})

	t.Run("ruby rails without CI infers postgres service and prepare", func(t *testing.T) {
		files := tree{
			"Gemfile":                regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'pg'\ngem 'example-gem'\n")),
			".ruby-version":          regularFile([]byte("3.4.2\n")),
			"bin/rails":              regularFile([]byte("#!/usr/bin/env ruby\n")),
			"config/application.rb":  regularFile([]byte("module SampleApp; end\n")),
			"config/database.yml":    regularFile([]byte("test:\n  primary:\n    adapter: postgresql\n    host: <%= ENV['PGHOST'] %>\n")),
			"db/schema.rb":           regularFile([]byte("ActiveRecord::Schema.define {}\n")),
			"test/lib/check_test.rb": regularFile([]byte("class CheckTest < Minitest::Test; end\n")),
		}
		cfg, source, err := downstreamProposal("ruby", files, []string{"example-gem"}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if source != "fallback" || cfg.Runtime != "3.4.2" || !slices.Equal(cfg.Services, []string{"postgres:18"}) ||
			cfg.Dependencies["example-gem"] != "bin/rails db:test:prepare test" {
			t.Fatalf("unexpected no-CI rails proposal: source=%q cfg=%+v", source, cfg)
		}
	})

	t.Run("ruby non-rails nested minitest uses recursive glob", func(t *testing.T) {
		files := tree{
			"Gemfile":                    regularFile([]byte("source 'https://rubygems.org'\ngem 'example-gem'\n")),
			"lib/app.rb":                 regularFile([]byte("module App; end\n")),
			"test/unit/billing_test.rb":  regularFile([]byte("class BillingTest < Minitest::Test; end\n")),
			"test/models/ledger_test.rb": regularFile([]byte("class LedgerTest < Minitest::Test; end\n")),
		}
		cfg, _, err := downstreamProposal("ruby", files, []string{"example-gem"}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Dependencies["example-gem"] != "bundle exec ruby -Ilib:test test/**/*_test.rb" {
			t.Fatalf("unexpected nested ruby test command: %+v", cfg)
		}
	})

	t.Run("ruby rspec, postgres 14-18, redis/valkey, and structure.sql are supported", func(t *testing.T) {
		rspecFiles := tree{
			"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'example-gem'\n")),
			"spec/models/a_spec.rb": regularFile([]byte("RSpec.describe 'a' do; end\n")),
		}
		cfg, _, err := downstreamProposal("ruby", rspecFiles, []string{"example-gem"}, nil)
		if err != nil || cfg.Dependencies["example-gem"] != "bundle exec rspec" {
			t.Fatalf("expected rspec proposal, got err=%v cfg=%+v", err, cfg)
		}

		structFiles := tree{
			"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
			"config/application.rb": regularFile([]byte("module App; end\n")),
			"config/database.yml":   regularFile([]byte("test:\n  adapter: postgresql\n")),
			"db/structure.sql":      regularFile([]byte("CREATE TABLE items (id int);\n")),
			"test/a_test.rb":        regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
		}
		cfg, _, err = downstreamProposal("ruby", structFiles, []string{"example-gem"}, nil)
		if err != nil || !slices.Equal(cfg.Services, []string{"postgres:18"}) || !slices.Equal(cfg.AptPackages, []string{"postgresql-client"}) {
			t.Fatalf("expected structure.sql to add postgresql-client, got err=%v cfg=%+v", err, cfg)
		}

		ciServicesFiles := tree{
			"Gemfile":        regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
			"test/a_test.rb": regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
			".github/workflows/ci.yml": regularFile([]byte(`jobs:
  test:
    services:
      postgres:
        image: postgres:16-alpine
      redis:
        image: redis:7-alpine
    steps:
      - run: bundle exec rspec
`)),
		}
		cfg, source, err := downstreamProposal("ruby", ciServicesFiles, []string{"example-gem"}, nil)
		if err != nil || source != "ci" || !slices.Equal(cfg.Services, []string{"postgres:16", "redis:7"}) || cfg.Dependencies["example-gem"] != "bundle exec rspec" {
			t.Fatalf("expected postgres:16 + redis:7 + rspec from CI, got err=%v source=%q cfg=%+v", err, source, cfg)
		}
		const workflow = ".github/workflows/ci.yml"
		ciServicesFiles[workflow] = regularFile([]byte(strings.ReplaceAll(string(ciServicesFiles[workflow].data), "redis:7-alpine", "valkey/valkey:8")))
		cfg, _, err = downstreamProposal("ruby", ciServicesFiles, []string{"example-gem"}, nil)
		if err != nil || !slices.Equal(cfg.Services, []string{"postgres:16", "valkey:8"}) {
			t.Fatalf("expected Valkey under the redis alias, got err=%v cfg=%+v", err, cfg)
		}
	})

	t.Run("ruby unsupported suites and databases fail clearly", func(t *testing.T) {
		cases := []struct {
			name    string
			files   tree
			wantErr string
		}{
			{
				name: "system tests only",
				files: tree{
					"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
					"test/system/a_test.rb": regularFile([]byte("class ATest < ApplicationSystemTestCase; end\n")),
				},
				wantErr: "system tests",
			},
			{
				name: "system specs only",
				files: tree{
					"Gemfile":                     regularFile([]byte("gem 'rails'\ngem 'example-gem'\n")),
					"spec/system/invoice_spec.rb": regularFile(nil),
				},
				wantErr: "system tests",
			},
			{
				name: "mysql adapter",
				files: tree{
					"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
					"config/application.rb": regularFile([]byte("module App; end\n")),
					"config/database.yml":   regularFile([]byte("test:\n  adapter: trilogy\n")),
					"test/a_test.rb":        regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
				},
				wantErr: "trilogy",
			},
			{
				name: "unsupported CI service mysql",
				files: tree{
					"Gemfile":        regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
					"test/a_test.rb": regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
					".github/workflows/ci.yml": regularFile([]byte(`jobs:
  test:
    services:
      mysql:
        image: mysql:8
    steps:
      - run: bin/rails test
`)),
				},
				wantErr: "mysql:8",
			},
			{
				name: "unsupported CI postgres version 13",
				files: tree{
					"Gemfile":        regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem'\n")),
					"test/a_test.rb": regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
					".github/workflows/ci.yml": regularFile([]byte(`jobs:
  test:
    services:
      postgres:
        image: postgres:13
    steps:
      - run: bin/rails test
`)),
				},
				wantErr: "postgres:13",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := downstreamProposal("ruby", tc.files, []string{"example-gem"}, nil)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
			})
		}
	})

	t.Run("npm runtime, nested node tests, and unsupported tooling", func(t *testing.T) {
		files := tree{
			"package.json":             regularFile([]byte(`{"name":"app","scripts":{"test":"node --test test/**/*.test.mjs"}}`)),
			"package-lock.json":        regularFile([]byte(`{"lockfileVersion":3}`)),
			".nvmrc":                   regularFile([]byte("v22.14.0\n")),
			"test/unit/calc.test.mjs":  regularFile([]byte("import test from 'node:test';\n")),
			"test/other/rate.test.mjs": regularFile([]byte("import test from 'node:test';\n")),
		}
		cfg, _, err := downstreamProposal("npm", files, []string{"@example/pkg"}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Runtime != "22.14.0" || cfg.Dependencies["@example/pkg"] != "npm test" {
			t.Fatalf("unexpected npm proposal: %+v", cfg)
		}

		// Without scripts.test, discovers nested test/**/*.test.js glob.
		noScript := tree{
			"package.json":           regularFile([]byte(`{"name":"app"}`)),
			"package-lock.json":      regularFile([]byte(`{"lockfileVersion":3}`)),
			"test/sub/alpha.test.js": regularFile([]byte("")),
			"test/sub/beta.test.js":  regularFile([]byte("")),
		}
		cfg, _, err = downstreamProposal("npm", noScript, []string{"@example/pkg"}, nil)
		if err != nil || cfg.Dependencies["@example/pkg"] != "node --test test/**/*.test.js" {
			t.Fatalf("expected nested node --test glob, got err=%v cfg=%+v", err, cfg)
		}

		// Rejects vitest, workspaces, and non-npm lockfiles.
		for _, tc := range []struct {
			files   tree
			wantErr string
		}{
			{tree{"package.json": regularFile([]byte(`{"scripts":{"test":"vitest run"}}`)), "package-lock.json": regularFile([]byte(`{}`))}, "vitest"},
			{tree{"package.json": regularFile([]byte(`{"workspaces":["packages/*"]}`)), "package-lock.json": regularFile([]byte(`{}`))}, "workspaces"},
			{tree{"package.json": regularFile([]byte(`{"name":"app"}`)), "yarn.lock": regularFile([]byte(""))}, "yarn.lock"},
		} {
			if _, _, err := downstreamProposal("npm", tc.files, []string{"@example/pkg"}, nil); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		}
	})

	t.Run("python runtime, extras, requirements, and CI postgres", func(t *testing.T) {
		files := tree{
			"pyproject.toml":  regularFile([]byte("[project]\nname = \"app\"\n[project.optional-dependencies]\ndev = [\"pytest\"]\n")),
			".python-version": regularFile([]byte("3.13.2\n")),
		}
		cfg, _, err := downstreamProposal("python", files, []string{"example-lib"}, nil)
		if err != nil || cfg.Runtime != "3.13" || !slices.Equal(cfg.Setup, []string{`pip install -e ".[dev]"`}) {
			t.Fatalf("unexpected python pyproject proposal: err=%v cfg=%+v", err, cfg)
		}

		reqFiles := tree{
			"requirements.txt":      regularFile([]byte("example-lib==1.0.0\n")),
			"requirements-test.txt": regularFile([]byte("pytest\n")),
			".github/workflows/ci.yml": regularFile([]byte(`jobs:
  test:
    services:
      postgres:
        image: postgres:18
    steps:
      - uses: actions/setup-python@v5
        with:
          python-version: "3.13"
      - run: pip install -r requirements.txt
      - run: pytest tests
`)),
		}
		cfg, source, err := downstreamProposal("python", reqFiles, []string{"example-lib"}, nil)
		if err != nil || source != "ci" || cfg.Runtime != "3.13" || !slices.Equal(cfg.Services, []string{"postgres:18"}) || cfg.Dependencies["example-lib"] != "pytest tests" {
			t.Fatalf("unexpected python CI proposal: err=%v source=%q cfg=%+v", err, source, cfg)
		}
	})

	t.Run("go runtime and workspace/vendor/replace rejections", func(t *testing.T) {
		files := tree{
			"go.mod": regularFile([]byte("module example.com/app\n\ngo 1.24.3\n\ntoolchain go1.24.5\n")),
		}
		cfg, _, err := downstreamProposal("go", files, []string{"example.com/lib"}, nil)
		if err != nil || cfg.Runtime != "1.24.5" {
			t.Fatalf("expected go toolchain 1.24.5, got err=%v cfg=%+v", err, cfg)
		}
		for _, tc := range []struct {
			files   tree
			wantErr string
		}{
			{tree{"go.mod": regularFile([]byte("module example.com/app\n")), "go.work": regularFile([]byte("go 1.24\n"))}, "go.work"},
			{tree{"go.mod": regularFile([]byte("module example.com/app\n")), "vendor/modules.txt": regularFile([]byte(""))}, "vendor/"},
			{tree{"go.mod": regularFile([]byte("module example.com/app\nreplace example.com/lib => ../lib\n"))}, "replace"},
		} {
			if _, _, err := downstreamProposal("go", tc.files, []string{"example.com/lib"}, nil); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected go error containing %q, got %v", tc.wantErr, err)
			}
		}
	})

	t.Run("rust runtime and workspace/nightly rejections", func(t *testing.T) {
		files := tree{
			"Cargo.toml":          regularFile([]byte("[package]\nname = \"app\"\nversion = \"0.1.0\"\n")),
			"rust-toolchain.toml": regularFile([]byte("[toolchain]\nchannel = \"1.88.0\"\n")),
		}
		cfg, _, err := downstreamProposal("rust", files, []string{"example-crate"}, nil)
		if err != nil || cfg.Runtime != "1.88.0" {
			t.Fatalf("expected rust 1.88.0, got err=%v cfg=%+v", err, cfg)
		}
		for _, tc := range []struct {
			files   tree
			wantErr string
		}{
			{tree{"Cargo.toml": regularFile([]byte("[workspace]\nmembers = [\"a\"]\n"))}, "Cargo workspaces"},
			{tree{"Cargo.toml": regularFile([]byte("[package]\nname = \"app\"\n")), "rust-toolchain.toml": regularFile([]byte("[toolchain]\nchannel = \"nightly\"\n"))}, "nightly"},
		} {
			if _, _, err := downstreamProposal("rust", tc.files, []string{"example-crate"}, nil); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected rust error containing %q, got %v", tc.wantErr, err)
			}
		}
	})

	t.Run("ruby rails commandArgs grammar", func(t *testing.T) {
		for _, okCmd := range []string{
			"bin/rails test",
			"bin/rails db:test:prepare test",
			"bin/rails db:prepare test test/models",
			"bundle exec rails db:test:prepare test test/lib/check_test.rb",
			"bundle exec ruby -Ilib:test test/**/*_test.rb",
		} {
			if _, err := commandArgs("ruby", okCmd, false); err != nil {
				t.Errorf("expected %q to be valid, got %v", okCmd, err)
			}
		}
		for _, badCmd := range []string{
			"bin/rails test:system",
			"bin/rails test:all",
			"bin/rails db:test:prepare",
			"bin/rails test --seed 123",
			"bin/rails test ../outside_test.rb",
			"bin/rails test /etc/passwd",
		} {
			if _, err := commandArgs("ruby", badCmd, false); err == nil {
				t.Errorf("expected %q to be rejected", badCmd)
			}
		}
	})

	t.Run("apt_packages validation and ruby-vips fallback", func(t *testing.T) {
		validYAML := "version: 1\necosystem: ruby\napt_packages:\n  - libpq-dev\n  - libvips\nsetup:\n  - bundle install\ndependencies:\n  example-gem: bin/rails db:test:prepare test\n"
		if cfg, err := parseDownstream([]byte(validYAML)); err != nil || !slices.Equal(cfg.AptPackages, []string{"libpq-dev", "libvips"}) {
			t.Fatalf("expected valid apt_packages, got err=%v cfg=%+v", err, cfg)
		}
		for _, badPkg := range []string{"-y", "libvips;id", "UPPER", "libvips\n  - libvips"} {
			badYAML := "version: 1\necosystem: ruby\napt_packages:\n  - " + badPkg + "\nsetup:\n  - bundle install\ndependencies:\n  example-gem: bin/rails test\n"
			if _, err := parseDownstream([]byte(badYAML)); err == nil {
				t.Errorf("expected invalid apt_packages %q to be rejected", badPkg)
			}
		}
		vipsFiles := tree{
			"Gemfile":               regularFile([]byte("source 'https://rubygems.org'\ngem 'rails'\ngem 'ruby-vips', require: false\ngem 'example-gem'\n")),
			"bin/rails":             regularFile([]byte("#!/usr/bin/env ruby\n")),
			"config/application.rb": regularFile([]byte("module SampleApp; end\n")),
			"test/a_test.rb":        regularFile([]byte("class ATest < ActiveSupport::TestCase; end\n")),
		}
		cfg, _, err := downstreamProposal("ruby", vipsFiles, []string{"example-gem"}, nil)
		if err != nil || !slices.Equal(cfg.AptPackages, []string{"libvips"}) {
			t.Fatalf("expected ruby-vips fallback to include libvips, got err=%v cfg=%+v", err, cfg)
		}
	})
}
