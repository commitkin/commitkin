package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func sampleSetupRecipe(eco, repo, sha string, upstreams []string) setupRecipe {
	strategy := map[string]string{
		"npm":    "node_modules_mount",
		"python": "pythonpath_sitecustomize",
		"go":     "gowork_replace",
		"rust":   "cargo_config_patch",
		"ruby":   "rubylib_prepend",
	}[eco]
	return setupRecipe{
		SchemaVersion:      setupRecipeSchemaVersion,
		Ecosystem:          eco,
		ConsumerRepo:       repo,
		PinnedSHA:          sha,
		UpstreamPackages:   upstreams,
		BaseImage:          "ck-setup-base-" + eco + ":v1",
		AptPackages:        []string{"libyaml-dev"},
		Env:                map[string]string{"CI": "true"},
		SetupCmds:          []string{"go mod download"},
		TestCmd:            "go test",
		GreenTests:         []string{"./pkg/core"},
		SwapHooks:          map[string]string{"strategy": strategy, "proof_path": "/upstream"},
		ImmutabilitySHA256: strings.Repeat("a", 64),
		AdmittedVia:        "deterministic",
		BasePassCount:      12,
		MedianRuntimeS:     17.4,
		VerifiedAt:         "2026-12-30T01:24:42Z",
	}
}

