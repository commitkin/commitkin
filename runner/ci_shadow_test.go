package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestShadowWorkflowMultiJobServicesAndStripping(t *testing.T) {
	sourceYAML := `name: CI
on:
  push:
    branches: [main]
  pull_request:

permissions:
  contents: write
  packages: write

env:
  GO_FLAGS: -race
  CODECOV_TOKEN: ${{ secrets.CODECOV_TOKEN }}

jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: golangci/golangci-lint-action@v6

  test:
    name: Integration tests
    runs-on: ubuntu-24.04
    if: github.event_name == 'pull_request'
    strategy:
      fail-fast: false
      matrix:
        go-version: ["1.23", "1.24"]
        include:
          - go-version: "1.24"
            extra: "1"
    services:
      postgres:
        image: postgres:16
        env:
          POSTGRES_PASSWORD: test
        ports:
          - 5432:5432
      redis:
        image: redis:7
        ports:
          - 6379:6379
    env:
      DATABASE_URL: postgres://postgres:test@localhost:5432/app
      SENTRY_AUTH_TOKEN: ${{ secrets.SENTRY_AUTH_TOKEN }}
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
          token: ${{ secrets.PRIVATE_PAT }}
      - uses: actions/setup-go@v5
        with:
          go-version: ${{ matrix.go-version }}
      - name: Build binary
        run: go build ./...
      - name: Run unit and integration tests
        run: go test -race ./...
      - name: Upload coverage
        uses: codecov/codecov-action@v4
        with:
          token: ${{ secrets.CODECOV_TOKEN }}
      - name: Upload logs
        uses: actions/upload-artifact@v4
        with:
          name: logs
          path: logs/
      - name: Notify Slack
        run: curl -X POST "$SLACK_WEBHOOK"
        env:
          SLACK_WEBHOOK: ${{ secrets.SLACK_WEBHOOK }}

  deploy:
    needs: test
    runs-on: ubuntu-latest
    environment: production
    steps:
      - uses: actions/checkout@v4
      - run: flyctl deploy

  release:
    needs: test
    runs-on: ubuntu-latest
    steps:
      - uses: goreleaser/goreleaser-action@v6

  docker-push:
    runs-on: ubuntu-latest
    steps:
      - uses: docker/build-push-action@v6
        with:
          push: true

  pages:
    runs-on: ubuntu-latest
    permissions:
      pages: write
    steps:
      - uses: actions/deploy-pages@v4

  reusable_publish:
    uses: org/shared/.github/workflows/publish.yml@main
`
	res, err := generateShadowWorkflowFromBytes([]byte(sourceYAML), ".github/workflows/ci.yml", "go", "github.com/spf13/cobra", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("generateShadowWorkflowFromBytes: %v", err)
	}

	// Safety check: no secrets.* reference may survive in generated YAML.
	if strings.Contains(res.YAML, "secrets.") {
		t.Fatalf("generated shadow workflow leaked secrets reference:\n%s", res.YAML)
	}

	// Parse generated YAML back to verify structure thoroughly.
	var out struct {
		Name string `yaml:"name"`
		On   struct {
			WorkflowDispatch struct {
				Inputs map[string]struct {
					Required bool   `yaml:"required"`
					Type     string `yaml:"type"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Env         map[string]string `yaml:"env"`
		Jobs        map[string]struct {
			Name     string            `yaml:"name"`
			RunsOn   string            `yaml:"runs-on"`
			If       string            `yaml:"if"`
			Env      map[string]string `yaml:"env"`
			Services map[string]any    `yaml:"services"`
			Strategy map[string]any    `yaml:"strategy"`
			Steps    []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(res.YAML), &out); err != nil {
		t.Fatalf("parse generated shadow YAML: %v\n%s", err, res.YAML)
	}

	// Verify workflow_dispatch inputs.
	for _, input := range []string{"upstream_repo", "upstream_base_ref", "upstream_head_ref"} {
		spec, ok := out.On.WorkflowDispatch.Inputs[input]
		if !ok || !spec.Required || spec.Type != "string" {
			t.Fatalf("missing or invalid workflow_dispatch input %q: %+v", input, spec)
		}
	}

	// Verify least-privilege permissions.
	if len(out.Permissions) != 1 || out.Permissions["contents"] != "read" {
		t.Fatalf("expected permissions {contents: read}, got %#v", out.Permissions)
	}

	// Verify safe top-level env kept and secret stripped.
	if out.Env["GO_FLAGS"] != "-race" {
		t.Fatalf("expected GO_FLAGS preserved, got %#v", out.Env)
	}
	if _, leaked := out.Env["CODECOV_TOKEN"]; leaked {
		t.Fatalf("CODECOV_TOKEN should have been stripped")
	}

	// Verify stripped jobs.
	if len(out.Jobs) != 2 {
		t.Fatalf("expected exactly 2 jobs (test_base, test_candidate), got %d: %v", len(out.Jobs), res.YAML)
	}
	strippedNames := map[string]bool{}
	for _, sj := range res.StrippedJobs {
		strippedNames[sj.Name] = true
	}
	for _, wantStripped := range []string{"lint", "deploy", "release", "docker-push", "pages", "reusable_publish"} {
		if !strippedNames[wantStripped] {
			t.Errorf("expected job %q in StrippedJobs, got %+v", wantStripped, res.StrippedJobs)
		}
	}

	// Verify both base and candidate jobs preserve runner, services, matrix, build, and inject override right before test.
	for side, wantRef := range map[string]string{
		"test_base":      "${{ inputs.upstream_base_ref }}",
		"test_candidate": "${{ inputs.upstream_head_ref }}",
	} {
		job, ok := out.Jobs[side]
		if !ok {
			t.Fatalf("missing job %s", side)
		}
		if job.RunsOn != "ubuntu-24.04" {
			t.Errorf("%s runs-on = %q, want ubuntu-24.04", side, job.RunsOn)
		}
		if job.If != "" {
			t.Errorf("%s should have cleared event-blocking if condition, got %q", side, job.If)
		}
		if job.Services["postgres"] == nil || job.Services["redis"] == nil {
			t.Errorf("%s missing services postgres/redis: %#v", side, job.Services)
		}
		if job.Strategy["matrix"] == nil {
			t.Errorf("%s missing strategy.matrix: %#v", side, job.Strategy)
		}
		if job.Env["DATABASE_URL"] == "" || job.Env["SENTRY_AUTH_TOKEN"] != "" {
			t.Errorf("%s unexpected env: %#v", side, job.Env)
		}
		// Expect 5 steps: checkout, setup-go, build, Commitkin override, go test.
		if len(job.Steps) != 5 {
			t.Fatalf("%s expected 5 steps, got %d: %+v", side, len(job.Steps), job.Steps)
		}
		if job.Steps[0].With["token"] != "" || job.Steps[0].With["fetch-depth"] != "0" {
			t.Errorf("%s checkout step not properly sanitized: %+v", side, job.Steps[0])
		}
		if job.Steps[2].Run != "go build ./..." {
			t.Errorf("%s build step missing: %+v", side, job.Steps[2])
		}
		ov := job.Steps[3]
		if ov.Uses != defaultShadowActionRef || ov.With["ecosystem"] != "go" || ov.With["package"] != "github.com/spf13/cobra" ||
			ov.With["repo"] != "${{ inputs.upstream_repo }}" || ov.With["ref"] != wantRef || ov.With["verify-load"] != "true" {
			t.Errorf("%s unexpected override step: %+v", side, ov)
		}
		if job.Steps[4].Run != "go test -race ./..." {
			t.Errorf("%s test step should immediately follow override step, got %+v", side, job.Steps[4])
		}
	}
}

func TestShadowWorkflowAllFiveEcosystems(t *testing.T) {
	cases := []struct {
		ecosystem   string
		pkg         string
		workflow    string
		wantWorkdir string
		wantTestCmd string
	}{
		{
			ecosystem: "npm",
			pkg:       "zod",
			workflow: `name: Web CI
on: [push]
jobs:
  unit:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
      - run: npm ci
        working-directory: packages/web
      - name: Run Vitest
        working-directory: packages/web
        run: npm run test:unit
`,
			wantWorkdir: "packages/web",
			wantTestCmd: "npm run test:unit",
		},
		{
			ecosystem: "python",
			pkg:       "pydantic",
			workflow: `name: Py CI
on: [push]
jobs:
  pytest:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: astral-sh/setup-uv@v5
      - run: uv sync --frozen
      - run: uv run pytest tests/
`,
			wantTestCmd: "uv run pytest tests/",
		},
		{
			ecosystem: "go",
			pkg:       "github.com/go-chi/chi/v5",
			workflow: `name: Go CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: go test ./...
`,
			wantTestCmd: "go test ./...",
		},
		{
			ecosystem: "rust",
			pkg:       "serde_json",
			workflow: `name: Rust CI
on: [push]
jobs:
  test:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v4
      - uses: dtolnay/rust-toolchain@stable
      - run: cargo nextest run --all-features
`,
			wantTestCmd: "cargo nextest run --all-features",
		},
		{
			ecosystem: "ruby",
			pkg:       "rack",
			workflow: `name: Rails CI
on: [push]
jobs:
  specs:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: ruby/setup-ruby@v1
        with:
          bundler-cache: true
      - run: bin/rails db:prepare
      - run: bundle exec rspec spec/
`,
			wantTestCmd: "bundle exec rspec spec/",
		},
	}

	for _, tc := range cases {
		t.Run(tc.ecosystem, func(t *testing.T) {
			res, err := generateShadowWorkflowFromBytes([]byte(tc.workflow), "ci.yml", tc.ecosystem, tc.pkg, "", defaultShadowActionRef, "")
			if err != nil {
				t.Fatalf("generateShadowWorkflow(%s): %v", tc.ecosystem, err)
			}
			if len(res.KeptJobs) != 1 {
				t.Fatalf("expected 1 kept job, got %+v", res.KeptJobs)
			}
			if res.KeptJobs[0].Workdir != tc.wantWorkdir {
				t.Errorf("workdir = %q, want %q", res.KeptJobs[0].Workdir, tc.wantWorkdir)
			}
			if !strings.Contains(res.YAML, tc.wantTestCmd) {
				t.Errorf("expected test command %q in YAML:\n%s", tc.wantTestCmd, res.YAML)
			}
			if tc.wantWorkdir != "" && !strings.Contains(res.YAML, "workdir: "+tc.wantWorkdir) {
				t.Errorf("expected workdir %q injected into override step:\n%s", tc.wantWorkdir, res.YAML)
			}
		})
	}
}

func TestShadowWorkflowDeterministic(t *testing.T) {
	wf := `name: CI
on: [push]
jobs:
  a:
    runs-on: ubuntu-latest
    services:
      redis:
        image: redis:7
    steps:
      - uses: actions/checkout@v4
      - run: go test ./pkg/...
  b:
    needs: a
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: go test ./cmd/...
`
	first, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	for i := 0; i < 5; i++ {
		next, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if next.YAML != first.YAML {
			t.Fatalf("non-deterministic YAML on run %d:\n--- first ---\n%s\n--- next ---\n%s", i, first.YAML, next.YAML)
		}
	}
	// Confirm `needs: a` was rewritten cleanly to `needs: a_base` / `needs: a_candidate`.
	if !strings.Contains(first.YAML, "needs: a_base") || !strings.Contains(first.YAML, "needs: a_candidate") {
		t.Fatalf("expected rewritten needs in shadow YAML:\n%s", first.YAML)
	}
}

func TestShadowWorkflowAutoDiscoverWorkflowsDir(t *testing.T) {
	repoDir := t.TempDir()
	wfDir := filepath.Join(repoDir, ".github", "workflows")
	writeTestFile(t, filepath.Join(wfDir, "release.yml"), "name: Release\non: [push]\njobs:\n  release:\n    runs-on: ubuntu-latest\n    steps:\n      - run: cargo publish\n")
	writeTestFile(t, filepath.Join(wfDir, "commitkin-compatibility.yml"), "name: Commitkin\non: workflow_dispatch\njobs:\n  downstream:\n    runs-on: ubuntu-latest\n    steps:\n      - run: ./commitkin ci\n")
	writeTestFile(t, filepath.Join(wfDir, "ci.yml"), "name: CI\non: [pull_request]\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n      - run: cargo test\n")

	res, err := generateShadowWorkflow(shadowWorkflowOptions{
		RepoDir:   repoDir,
		Ecosystem: "rust",
		Package:   "serde",
	})
	if err != nil {
		t.Fatalf("generateShadowWorkflow(auto-discover): %v", err)
	}
	if filepath.Base(res.SourceWorkflow) != "ci.yml" {
		t.Fatalf("selected %q, want ci.yml", res.SourceWorkflow)
	}
}

func TestShadowWorkflowCLIOutputAndJSON(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "ci.yml")
	outPath := filepath.Join(dir, "shadow.yml")
	writeTestFile(t, inPath, "name: CI\non: [push]\njobs:\n  unit:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n      - run: pytest\n")

	code := runShadowWorkflow([]string{
		"--workflow", inPath,
		"--ecosystem", "python",
		"--package", "click",
		"--output", outPath,
		"--human",
	})
	if code != 0 {
		t.Fatalf("runShadowWorkflow exit = %d, want 0", code)
	}
	written, err := os.ReadFile(outPath)
	if err != nil || !strings.Contains(string(written), "upstream_base_ref") {
		t.Fatalf("unexpected written shadow workflow: err=%v content=%s", err, string(written))
	}

	// Verify JSON serialization round-trip.
	res, err := generateShadowWorkflow(shadowWorkflowOptions{
		WorkflowPath: inPath,
		Ecosystem:    "python",
		Package:      "click",
	})
	if err != nil {
		t.Fatalf("generateShadowWorkflow: %v", err)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded shadowWorkflowResult
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if decoded.Package != "click" || len(decoded.KeptJobs) != 1 {
		t.Fatalf("unexpected decoded JSON: %+v", decoded)
	}
}

func TestShadowWorkflowPolyglotSelectsTargetEcosystem(t *testing.T) {
	wf := `name: Polyglot CI
on: [pull_request]
jobs:
  go_runner:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: go -C runner test -race ./...
  rails_test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Run tests
        run: bin/rails db:test:prepare test
  js_test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Run JS tests
        run: npm test
`
	res, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("generateShadowWorkflowFromBytes(polyglot): %v", err)
	}
	if len(res.KeptJobs) != 1 || res.KeptJobs[0].SourceJob != "go_runner" {
		t.Fatalf("expected only go_runner kept for ecosystem=go, got %+v", res.KeptJobs)
	}
	if res.KeptJobs[0].Workdir != "runner" {
		t.Fatalf("expected workdir=runner inferred from go -C runner test, got %q", res.KeptJobs[0].Workdir)
	}
	if !strings.Contains(res.YAML, "workdir: runner") {
		t.Fatalf("expected workdir: runner in shadow YAML:\n%s", res.YAML)
	}
}

func TestShadowWorkflowConcurrencyAndNeedsExpressions(t *testing.T) {
	wf := `name: CI
on: [push]
jobs:
  a:
    runs-on: ubuntu-latest
    concurrency:
      group: ci-${{ github.ref }}
      cancel-in-progress: true
    outputs:
      token_seed: ${{ steps.seed.outputs.val }}
    steps:
      - uses: actions/checkout@v4
      - id: seed
        run: echo "val=1" >> "$GITHUB_OUTPUT"
      - run: go test ./pkg/...
  b:
    needs: a
    runs-on: ubuntu-latest
    concurrency: ci-b-${{ github.ref }}
    if: ${{ needs.a.result == 'success' }}
    env:
      SEED: ${{ needs.a.outputs.token_seed }}
      SEED_BRACKET: ${{ needs['a'].outputs.token_seed }}
    steps:
      - uses: actions/checkout@v4
      - run: go test ./cmd/...
        env:
          STEP_SEED: ${{ needs["a"].outputs.token_seed }}
`
	res, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("generateShadowWorkflowFromBytes: %v", err)
	}
	for _, want := range []string{
		"group: ci-${{ github.ref }}-base",
		"group: ci-${{ github.ref }}-candidate",
		"concurrency: ci-b-${{ github.ref }}-base",
		"concurrency: ci-b-${{ github.ref }}-candidate",
		"needs.a_base.result == 'success'",
		"needs.a_candidate.result == 'success'",
		"needs.a_base.outputs.token_seed",
		"needs.a_candidate.outputs.token_seed",
		"needs['a_base'].outputs.token_seed",
		"needs['a_candidate'].outputs.token_seed",
		`needs["a_base"].outputs.token_seed`,
		`needs["a_candidate"].outputs.token_seed`,
	} {
		if !strings.Contains(res.YAML, want) {
			t.Errorf("expected %q in generated YAML:\n%s", want, res.YAML)
		}
	}
}

func TestShadowWorkflowRetainsTransitivePrerequisiteJobs(t *testing.T) {
	wf := `name: CI
on: [push]
jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: ruff check .
  prepare:
    runs-on: ubuntu-latest
    outputs:
      python_versions: ${{ steps.vers.outputs.list }}
    steps:
      - id: vers
        run: echo 'list=["3.11","3.12"]' >> "$GITHUB_OUTPUT"
  setup:
    needs: prepare
    runs-on: ubuntu-latest
    outputs:
      matrix: ${{ steps.gen.outputs.matrix }}
    steps:
      - uses: actions/checkout@v4
      - id: gen
        env:
          VERSIONS: ${{ needs.prepare.outputs.python_versions }}
        run: echo 'matrix={"python":["3.12"]}' >> "$GITHUB_OUTPUT"
  test:
    needs: [setup, lint]
    runs-on: ubuntu-latest
    strategy:
      matrix: ${{ fromJSON(needs.setup.outputs.matrix) }}
    steps:
      - uses: actions/checkout@v4
      - run: pytest
`
	res, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "python", "pydantic", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("generateShadowWorkflowFromBytes: %v", err)
	}
	if len(res.PrerequisiteJobs) != 2 || res.PrerequisiteJobs[0] != "prepare" || res.PrerequisiteJobs[1] != "setup" {
		t.Fatalf("expected PrerequisiteJobs [prepare setup], got %+v", res.PrerequisiteJobs)
	}
	if len(res.KeptJobs) != 1 || res.KeptJobs[0].SourceJob != "test" {
		t.Fatalf("expected 1 kept test job, got %+v", res.KeptJobs)
	}
	var out struct {
		Jobs map[string]struct {
			Needs    any            `yaml:"needs"`
			Outputs  map[string]any `yaml:"outputs"`
			Strategy map[string]any `yaml:"strategy"`
			Steps    []struct {
				Uses string `yaml:"uses"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(res.YAML), &out); err != nil {
		t.Fatalf("parse generated shadow YAML: %v\n%s", err, res.YAML)
	}
	if len(out.Jobs) != 4 {
		t.Fatalf("expected 4 jobs (prepare, setup, test_base, test_candidate), got %d:\n%s", len(out.Jobs), res.YAML)
	}
	if _, ok := out.Jobs["lint"]; ok {
		t.Fatalf("unreferenced lint job should remain stripped:\n%s", res.YAML)
	}
	for _, prereq := range []string{"prepare", "setup"} {
		job, ok := out.Jobs[prereq]
		if !ok {
			t.Fatalf("missing retained prerequisite job %q:\n%s", prereq, res.YAML)
		}
		for _, st := range job.Steps {
			if st.Uses == defaultShadowActionRef {
				t.Fatalf("prerequisite job %q should not inject override step", prereq)
			}
		}
	}
	if out.Jobs["setup"].Needs != "prepare" {
		t.Fatalf("setup.needs = %#v, want prepare", out.Jobs["setup"].Needs)
	}
	for _, side := range []string{"test_base", "test_candidate"} {
		job, ok := out.Jobs[side]
		if !ok {
			t.Fatalf("missing comparison job %q", side)
		}
		if job.Needs != "setup" {
			t.Errorf("%s.needs = %#v, want setup", side, job.Needs)
		}
		if job.Strategy["matrix"] != "${{ fromJSON(needs.setup.outputs.matrix) }}" {
			t.Errorf("%s.strategy.matrix = %#v", side, job.Strategy["matrix"])
		}
	}
}

func TestShadowWorkflowRejectsUnsafeReferencedPrerequisiteJob(t *testing.T) {
	wf := `name: CI
on: [push]
jobs:
  setup_matrix:
    uses: org/shared/.github/workflows/matrix.yml@main
  test:
    needs: setup_matrix
    runs-on: ubuntu-latest
    strategy:
      matrix: ${{ fromJSON(needs.setup_matrix.outputs.matrix) }}
    steps:
      - uses: actions/checkout@v4
      - run: go test ./...
`
	_, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
	if err == nil {
		t.Fatalf("expected error when test job references needs outputs from an unretainable reusable workflow job")
	}
	if !strings.Contains(err.Error(), "setup_matrix") || !strings.Contains(err.Error(), "reusable workflow") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestShadowWorkflowNeedsRewriteAvoidsHyphenPrefixCollision(t *testing.T) {
	wf := `name: CI
on: [push]
jobs:
  a:
    runs-on: ubuntu-latest
    outputs:
      v: ${{ steps.s.outputs.v }}
    steps:
      - id: s
        run: echo "v=1" >> "$GITHUB_OUTPUT"
      - run: go test ./a/...
  a-setup:
    runs-on: ubuntu-latest
    outputs:
      m: ${{ steps.m.outputs.m }}
    steps:
      - id: m
        run: echo 'm=["1"]' >> "$GITHUB_OUTPUT"
  b:
    needs: [a, a-setup]
    runs-on: ubuntu-latest
    env:
      A_VAL: ${{ needs.a.outputs.v }}
      SETUP_VAL: ${{ needs.a-setup.outputs.m }}
    steps:
      - uses: actions/checkout@v4
      - run: go test ./b/...
`
	res, err := generateShadowWorkflowFromBytes([]byte(wf), "ci.yml", "go", "example.com/mod", "", defaultShadowActionRef, "")
	if err != nil {
		t.Fatalf("generateShadowWorkflowFromBytes: %v", err)
	}
	if strings.Contains(res.YAML, "a_base-setup") || strings.Contains(res.YAML, "a_candidate-setup") {
		t.Fatalf("hyphenated prerequisite ID was corrupted by prefix rewrite:\n%s", res.YAML)
	}
	for _, want := range []string{
		"needs.a_base.outputs.v",
		"needs.a_candidate.outputs.v",
		"needs.a-setup.outputs.m",
	} {
		if !strings.Contains(res.YAML, want) {
			t.Errorf("expected %q in generated YAML:\n%s", want, res.YAML)
		}
	}
}

func TestShadowWorkflowSplitsCombinedInstallAndTestStep(t *testing.T) {
	cases := []struct {
		name      string
		ecosystem string
		pkg       string
		workflow  string
		wantSetup string
		wantTest  string
		wantWD    string
	}{
		{
			name:      "multiline npm ci then npm test",
			ecosystem: "npm",
			pkg:       "zod",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install and test
        working-directory: packages/web
        run: |
          npm ci
          npm run build
          npm test
`,
			wantSetup: "npm ci\nnpm run build",
			wantTest:  "npm test",
			wantWD:    "packages/web",
		},
		{
			name:      "chained && npm ci and npm test",
			ecosystem: "npm",
			pkg:       "zod",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: CI
        run: npm ci && npm test
`,
			wantSetup: "npm ci",
			wantTest:  "npm test",
		},
		{
			name:      "multiline uv sync then uv run pytest",
			ecosystem: "python",
			pkg:       "pydantic",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Sync and test
        run: |
          uv sync --frozen
          uv run pytest tests/
`,
			wantSetup: "uv sync --frozen",
			wantTest:  "uv run pytest tests/",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := generateShadowWorkflowFromBytes([]byte(tc.workflow), "ci.yml", tc.ecosystem, tc.pkg, "", defaultShadowActionRef, "")
			if err != nil {
				t.Fatalf("generateShadowWorkflowFromBytes: %v", err)
			}
			var out struct {
				Jobs map[string]struct {
					Steps []struct {
						Name             string `yaml:"name"`
						Uses             string `yaml:"uses"`
						Run              string `yaml:"run"`
						WorkingDirectory string `yaml:"working-directory"`
					} `yaml:"steps"`
				} `yaml:"jobs"`
			}
			if err := yaml.Unmarshal([]byte(res.YAML), &out); err != nil {
				t.Fatalf("unmarshal YAML: %v\n%s", err, res.YAML)
			}
			for _, side := range []string{"test_base", "test_candidate"} {
				steps := out.Jobs[side].Steps
				// Expect: checkout, setup, Commitkin override, test.
				if len(steps) != 4 {
					t.Fatalf("%s expected 4 steps, got %d: %+v\n%s", side, len(steps), steps, res.YAML)
				}
				if strings.TrimSpace(steps[1].Run) != strings.TrimSpace(tc.wantSetup) {
					t.Errorf("%s setup step run = %q, want %q", side, steps[1].Run, tc.wantSetup)
				}
				if steps[2].Uses != defaultShadowActionRef {
					t.Errorf("%s step[2] should be Commitkin override, got %+v", side, steps[2])
				}
				if strings.TrimSpace(steps[3].Run) != strings.TrimSpace(tc.wantTest) {
					t.Errorf("%s test step run = %q, want %q", side, steps[3].Run, tc.wantTest)
				}
				if tc.wantWD != "" && (steps[1].WorkingDirectory != tc.wantWD || steps[3].WorkingDirectory != tc.wantWD) {
					t.Errorf("%s working-directory not preserved across split: setup=%q test=%q", side, steps[1].WorkingDirectory, steps[3].WorkingDirectory)
				}
			}
		})
	}
}

func TestShadowWorkflowRejectsUnsplittableCombinedInstallAndTestStep(t *testing.T) {
	cases := []struct {
		name     string
		workflow string
	}{
		{
			name: "cd prefix changes cwd across split",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: |
          cd packages/web
          npm ci
          npm test
`,
		},
		{
			name: "install inside shell conditional",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: |
          if [ -f package-lock.json ]; then
            npm ci
            npm test
          fi
`,
		},
		{
			name: "install repeated after test command",
			workflow: `name: CI
on: [push]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: |
          npm ci
          npm test
          npm ci
          npm run test:e2e
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := generateShadowWorkflowFromBytes([]byte(tc.workflow), "ci.yml", "npm", "zod", "", defaultShadowActionRef, "")
			if err == nil {
				t.Fatalf("expected error for unsplittable combined install/test step (%s)", tc.name)
			}
			if !strings.Contains(err.Error(), "cannot be safely split") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
