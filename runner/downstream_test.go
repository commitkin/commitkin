package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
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
	discover := []string{"discover", "--ecosystem", "python", "--consumer-dir", ".", "--package", "Sample.Cost"}
	if code, out, _ = cliOutput(t, discover...); code != 0 || !strings.Contains(out, checksum(data)) {
		t.Fatal(code, out)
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
	if code, out, _ = cliOutput(t, append(discover, "--registry", "absent")...); code != 2 || !strings.Contains(out, "manifest") || !strings.Contains(out, "invalid .commitkin.yml") {
		t.Fatal(out)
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
			args := []string{"init", "--consumer-dir", root, "--ecosystem", tc.eco, "--package", tc.name, "--package", tc.other}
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
			local := []string{"discover", "--consumer-dir", root, "--package", tc.other, "--ecosystem", tc.eco, "--expect-config", digest}
			if code, out, _ := cliOutput(t, local...); code != 0 || !strings.Contains(out, digest) {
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
		args := []string{"--package", name, "--consumer-dir", root, "--consumer", "example/invoices", "--registry", path, "--ecosystem", eco}
		code, out, _ := cliOutput(t, append([]string{"discover"}, args...)...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Targets[0].Recipe == nil || report.Targets[0].Source != "registry" || report.Targets[0].Gap == "" || report.Execution != nil {
			t.Fatalf("%s: %d %s", eco, code, out)
		}
		code, out, _ = cliOutput(t, append([]string{"init"}, args...)...)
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
			code, out, _ = cliOutput(t, "init", "--ecosystem", "python", "--consumer-dir", root, "--consumer", "example/invoices", "--registry", stale, "--package", "other-math", "--package", name)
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
		case "/search/repositories":
			body = `{"items":[{"full_name":"example/invoices"},{"full_name":"example/gap"}]}`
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
	err := r.run(t.Context(), client, downstreamOptions{command: "discover", eco: "python", packages: []string{"sample-cost"}})
	if err != nil || r.Verdict != "gaps" || r.Execution != nil || len(r.Targets) != 2 || r.Targets[0].Revision != sha || r.Targets[0].Gap != "" || r.Targets[1].Gap == "" || len(requests) != 5 {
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
		{"check", "--consumer", "example/invoices", "--verbose"},
		{"check", "--discover-gaps"},
		{"discover", "--module", "example.org/cost"},
		{"discover", "--analyze-stdin"},
	} {
		if anonymousDownstream(args) {
			t.Fatal("changed legacy route", args)
		}
	}
	if !anonymousDownstream([]string{"check", "--public", "--consumer", "example/invoices"}) {
		t.Fatal("missing anonymous route")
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
	code, out, _ := cliOutput(t, "init", "--ecosystem", "python", "--consumer-dir", pyRoot, "--package", "Sample_Cost")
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
	code, out, _ = cliOutput(t, "init", "--ecosystem", "python", "--consumer-dir", oldRoot, "--package", "sample-cost")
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
	code, out, _ = cliOutput(t, "init", "--ecosystem", "npm", "--consumer-dir", npmRoot, "--package", "@example/measures")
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
	code, out, _ = cliOutput(t, "check", "--ecosystem", "npm", "--consumer", "example/invoices", "--consumer-dir", npmRoot)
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
	for _, args := range [][]string{
		{"init", "--package", "sample-cost"},
		{"discover", "--package", "sample-cost", "--consumer", "example/invoices"},
		{"verify", "--package", "sample-cost"},
		{"check", "--public", "--consumer", "example/invoices"},
	} {
		code, out, _ := cliOutput(t, args...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || !strings.Contains(report.Error, "supply --ecosystem") || report.Ecosystem != "" {
			t.Fatalf("%v: expected missing-ecosystem error, got code=%d out=%s", args, code, out)
		}
	}
}