func TestValidateSetupRecipeAndBundle(t *testing.T) {
	valid := sampleSetupRecipe("go", "homeport/dyff", strings.Repeat("1", 40), []string{"github.com/spf13/pflag", "github.com/spf13/cobra"})
	if err := validateSetupRecipe(valid); err != nil {
		t.Fatalf("expected valid recipe, got %v", err)
	}

	microSlice := valid
	microSlice.AdmittedVia = "micro_slice"
	if err := validateSetupRecipe(microSlice); err != nil {
		t.Fatalf("expected micro_slice recipe to be valid, got %v", err)
	}

	bundle := setupRecipeBundle{
		SchemaVersion: setupRecipeSchemaVersion,
		ExportedAt:    "2026-12-30T06:00:00Z",
		Recipes:       []setupRecipe{valid},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseSetupRecipeBundle(raw, false)
	if err != nil {
		t.Fatalf("expected valid bundle, got %v", err)
	}
	if len(parsed.Recipes) != 1 || len(parsed.Recipes[0].UpstreamPackages) != 2 {
		t.Fatalf("unexpected parsed bundle: %+v", parsed)
	}

	// Single recipe JSON object is also accepted cleanly.
	singleRaw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	parsedSingle, err := parseSetupRecipeBundle(singleRaw, false)
	if err != nil {
		t.Fatalf("expected single recipe to parse, got %v", err)
	}
	if len(parsedSingle.Recipes) != 1 {
		t.Fatalf("expected 1 recipe, got %d", len(parsedSingle.Recipes))
	}

	cases := []struct {
		name   string
		mutate func(*setupRecipe)
	}{
		{"wrong schema version", func(r *setupRecipe) { r.SchemaVersion = "commitkin.setup_recipe.v0" }},
		{"unsupported ecosystem", func(r *setupRecipe) { r.Ecosystem = "elixir" }},
		{"bad consumer_repo", func(r *setupRecipe) { r.ConsumerRepo = "../evil" }},
		{"short pinned_sha", func(r *setupRecipe) { r.PinnedSHA = "abc1234" }},
		{"empty upstream_packages", func(r *setupRecipe) { r.UpstreamPackages = nil }},
		{"duplicate upstream_packages", func(r *setupRecipe) { r.UpstreamPackages = []string{"pkg", "pkg"} }},
		{"shell injection in base_image", func(r *setupRecipe) { r.BaseImage = "golang:1.27; rm -rf /" }},
		{"traversal in base_image", func(r *setupRecipe) { r.BaseImage = "registry.local/a/../b:v1" }},
		{"shell injection in apt_packages", func(r *setupRecipe) { r.AptPackages = []string{"curl && id"} }},
		{"invalid env key", func(r *setupRecipe) { r.Env = map[string]string{"BAD-KEY": "1"} }},
		{"newline in env value", func(r *setupRecipe) { r.Env = map[string]string{"FOO": "bar\nbaz"} }},
		{"newline in setup_cmds", func(r *setupRecipe) { r.SetupCmds = []string{"go mod download\nid"} }},
		{"empty test_cmd", func(r *setupRecipe) { r.TestCmd = "   " }},
		{"empty green_tests", func(r *setupRecipe) { r.GreenTests = nil }},
		{"unknown swap strategy", func(r *setupRecipe) { r.SwapHooks = map[string]string{"strategy": "exec_anything"} }},
		{"bad immutability_sha256", func(r *setupRecipe) { r.ImmutabilitySHA256 = "not-a-sha256" }},
		{"invalid admitted_via", func(r *setupRecipe) { r.AdmittedVia = "magic" }},
		{"zero pass count", func(r *setupRecipe) { r.BasePassCount = 0 }},
		{"negative runtime", func(r *setupRecipe) { r.MedianRuntimeS = -1 }},
		{"invalid verified_at", func(r *setupRecipe) { r.VerifiedAt = "yesterday" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := valid
			r.UpstreamPackages = append([]string(nil), valid.UpstreamPackages...)
			r.AptPackages = append([]string(nil), valid.AptPackages...)
			r.SetupCmds = append([]string(nil), valid.SetupCmds...)
			r.GreenTests = append([]string(nil), valid.GreenTests...)
			r.Env = map[string]string{"CI": "true"}
			r.SwapHooks = map[string]string{"strategy": "gowork_replace", "proof_path": "/upstream"}
			tc.mutate(&r)
			if err := validateSetupRecipe(r); err == nil {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
		})
	}
}

func TestValidateRejectsDuplicateRecipeInBundle(t *testing.T) {
	r := sampleSetupRecipe("rust", "1Password/typeshare", strings.Repeat("2", 40), []string{"chrono"})
	bundle := setupRecipeBundle{
		SchemaVersion: setupRecipeSchemaVersion,
		Recipes:       []setupRecipe{r, r},
	}
	if err := validateSetupRecipeBundle(bundle, false); err == nil {
		t.Fatal("expected duplicate recipe key error")
	}
}

func createTestSQLiteRegistry(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "registry.sqlite")
	script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    workdir_rel TEXT NOT NULL DEFAULT '.',
    test_flags_json TEXT NOT NULL DEFAULT '[]',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    image_size_mb REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    offline_rx_bytes INTEGER NOT NULL DEFAULT 0,
    verified_at TEXT NOT NULL,
    last_used_at TEXT NOT NULL DEFAULT ''
);
""")
rows = [
    (
        "go", "homeport/dyff", "c9fbb041f0f075c2949bc04af8b10eb6009a756b", "github.com/spf13/pflag",
        "ck-frozen-go-homeport-dyff:c9fbb041",
        "FROM ck-setup-base-go:v1\nRUN apt-get update && apt-get install -y --no-install-recommends tzdata ca-certificates && rm -rf /var/lib/apt/lists/*\nWORKDIR /work/consumer\nRUN go mod download\nRUN go test -run=^$ ./... || true\n",
        '{"green_targets": ["./internal/cmd", "./pkg/dyff"]}',
        "gowork_replace", "go test", '{"GOTOOLCHAIN": "local"}', ".", "[]",
        2, 17.392, 287.0, "deterministic", "/upstream", 0, "2026-12-30T01:24:42Z", "2026-12-30T01:24:42Z"
    ),
    (
        "go", "homeport/dyff", "c9fbb041f0f075c2949bc04af8b10eb6009a756b", "github.com/spf13/cobra",
        "ck-frozen-go-homeport-dyff:c9fbb041",
        "FROM ck-setup-base-go:v1\nRUN apt-get update && apt-get install -y --no-install-recommends tzdata ca-certificates && rm -rf /var/lib/apt/lists/*\nWORKDIR /work/consumer\nRUN go mod download\nRUN go test -run=^$ ./... || true\n",
        '["./pkg/dyff", "./pkg/bosh"]',
        "gowork_replace", "go test", '{"GOTOOLCHAIN": "local"}', ".", "[]",
        4, 19.392, 287.0, "deterministic", "/upstream", 0, "2026-12-30T02:00:00Z", "2026-12-30T02:00:00Z"
    ),
    (
        "python", "jazzband/tablib", "9e86078060556057921ee99926b0aa45e1ec8258", "tabulate",
        "ck-frozen-python-jazzband-tablib:9e860780",
        "FROM ck-setup-base-python:v1\nRUN apt-get update && apt-get install -y --no-install-recommends libyaml-dev && rm -rf /var/lib/apt/lists/*\nRUN uv pip install --system pytest\n",
        '{"green_targets": ["tests/test_tablib.py"]}',
        "pythonpath_sitecustomize", "pytest -q", '{"PYTHONDONTWRITEBYTECODE": "1"}', ".", "[]",
        23, 18.48, 7.0, "ai_turn_2", "/upstream/tabulate/__init__.py", 0, "2026-12-30T01:36:31Z", "2026-12-30T01:36:31Z"
    ),
]
con.executemany(
    "INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, workdir_rel, test_flags_json, base_pass_count, base_runtime_s, image_size_mb, admitted_via, swap_proof_path, offline_rx_bytes, verified_at, last_used_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
    rows,
)
con.commit()
con.close()
`
	cmd := exec.Command("python3", "-c", script, dbPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to create test sqlite registry: %v\n%s", err, string(out))
	}
	return dbPath
}

func TestExportRecipesFromSQLiteAndMultiUpstreamLookup(t *testing.T) {
	dbPath := createTestSQLiteRegistry(t)
	ctx := context.Background()

	bundle, err := exportRecipesFromSQLite(ctx, dbPath, "")
	if err != nil {
		t.Fatalf("exportRecipesFromSQLite failed: %v", err)
	}
	if bundle.SchemaVersion != setupRecipeSchemaVersion {
		t.Fatalf("unexpected schema version %q", bundle.SchemaVersion)
	}
	// Two Go rows for homeport/dyff@same-sha merge into 1 multi-upstream recipe + 1 python recipe = 2 total.
	if len(bundle.Recipes) != 2 {
		t.Fatalf("expected 2 merged recipes, got %d: %+v", len(bundle.Recipes), bundle.Recipes)
	}

	var goRecipe setupRecipe
	for _, r := range bundle.Recipes {
		if r.Ecosystem == "go" {
			goRecipe = r
		}
	}
	if !slices.Equal(goRecipe.UpstreamPackages, []string{"github.com/spf13/cobra", "github.com/spf13/pflag"}) {
		t.Fatalf("expected merged multi-upstream packages, got %v", goRecipe.UpstreamPackages)
	}
	if goRecipe.BaseImage != "ck-setup-base-go:v1" {
		t.Fatalf("unexpected base image %q", goRecipe.BaseImage)
	}
	if !slices.Equal(goRecipe.AptPackages, []string{"tzdata", "ca-certificates"}) {
		t.Fatalf("unexpected apt packages %v", goRecipe.AptPackages)
	}
	if !slices.Equal(goRecipe.SetupCmds, []string{"go mod download", "go test -run=^$ ./... || true"}) {
		t.Fatalf("unexpected setup_cmds %v", goRecipe.SetupCmds)
	}
	if !slices.Equal(goRecipe.GreenTests, []string{"./internal/cmd", "./pkg/bosh", "./pkg/dyff"}) {
		t.Fatalf("unexpected merged green_tests %v", goRecipe.GreenTests)
	}
	if goRecipe.BasePassCount != 4 || goRecipe.MedianRuntimeS != 18.392 {
		t.Fatalf("unexpected pass_count/runtime: %d / %v", goRecipe.BasePassCount, goRecipe.MedianRuntimeS)
	}

	// Write bundle JSON via CLI `recipe export`, validate via CLI `recipe validate`, and lookup via local JSON & SQLite.
	outFile := filepath.Join(t.TempDir(), "bundle.json")
	if code := run(ctx, []string{"recipe", "export", "--db", dbPath, "--out", outFile}, nil); code != 0 {
		t.Fatalf("commitkin recipe export exited %d", code)
	}
	if code := run(ctx, []string{"recipe", "validate", outFile}, nil); code != 0 {
		t.Fatalf("commitkin recipe validate exited %d", code)
	}

	// Lookup both upstream packages served by homeport/dyff from exported JSON bundle.
	for _, pkg := range []string{"github.com/spf13/pflag", "github.com/spf13/cobra"} {
		found, err := lookupSetupRecipes(ctx, nil, "go", pkg, outFile)
		if err != nil {
			t.Fatalf("lookup %s failed: %v", pkg, err)
		}
		if len(found.Recipes) != 1 || found.Recipes[0].ConsumerRepo != "homeport/dyff" {
			t.Fatalf("expected homeport/dyff for %s, got %+v", pkg, found.Recipes)
		}
	}

	// Lookup directly against SQLite file too.
	foundSQLite, err := lookupSetupRecipes(ctx, nil, "python", "tabulate", dbPath)
	if err != nil {
		t.Fatalf("sqlite lookup failed: %v", err)
	}
	if len(foundSQLite.Recipes) != 1 || foundSQLite.Recipes[0].ConsumerRepo != "jazzband/tablib" {
		t.Fatalf("expected jazzband/tablib, got %+v", foundSQLite.Recipes)
	}
}

func TestExportPreservesRecordedImmutabilitySHAAndMixedRunSetupCmds(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "registry_with_digest.sqlite")
	recordedDigest := strings.Repeat("e", 64)
	script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL,
    immutability_sha256 TEXT NOT NULL DEFAULT ''
);
""")
con.execute(
    "INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at, immutability_sha256) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
    (
        "ruby", "spandx/spandx", "78c6a0801234567890abcdef1234567890abcdef", "public_suffix",
        "ck-frozen-ruby-spandx:78c6a08",
        "FROM ck-setup-base-ruby:v1\nRUN apt-get update && apt-get install -y --no-install-recommends libyaml-dev && rm -rf /var/lib/apt/lists/* && bundle install --local\n",
        '{"green_targets": ["spec/unit/core_spec.rb"]}',
        "rubylib_prepend", "bundle exec rspec", '{"RAILS_ENV": "test"}',
        77, 15.4, "quarantine", "/upstream/lib/public_suffix.rb", "2026-12-30T01:24:42Z", sys.argv[2]
    ),
)
con.commit()
con.close()
`
	if out, err := exec.Command("python3", "-c", script, dbPath, recordedDigest).CombinedOutput(); err != nil {
		t.Fatalf("failed to create sqlite db: %v\n%s", err, string(out))
	}

	bundle, err := exportRecipesFromSQLite(context.Background(), dbPath, "ruby")
	if err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if len(bundle.Recipes) != 1 {
		t.Fatalf("expected 1 recipe, got %d", len(bundle.Recipes))
	}
	r := bundle.Recipes[0]
	if r.ImmutabilitySHA256 != recordedDigest {
		t.Fatalf("expected recorded immutability_sha256 %q, got %q", recordedDigest, r.ImmutabilitySHA256)
	}
	if !slices.Equal(r.AptPackages, []string{"libyaml-dev"}) {
		t.Fatalf("unexpected apt_packages %v", r.AptPackages)
	}
	if !slices.Equal(r.SetupCmds, []string{"bundle install --local"}) {
		t.Fatalf("expected mixed RUN non-apt command to be preserved, got %v", r.SetupCmds)
	}
}

func TestParseDockerfileRecipeRejectsOversizedSetupCmds(t *testing.T) {
	longArg := strings.Repeat("a", maxSetupRecipeCmdLen)

	cases := []struct {
		name       string
		dockerfile string
	}{
		{
			name:       "plain oversized RUN",
			dockerfile: "FROM ck-setup-base-go:v1\nRUN echo " + longArg + "\n",
		},
		{
			name:       "backslash-continued oversized RUN",
			dockerfile: "FROM ck-setup-base-go:v1\nRUN echo " + strings.Repeat("a", 300) + " \\\n  " + strings.Repeat("b", 300) + "\n",
		},
		{
			name:       "mixed APT RUN with oversized setup segment",
			dockerfile: "FROM ck-setup-base-ruby:v1\nRUN apt-get update && apt-get install -y libyaml-dev && echo " + longArg + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := parseDockerfileRecipe(tc.dockerfile); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestExportRejectsIncompatibleMergedRows(t *testing.T) {
	cases := []struct {
		name      string
		secondRow string
		wantErr   string
	}{
		{
			name:      "conflicting swap_proof_path",
			secondRow: `("python", "jazzband/tablib", "9e86078060556057921ee99926b0aa45e1ec8258", "odfpy", "ck-frozen-python-jazzband-tablib:9e860780", "FROM ck-setup-base-python:v1\nRUN uv pip install --system pytest\n", '["tests/test_tablib.py"]', "pythonpath_sitecustomize", "pytest -q", '{}', 23, 18.0, "ai_turn_2", "/upstream/odfpy/__init__.py", "2026-12-30T01:36:31Z")`,
			wantErr:   "conflicting swap_hooks",
		},
		{
			name:      "conflicting test_cmd",
			secondRow: `("python", "jazzband/tablib", "9e86078060556057921ee99926b0aa45e1ec8258", "odfpy", "ck-frozen-python-jazzband-tablib:9e860780", "FROM ck-setup-base-python:v1\nRUN uv pip install --system pytest\n", '["tests/test_tablib.py"]', "pythonpath_sitecustomize", "pytest -m unit", '{}', 23, 18.0, "ai_turn_2", "/upstream/tabulate/__init__.py", "2026-12-30T01:36:31Z")`,
			wantErr:   "conflicting test_cmd",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "conflict.sqlite")
			script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL
);
""")
rows = [
    ("python", "jazzband/tablib", "9e86078060556057921ee99926b0aa45e1ec8258", "tabulate", "ck-frozen-python-jazzband-tablib:9e860780", "FROM ck-setup-base-python:v1\nRUN uv pip install --system pytest\n", '["tests/test_tablib.py"]', "pythonpath_sitecustomize", "pytest -q", '{}', 23, 18.0, "ai_turn_2", "/upstream/tabulate/__init__.py", "2026-12-30T01:36:31Z"),
    ` + tc.secondRow + `,
]
con.executemany("INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", rows)
con.commit()
con.close()
`
			if out, err := exec.Command("python3", "-c", script, dbPath).CombinedOutput(); err != nil {
				t.Fatalf("failed to create sqlite db: %v\n%s", err, string(out))
			}
			_, err := exportRecipesFromSQLite(context.Background(), dbPath, "")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestExportRejectsInvalidVerifiedAtAndNormalizesSQLiteTimestamps(t *testing.T) {
	for _, bad := range []string{"", "not-a-timestamp"} {
		t.Run("reject_"+bad, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "bad_ts.sqlite")
			script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL
);
""")
con.execute(
    "INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
    ("go", "homeport/dyff", "c9fbb041f0f075c2949bc04af8b10eb6009a756b", "github.com/spf13/pflag", "ck-frozen-go:1", "FROM ck-setup-base-go:v1\nRUN go mod download\n", '["./pkg/dyff"]', "gowork_replace", "go test", '{}', 2, 12.0, "deterministic", "/upstream", sys.argv[2]),
)
con.commit()
con.close()
`
			if out, err := exec.Command("python3", "-c", script, dbPath, bad).CombinedOutput(); err != nil {
				t.Fatalf("failed to create sqlite db: %v\n%s", err, string(out))
			}
			if _, err := exportRecipesFromSQLite(context.Background(), dbPath, ""); err == nil {
				t.Fatalf("expected error for verified_at=%q, got nil", bad)
			}
		})
	}

	parsed, err := parseSQLiteVerifiedAt("2026-12-30 01:24:42")
	if err != nil {
		t.Fatalf("expected SQLite UTC timestamp to parse, got %v", err)
	}
	if got := parsed.Format("2006-01-02T15:04:05Z"); got != "2026-12-30T01:24:42Z" {
		t.Fatalf("unexpected normalized timestamp %q", got)
	}
}

func TestParseDockerfileRecipePreservesWorkdirContext(t *testing.T) {
	dockerfile := strings.Join([]string{
		"FROM ck-setup-base-ruby:v1",
		"WORKDIR /work/consumer",
		"RUN bundle config set --local deployment true",
		"WORKDIR /work/consumer/subproject",
		"RUN apt-get update && apt-get install -y libyaml-dev && bundle install",
		"WORKDIR nested",
		"RUN rake build || true",
	}, "\n")

	baseImage, aptPkgs, setupCmds, err := parseDockerfileRecipe(dockerfile)
	if err != nil {
		t.Fatalf("parseDockerfileRecipe failed: %v", err)
	}
	if baseImage != "ck-setup-base-ruby:v1" {
		t.Fatalf("unexpected baseImage %q", baseImage)
	}
	if !slices.Equal(aptPkgs, []string{"libyaml-dev"}) {
		t.Fatalf("unexpected aptPkgs %v", aptPkgs)
	}
	wantCmds := []string{
		"bundle config set --local deployment true",
		"cd subproject && bundle install",
		"cd subproject/nested && { rake build || true; }",
	}
	if !slices.Equal(setupCmds, wantCmds) {
		t.Fatalf("expected setupCmds %v, got %v", wantCmds, setupCmds)
	}

	if _, _, _, err := parseDockerfileRecipe("FROM ck-setup-base-ruby:v1\nWORKDIR $APP_DIR\nRUN bundle install\n"); err == nil {
		t.Fatal("expected error for variable WORKDIR")
	}
}

func TestLookupSetupRecipesFromHTTPRegistry(t *testing.T) {
	rubyRecipe := sampleSetupRecipe("ruby", "spandx/spandx", strings.Repeat("b", 40), []string{"public_suffix"})
	expected := setupRecipeBundle{
		SchemaVersion: setupRecipeSchemaVersion,
		ExportedAt:    "2026-12-30T06:00:00Z",
		Recipes:       []setupRecipe{rubyRecipe},
	}

	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/setup_recipes" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(expected)
	}))
	defer srv.Close()

	// Also verify "rubygems" normalizes cleanly to "ruby".
	res, err := lookupSetupRecipes(context.Background(), srv.Client(), "rubygems", "public_suffix", srv.URL)
	if err != nil {
		t.Fatalf("HTTP lookup failed: %v", err)
	}
	if gotQuery != "ecosystem=ruby&package=public_suffix" {
		t.Fatalf("unexpected query string %q", gotQuery)
	}
	if len(res.Recipes) != 1 || res.Recipes[0].ConsumerRepo != "spandx/spandx" {
		t.Fatalf("unexpected HTTP lookup result: %+v", res.Recipes)
	}

	// Verify CLI entrypoint returns exit 0 on HTTP lookup and exit 2 on invalid file.
	if code := run(context.Background(), []string{"recipe", "lookup", "--ecosystem", "ruby", "--package", "public_suffix", "--registry", srv.URL, "--human"}, srv.Client()); code != 0 {
		t.Fatalf("CLI recipe lookup returned %d", code)
	}

	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"schema_version":"wrong"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if code := run(context.Background(), []string{"recipe", "validate", badFile}, nil); code != 2 {
		t.Fatalf("expected exit 2 for invalid bundle, got %d", code)
	}
}

func TestExportMicroSliceRowsFromSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "micro_slice.sqlite")
	script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL,
    slice_meta_json TEXT NOT NULL DEFAULT '{}'
);
""")
rows = [
    (
        "go", "go-dev-frame/sponge", "beef9eecdc5e2dc6b1358f130d8e9133771c277b", "github.com/redis/go-redis/v9",
        "commitkin-frozen-go-sponge:beef9eec",
        "FROM commitkin-setup-base-go:v1\nWORKDIR /work/consumer\nRUN go mod tidy\n",
        '{"green_targets": [], "micro_slice": {"test_files": ["pkg/goredis/goredis_test.go"]}}',
        "gowork_replace", "go test -v -count=1 ./pkg/goredis", '{"GOTOOLCHAIN": "local"}',
        4, 19.788, "micro_slice", "/upstream", "2026-12-30T13:20:09Z",
        '{"test_files": ["pkg/goredis/goredis_test.go"], "orig_deps": 231, "slice_deps": 5}'
    ),
    (
        "ruby", "jnunemaker/httparty", "ee89905238ac877a9ba15cd965d030291d170ad6", "erb",
        "commitkin-frozen-ruby-httparty:ee899052",
        "FROM commitkin-setup-base-ruby:v1\nWORKDIR /work/consumer\nRUN bundle install\n",
        '{"green_targets": []}',
        "rubylib_prepend", "bundle exec rspec -Ilib -Ispec spec/httparty/cookie_hash_spec.rb", '{"BUNDLE_JOBS": "4"}',
        106, 17.484, "micro_slice", "/upstream/lib/erb/version.rb", "2026-12-30T13:26:32Z",
        '{"test_files": ["spec/httparty/cookie_hash_spec.rb", "spec/httparty/exception_spec.rb"]}'
    ),
    (
        "rust", "getsentry/sentry-rust", "e85025f1d04553ae27f25bee6affacc803ee42cd", "axum",
        "commitkin-frozen-rust-sentry:e85025f1",
        "FROM commitkin-setup-base-rust:v1\nWORKDIR /work/consumer\nRUN cargo fetch\n",
        '{"green_targets": ["sentry-tower/src/lib.rs"], "micro_slice": {"test_files": ["fallback/ignored.rs"]}}',
        "cargo_config_patch", "cargo test --offline -p sentry-tower --lib --tests", '{}',
        2, 20.132, "micro_slice", "/upstream/Cargo.toml", "2026-12-30T13:20:27Z",
        '{"test_files": ["fallback/ignored.rs"]}'
    ),
]
con.executemany(
    "INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at, slice_meta_json) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
    rows,
)
con.commit()
con.close()
`
	if out, err := exec.Command("python3", "-c", script, dbPath).CombinedOutput(); err != nil {
		t.Fatalf("failed to create sqlite db: %v\n%s", err, string(out))
	}

	bundle, err := exportRecipesFromSQLite(context.Background(), dbPath, "")
	if err != nil {
		t.Fatalf("exportRecipesFromSQLite failed: %v", err)
	}
	if len(bundle.Recipes) != 3 {
		t.Fatalf("expected 3 micro_slice recipes, got %d", len(bundle.Recipes))
	}

	byRepo := map[string]setupRecipe{}
	for _, r := range bundle.Recipes {
		byRepo[r.ConsumerRepo] = r
		if r.AdmittedVia != "micro_slice" {
			t.Fatalf("expected admitted_via=micro_slice for %s, got %q", r.ConsumerRepo, r.AdmittedVia)
		}
	}
	if !slices.Equal(byRepo["go-dev-frame/sponge"].GreenTests, []string{"pkg/goredis/goredis_test.go"}) {
		t.Fatalf("unexpected sponge green_tests: %v", byRepo["go-dev-frame/sponge"].GreenTests)
	}
	if !slices.Equal(byRepo["jnunemaker/httparty"].GreenTests, []string{"spec/httparty/cookie_hash_spec.rb", "spec/httparty/exception_spec.rb"}) {
		t.Fatalf("unexpected httparty green_tests from slice_meta_json fallback: %v", byRepo["jnunemaker/httparty"].GreenTests)
	}
	if !slices.Equal(byRepo["getsentry/sentry-rust"].GreenTests, []string{"sentry-tower/src/lib.rs"}) {
		t.Fatalf("expected explicit green_targets to take precedence, got %v", byRepo["getsentry/sentry-rust"].GreenTests)
	}

	// Verify python3 fallback path produces identical results when sqlite3 is unavailable.
	t.Setenv("PATH", filepath.Dir(mustLookPath(t, "python3")))
	pyBundle, err := exportRecipesFromSQLite(context.Background(), dbPath, "")
	if err != nil {
		t.Fatalf("python3 fallback export failed: %v", err)
	}
	if len(pyBundle.Recipes) != 3 {
		t.Fatalf("expected 3 recipes via python3 fallback, got %d", len(pyBundle.Recipes))
	}
}

func TestExportDoesNotUseSliceMetaFallbackForNonMicroSliceOrEmptyTargets(t *testing.T) {
	cases := []struct {
		name           string
		admittedVia    string
		greenTestsJSON string
		sliceMetaJSON  string
	}{
		{
			name:           "deterministic ignores slice_meta_json",
			admittedVia:    "deterministic",
			greenTestsJSON: `{"green_targets": []}`,
			sliceMetaJSON:  `{"test_files": ["spec/should_not_use_spec.rb"]}`,
		},
		{
			name:           "micro_slice without any test_files still fails",
			admittedVia:    "micro_slice",
			greenTestsJSON: `{"green_targets": [], "micro_slice": {"test_files": []}}`,
			sliceMetaJSON:  `{"test_files": []}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "invalid.sqlite")
			script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE recipes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ecosystem TEXT NOT NULL,
    repo TEXT NOT NULL,
    sha TEXT NOT NULL,
    upstream_pkg TEXT NOT NULL,
    image_tag TEXT NOT NULL,
    dockerfile_text TEXT NOT NULL,
    green_tests_json TEXT NOT NULL,
    swap_hook TEXT NOT NULL,
    test_cmd TEXT NOT NULL,
    env_json TEXT NOT NULL DEFAULT '{}',
    base_pass_count INTEGER NOT NULL,
    base_runtime_s REAL NOT NULL,
    admitted_via TEXT NOT NULL,
    swap_proof_path TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL,
    slice_meta_json TEXT NOT NULL DEFAULT '{}'
);
""")
con.execute(
    "INSERT INTO recipes (ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at, slice_meta_json) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
    ("ruby", "jnunemaker/httparty", "ee89905238ac877a9ba15cd965d030291d170ad6", "erb", "commitkin-frozen-ruby:1", "FROM commitkin-setup-base-ruby:v1\nRUN bundle install\n", sys.argv[3], "rubylib_prepend", "bundle exec rspec", '{}', 5, 12.0, sys.argv[2], "/upstream", "2026-12-30T13:26:32Z", sys.argv[4]),
)
con.commit()
con.close()
`
			if out, err := exec.Command("python3", "-c", script, dbPath, tc.admittedVia, tc.greenTestsJSON, tc.sliceMetaJSON).CombinedOutput(); err != nil {
				t.Fatalf("failed to create sqlite db: %v\n%s", err, string(out))
			}
			if _, err := exportRecipesFromSQLite(context.Background(), dbPath, ""); err == nil {
				t.Fatalf("expected export validation failure for %s", tc.name)
			}
		})
	}
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("expected %s in PATH: %v", name, err)
	}
	return p
}
