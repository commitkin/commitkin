package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	setupRecipeSchemaVersion = "commitkin.setup_recipe.v1"
	defaultConsumerWorkdir   = "/work/consumer"
	maxSetupRecipeFileBytes  = 16 << 20
	maxSetupRecipeCmdLen     = 512
	maxSetupRecipeImageLen   = 255
	maxSetupRecipeEnvValLen  = 1024
)

var (
	setupRecipeEcosystems = []string{"npm", "python", "go", "rust", "ruby"}
	setupRecipeAdmissions = []string{"deterministic", "quarantine", "micro_slice", "ai_turn_1", "ai_turn_2", "ai_turn_3", "manual"}
	setupRecipeSwapHooks  = []string{
		"node_modules_mount",
		"pythonpath_sitecustomize",
		"gowork_replace",
		"cargo_config_patch",
		"rubylib_prepend",
	}

	recipeRepoRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	recipeSHARe     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	recipeSHA256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	recipeImageRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(?:@sha256:[0-9a-f]{64})?$`)
	recipeAptPkgRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,127}$`)
	recipeEnvKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	recipePkgNameRe = regexp.MustCompile(`^[^\s\x00-\x1f\x7f]{1,255}$`)
)

type setupRecipe struct {
	SchemaVersion      string            `json:"schema_version"`
	Ecosystem          string            `json:"ecosystem"`
	ConsumerRepo       string            `json:"consumer_repo"`
	PinnedSHA          string            `json:"pinned_sha"`
	UpstreamPackages   []string          `json:"upstream_packages"`
	BaseImage          string            `json:"base_image"`
	AptPackages        []string          `json:"apt_packages"`
	Env                map[string]string `json:"env"`
	SetupCmds          []string          `json:"setup_cmds"`
	TestCmd            string            `json:"test_cmd"`
	GreenTests         []string          `json:"green_tests"`
	SwapHooks          map[string]string `json:"swap_hooks"`
	ImmutabilitySHA256 string            `json:"immutability_sha256"`
	AdmittedVia        string            `json:"admitted_via"`
	BasePassCount      int               `json:"base_pass_count"`
	MedianRuntimeS     float64           `json:"median_runtime_s"`
	VerifiedAt         string            `json:"verified_at"`
}

type setupRecipeBundle struct {
	SchemaVersion string        `json:"schema_version"`
	ExportedAt    string        `json:"exported_at,omitempty"`
	Recipes       []setupRecipe `json:"recipes"`
}

type sqliteRecipeRow struct {
	Ecosystem          string  `json:"ecosystem"`
	Repo               string  `json:"repo"`
	SHA                string  `json:"sha"`
	UpstreamPkg        string  `json:"upstream_pkg"`
	ImageTag           string  `json:"image_tag"`
	DockerfileText     string  `json:"dockerfile_text"`
	GreenTestsJSON     string  `json:"green_tests_json"`
	SwapHook           string  `json:"swap_hook"`
	TestCmd            string  `json:"test_cmd"`
	EnvJSON            string  `json:"env_json"`
	BasePassCount      int     `json:"base_pass_count"`
	BaseRuntimeS       float64 `json:"base_runtime_s"`
	AdmittedVia        string  `json:"admitted_via"`
	SwapProofPath      string  `json:"swap_proof_path"`
	VerifiedAt         string  `json:"verified_at"`
	ImmutabilitySHA256 string  `json:"immutability_sha256,omitempty"`
	SliceMetaJSON      string  `json:"slice_meta_json,omitempty"`
}

type setupRecipeIndex map[string]map[string][]setupRecipe

func normalizeRecipeEcosystem(raw string) string {
	eco := strings.ToLower(strings.TrimSpace(raw))
	if eco == "rubygems" {
		return "ruby"
	}
	return eco
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateSetupRecipe(r setupRecipe) error {
	if r.SchemaVersion != setupRecipeSchemaVersion {
		return fmt.Errorf("unsupported schema_version %q (expected %q)", r.SchemaVersion, setupRecipeSchemaVersion)
	}
	if !slices.Contains(setupRecipeEcosystems, r.Ecosystem) {
		return fmt.Errorf("unsupported ecosystem %q", r.Ecosystem)
	}
	if !recipeRepoRe.MatchString(r.ConsumerRepo) {
		return fmt.Errorf("invalid consumer_repo %q", r.ConsumerRepo)
	}
	owner, repo, _ := strings.Cut(r.ConsumerRepo, "/")
	if owner == "." || owner == ".." || repo == "." || repo == ".." {
		return fmt.Errorf("invalid consumer_repo %q", r.ConsumerRepo)
	}
	if !recipeSHARe.MatchString(r.PinnedSHA) {
		return fmt.Errorf("invalid pinned_sha %q (expected 40 lowercase hex chars)", r.PinnedSHA)
	}
	if len(r.UpstreamPackages) == 0 {
		return errors.New("upstream_packages must contain at least one package")
	}
	seenPkg := make(map[string]bool, len(r.UpstreamPackages))
	for _, pkg := range r.UpstreamPackages {
		if !recipePkgNameRe.MatchString(pkg) {
			return fmt.Errorf("invalid upstream package %q", pkg)
		}
		if seenPkg[pkg] {
			return fmt.Errorf("duplicate upstream package %q", pkg)
		}
		seenPkg[pkg] = true
	}
	if len(r.BaseImage) == 0 || len(r.BaseImage) > maxSetupRecipeImageLen ||
		!recipeImageRe.MatchString(r.BaseImage) ||
		strings.Contains(r.BaseImage, "..") || strings.Contains(r.BaseImage, "//") {
		return fmt.Errorf("unsafe base_image %q", r.BaseImage)
	}
	for _, pkg := range r.AptPackages {
		if !recipeAptPkgRe.MatchString(pkg) {
			return fmt.Errorf("unsafe apt package %q", pkg)
		}
	}
	for k, v := range r.Env {
		if !recipeEnvKeyRe.MatchString(k) {
			return fmt.Errorf("invalid env variable name %q", k)
		}
		if len(v) > maxSetupRecipeEnvValLen || hasControlChars(v) {
			return fmt.Errorf("unsafe env value for %q", k)
		}
	}
	for _, cmd := range r.SetupCmds {
		if strings.TrimSpace(cmd) == "" || len(cmd) > maxSetupRecipeCmdLen || hasControlChars(cmd) {
			return fmt.Errorf("invalid setup_cmds entry %q", cmd)
		}
	}
	if strings.TrimSpace(r.TestCmd) == "" || len(r.TestCmd) > maxSetupRecipeCmdLen || hasControlChars(r.TestCmd) {
		return fmt.Errorf("invalid test_cmd %q", r.TestCmd)
	}
	if len(r.GreenTests) == 0 {
		return errors.New("green_tests must contain at least one target")
	}
	for _, target := range r.GreenTests {
		if strings.TrimSpace(target) == "" || len(target) > maxSetupRecipeCmdLen || hasControlChars(target) {
			return fmt.Errorf("invalid green_tests entry %q", target)
		}
	}
	if len(r.SwapHooks) == 0 || !slices.Contains(setupRecipeSwapHooks, r.SwapHooks["strategy"]) {
		return fmt.Errorf("invalid swap_hooks strategy %q", r.SwapHooks["strategy"])
	}
	for k, v := range r.SwapHooks {
		if !recipeEnvKeyRe.MatchString(k) || len(v) > maxSetupRecipeCmdLen || hasControlChars(v) {
			return fmt.Errorf("invalid swap_hooks entry %q", k)
		}
	}
	if !recipeSHA256Re.MatchString(r.ImmutabilitySHA256) {
		return fmt.Errorf("invalid immutability_sha256 %q", r.ImmutabilitySHA256)
	}
	if !slices.Contains(setupRecipeAdmissions, r.AdmittedVia) {
		return fmt.Errorf("invalid admitted_via %q", r.AdmittedVia)
	}
	if r.BasePassCount <= 0 {
		return fmt.Errorf("base_pass_count must be positive (got %d)", r.BasePassCount)
	}
	if math.IsNaN(r.MedianRuntimeS) || math.IsInf(r.MedianRuntimeS, 0) || r.MedianRuntimeS < 0 {
		return fmt.Errorf("median_runtime_s must be finite and non-negative (got %v)", r.MedianRuntimeS)
	}
	if _, err := time.Parse(time.RFC3339, r.VerifiedAt); err != nil {
		return fmt.Errorf("invalid verified_at %q: %w", r.VerifiedAt, err)
	}
	return nil
}

func validateSetupRecipeBundle(bundle setupRecipeBundle, allowEmpty bool) error {
	if bundle.SchemaVersion != setupRecipeSchemaVersion {
		return fmt.Errorf("unsupported schema_version %q (expected %q)", bundle.SchemaVersion, setupRecipeSchemaVersion)
	}
	if bundle.ExportedAt != "" {
		if _, err := time.Parse(time.RFC3339, bundle.ExportedAt); err != nil {
			return fmt.Errorf("invalid exported_at %q: %w", bundle.ExportedAt, err)
		}
	}
	if !allowEmpty && len(bundle.Recipes) == 0 {
		return errors.New("bundle must contain at least one recipe")
	}
	seen := make(map[string]bool, len(bundle.Recipes))
	for i, r := range bundle.Recipes {
		if err := validateSetupRecipe(r); err != nil {
			return fmt.Errorf("recipe[%d] (%s %s): %w", i, r.Ecosystem, r.ConsumerRepo, err)
		}
		key := r.Ecosystem + "\x00" + strings.ToLower(r.ConsumerRepo) + "\x00" + r.PinnedSHA
		if seen[key] {
			return fmt.Errorf("duplicate recipe for %s %s@%s", r.Ecosystem, r.ConsumerRepo, r.PinnedSHA)
		}
		seen[key] = true
	}
	return nil
}

func parseSetupRecipeBundle(data []byte, allowEmpty bool) (setupRecipeBundle, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return setupRecipeBundle{}, fmt.Errorf("invalid JSON: %w", err)
	}
	if raw == nil {
		return setupRecipeBundle{}, errors.New("expected a JSON object")
	}

	var bundle setupRecipeBundle
	if _, hasRecipes := raw["recipes"]; hasRecipes {
		if err := json.Unmarshal(data, &bundle); err != nil {
			return setupRecipeBundle{}, fmt.Errorf("invalid recipe bundle: %w", err)
		}
		if bundle.Recipes == nil {
			return setupRecipeBundle{}, errors.New("recipes must be a JSON array")
		}
	} else {
		var single setupRecipe
		if err := json.Unmarshal(data, &single); err != nil {
			return setupRecipeBundle{}, fmt.Errorf("invalid recipe object: %w", err)
		}
		bundle = setupRecipeBundle{
			SchemaVersion: single.SchemaVersion,
			Recipes:       []setupRecipe{single},
		}
	}

	if err := validateSetupRecipeBundle(bundle, allowEmpty); err != nil {
		return setupRecipeBundle{}, err
	}
	return bundle, nil
}

func indexSetupRecipes(bundle setupRecipeBundle) setupRecipeIndex {
	idx := make(setupRecipeIndex)
	for _, r := range bundle.Recipes {
		ecoMap := idx[r.Ecosystem]
		if ecoMap == nil {
			ecoMap = make(map[string][]setupRecipe)
			idx[r.Ecosystem] = ecoMap
		}
		for _, pkg := range r.UpstreamPackages {
			ecoMap[pkg] = append(ecoMap[pkg], r)
		}
	}
	for _, ecoMap := range idx {
		for pkg, list := range ecoMap {
			sort.Slice(list, func(i, j int) bool {
				if list[i].VerifiedAt != list[j].VerifiedAt {
					return list[i].VerifiedAt > list[j].VerifiedAt
				}
				return list[i].ConsumerRepo < list[j].ConsumerRepo
			})
			ecoMap[pkg] = list
		}
	}
	return idx
}

func isSQLiteFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, 16)
	n, err := io.ReadFull(f, header)
	return err == nil && n == 16 && bytes.Equal(header, []byte("SQLite format 3\x00"))
}

const sqliteBaseRecipeColumns = `ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text,
  green_tests_json, swap_hook, test_cmd, env_json,
  base_pass_count, base_runtime_s, admitted_via, swap_proof_path, verified_at`

func buildSQLiteReadRecipesSQL(hasDigest, hasSliceMeta bool) string {
	cols := sqliteBaseRecipeColumns
	if hasDigest {
		cols += ", immutability_sha256"
	}
	if hasSliceMeta {
		cols += ", slice_meta_json"
	}
	return "SELECT " + cols + " FROM recipes ORDER BY ecosystem, repo, sha, upstream_pkg;"
}

const sqliteReadRecipesPy = `
import json, sqlite3, sys
uri = "file:" + sys.argv[1] + "?mode=ro"
con = sqlite3.connect(uri, uri=True)
con.row_factory = sqlite3.Row
cols = {r[1] for r in con.execute("PRAGMA table_info(recipes)")}
extra = ""
if "immutability_sha256" in cols:
    extra += ", immutability_sha256"
if "slice_meta_json" in cols:
    extra += ", slice_meta_json"
rows = con.execute(
    "SELECT ecosystem, repo, sha, upstream_pkg, image_tag, dockerfile_text, "
    "green_tests_json, swap_hook, test_cmd, env_json, base_pass_count, "
    "base_runtime_s, admitted_via, swap_proof_path, verified_at" + extra +
    " FROM recipes ORDER BY ecosystem, repo, sha, upstream_pkg"
).fetchall()
print(json.dumps([dict(r) for r in rows]))
`

func readSQLiteRecipeRows(ctx context.Context, dbPath string) ([]sqliteRecipeRow, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read sqlite database %q: %w", dbPath, err)
	}
	if !info.Mode().IsRegular() || !isSQLiteFile(absPath) {
		return nil, fmt.Errorf("%q is not a valid SQLite database", dbPath)
	}

	var out []byte
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		hasDigest := false
		hasSliceMeta := false
		pragmaCmd := exec.CommandContext(ctx, sqliteBin, "-readonly", "-json", absPath, "PRAGMA table_info(recipes);")
		if pragmaOut, pragmaErr := pragmaCmd.Output(); pragmaErr == nil {
			var cols []struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(bytes.TrimSpace(pragmaOut), &cols) == nil {
				for _, col := range cols {
					switch col.Name {
					case "immutability_sha256":
						hasDigest = true
					case "slice_meta_json":
						hasSliceMeta = true
					}
				}
			}
		}
		query := buildSQLiteReadRecipesSQL(hasDigest, hasSliceMeta)
		cmd := exec.CommandContext(ctx, sqliteBin, "-readonly", "-json", absPath, query)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if raw, runErr := cmd.Output(); runErr == nil {
			out = raw
		}
	}
	if len(out) == 0 {
		pyBin, lookErr := exec.LookPath("python3")
		if lookErr != nil {
			return nil, errors.New("reading SQLite requires sqlite3 (with -json) or python3 in PATH")
		}
		cmd := exec.CommandContext(ctx, pyBin, "-c", sqliteReadRecipesPy, absPath)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		raw, runErr := cmd.Output()
		if runErr != nil {
			return nil, fmt.Errorf("reading SQLite database failed: %s", strings.TrimSpace(stderr.String()))
		}
		out = raw
	}

	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var rows []sqliteRecipeRow
	if err := json.Unmarshal(trimmed, &rows); err != nil {
		return nil, fmt.Errorf("parsing SQLite recipe rows: %w", err)
	}
	return rows, nil
}

func resolveDockerfileWorkdir(current, rawArg string) (string, error) {
	arg := strings.TrimSpace(rawArg)
	if len(arg) >= 2 && arg[0] == '"' && arg[len(arg)-1] == '"' {
		arg = arg[1 : len(arg)-1]
	}
	if arg == "" || hasControlChars(arg) || strings.Contains(arg, "$") {
		return "", fmt.Errorf("unsupported WORKDIR %q", rawArg)
	}
	if strings.HasPrefix(arg, "/") {
		return path.Clean(arg), nil
	}
	base := current
	if base == "" {
		base = defaultConsumerWorkdir
	}
	return path.Clean(path.Join(base, arg)), nil
}

func shellQuoteArg(arg string) string {
	if arg == "" {
		return "''"
	}
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		isSafe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '/' || c == '+' || c == '-'
		if !isSafe {
			return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
	}
	return arg
}

func applyWorkdirToSetupCmd(workdir, cmd string) string {
	if workdir == "" || workdir == defaultConsumerWorkdir {
		return cmd
	}
	target := workdir
	if rel, ok := strings.CutPrefix(workdir, defaultConsumerWorkdir+"/"); ok {
		target = rel
	}
	prefix := "cd " + shellQuoteArg(target) + " && "
	if strings.Contains(cmd, ";") || strings.Contains(cmd, "||") {
		return prefix + "{ " + cmd + "; }"
	}
	return prefix + cmd
}

func validateExportedSetupCmd(cmd string) error {
	if len(cmd) > maxSetupRecipeCmdLen {
		return fmt.Errorf("setup command exceeds %d characters (%d chars)", maxSetupRecipeCmdLen, len(cmd))
	}
	if hasControlChars(cmd) {
		return errors.New("setup command contains control characters")
	}
	return nil
}

func parseDockerfileRecipe(dockerfile string) (baseImage string, aptPackages []string, setupCmds []string, err error) {
	aptPackages = []string{}
	setupCmds = []string{}
	seenApt := map[string]bool{}
	workdir := ""

	// Join backslash-continued lines first.
	rawLines := strings.Split(strings.ReplaceAll(dockerfile, "\r\n", "\n"), "\n")
	var logicalLines []string
	var buf strings.Builder
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if buf.Len() > 0 {
				logicalLines = append(logicalLines, strings.TrimSpace(buf.String()))
				buf.Reset()
			}
			continue
		}
		if strings.HasSuffix(trimmed, `\`) {
			buf.WriteString(strings.TrimSpace(strings.TrimSuffix(trimmed, `\`)))
			buf.WriteByte(' ')
			continue
		}
		buf.WriteString(trimmed)
		logicalLines = append(logicalLines, strings.TrimSpace(buf.String()))
		buf.Reset()
	}
	if buf.Len() > 0 {
		logicalLines = append(logicalLines, strings.TrimSpace(buf.String()))
	}

	for _, line := range logicalLines {
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "FROM ") && baseImage == "" {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				candidate := fields[1]
				if strings.HasPrefix(candidate, "--platform=") && len(fields) >= 3 {
					candidate = fields[2]
				}
				baseImage = candidate
			}
			continue
		}
		if strings.HasPrefix(upper, "WORKDIR ") {
			resolved, dirErr := resolveDockerfileWorkdir(workdir, line[len("WORKDIR "):])
			if dirErr != nil {
				return "", nil, nil, dirErr
			}
			workdir = resolved
			continue
		}
		if !strings.HasPrefix(upper, "RUN ") {
			continue
		}
		cmd := strings.TrimSpace(line[4:])
		if cmd == "" {
			continue
		}
		if strings.Contains(cmd, "apt-get install") {
			pkgs, remaining := splitAptAndSetupSegments(cmd)
			for _, pkg := range pkgs {
				if !seenApt[pkg] {
					seenApt[pkg] = true
					aptPackages = append(aptPackages, pkg)
				}
			}
			if remaining != "" {
				scoped := applyWorkdirToSetupCmd(workdir, remaining)
				if err := validateExportedSetupCmd(scoped); err != nil {
					return "", nil, nil, err
				}
				setupCmds = append(setupCmds, scoped)
			}
			continue
		}
		scoped := applyWorkdirToSetupCmd(workdir, cmd)
		if err := validateExportedSetupCmd(scoped); err != nil {
			return "", nil, nil, err
		}
		setupCmds = append(setupCmds, scoped)
	}
	return baseImage, aptPackages, setupCmds, nil
}

func splitAptAndSetupSegments(cmd string) (pkgs []string, remaining string) {
	segments := strings.Split(cmd, "&&")
	var kept []string
	for _, rawSeg := range segments {
		seg := strings.TrimSpace(rawSeg)
		if seg == "" {
			continue
		}
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		// Detect apt-get update or rm -rf /var/lib/apt/lists/* housekeeping.
		if isAptHousekeeping(fields) {
			continue
		}
		installIdx := -1
		for i, f := range fields {
			if f == "install" && i > 0 && strings.Contains(fields[i-1], "apt-get") {
				installIdx = i
				break
			}
		}
		if installIdx >= 0 {
			hasExtraShell := false
			for _, tok := range fields[installIdx+1:] {
				if tok == ";" || tok == "||" || tok == "|" {
					hasExtraShell = true
					break
				}
				if strings.HasPrefix(tok, "-") {
					continue
				}
				if recipeAptPkgRe.MatchString(tok) {
					pkgs = append(pkgs, tok)
				}
			}
			if hasExtraShell {
				kept = append(kept, seg)
			}
			continue
		}
		kept = append(kept, seg)
	}
	return pkgs, strings.Join(kept, " && ")
}

func isAptHousekeeping(fields []string) bool {
	if len(fields) >= 2 && strings.Contains(fields[0], "apt-get") && fields[1] == "update" {
		return true
	}
	if len(fields) >= 2 && fields[0] == "rm" {
		for _, f := range fields[1:] {
			if strings.Contains(f, "/var/lib/apt/lists") {
				return true
			}
		}
	}
	return false
}

func compactNonEmptyStrings(items []string) []string {
	var out []string
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseGreenTestsJSON(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var obj struct {
		GreenTargets []string `json:"green_targets"`
	}
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		if targets := compactNonEmptyStrings(obj.GreenTargets); len(targets) > 0 {
			return targets
		}
	}
	var arr []string
	if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
		if targets := compactNonEmptyStrings(arr); len(targets) > 0 {
			return targets
		}
	}
	return nil
}

func parseMicroSliceTestFiles(greenTestsJSON, sliceMetaJSON string) []string {
	if trimmed := strings.TrimSpace(greenTestsJSON); trimmed != "" {
		var obj struct {
			MicroSlice struct {
				TestFiles []string `json:"test_files"`
			} `json:"micro_slice"`
		}
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			if files := compactNonEmptyStrings(obj.MicroSlice.TestFiles); len(files) > 0 {
				return files
			}
		}
	}
	if trimmed := strings.TrimSpace(sliceMetaJSON); trimmed != "" {
		var meta struct {
			TestFiles []string `json:"test_files"`
		}
		if err := json.Unmarshal([]byte(trimmed), &meta); err == nil {
			if files := compactNonEmptyStrings(meta.TestFiles); len(files) > 0 {
				return files
			}
		}
	}
	return nil
}

func extractSQLiteRowGreenTargets(row sqliteRecipeRow) []string {
	if targets := parseGreenTestsJSON(row.GreenTestsJSON); len(targets) > 0 {
		return targets
	}
	if strings.TrimSpace(row.AdmittedVia) == "micro_slice" {
		return parseMicroSliceTestFiles(row.GreenTestsJSON, row.SliceMetaJSON)
	}
	return nil
}

func computeRecipeImmutabilitySHA256(eco, repo, sha, dockerfile, testCmd string, greenTests []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s",
		setupRecipeSchemaVersion, eco, strings.ToLower(repo), strings.ToLower(sha),
		dockerfile, testCmd, strings.Join(greenTests, "\x1f"))
	return hex.EncodeToString(h.Sum(nil))
}

func medianFloat64(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return math.Round(cp[mid]*1000) / 1000
	}
	return math.Round(((cp[mid-1]+cp[mid])/2)*1000) / 1000
}

func ensureCompatibleMergedRecipe(existing, candidate setupRecipe) error {
	switch {
	case existing.BaseImage != candidate.BaseImage:
		return fmt.Errorf("conflicting base_image (%q vs %q)", existing.BaseImage, candidate.BaseImage)
	case !slices.Equal(existing.AptPackages, candidate.AptPackages):
		return errors.New("conflicting apt_packages")
	case !slices.Equal(existing.SetupCmds, candidate.SetupCmds):
		return errors.New("conflicting setup_cmds")
	case !maps.Equal(existing.Env, candidate.Env):
		return errors.New("conflicting env")
	case existing.TestCmd != candidate.TestCmd:
		return fmt.Errorf("conflicting test_cmd (%q vs %q)", existing.TestCmd, candidate.TestCmd)
	case !maps.Equal(existing.SwapHooks, candidate.SwapHooks):
		return errors.New("conflicting swap_hooks")
	case existing.ImmutabilitySHA256 != candidate.ImmutabilitySHA256:
		return errors.New("conflicting immutability_sha256")
	default:
		return nil
	}
}

func parseSQLiteVerifiedAt(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("missing verified_at timestamp")
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid verified_at timestamp %q", trimmed)
}

func exportRecipesFromSQLite(ctx context.Context, dbPath, ecosystemFilter string) (setupRecipeBundle, error) {
	rows, err := readSQLiteRecipeRows(ctx, dbPath)
	if err != nil {
		return setupRecipeBundle{}, err
	}
	if ecosystemFilter != "" {
		ecosystemFilter = normalizeRecipeEcosystem(ecosystemFilter)
		if !slices.Contains(setupRecipeEcosystems, ecosystemFilter) {
			return setupRecipeBundle{}, fmt.Errorf("unsupported ecosystem %q", ecosystemFilter)
		}
	}

	type groupAcc struct {
		recipe     setupRecipe
		upstreams  map[string]bool
		greens     map[string]bool
		runtimes   []float64
		dockerfile string
		verifiedAt time.Time
	}
	order := []string{}
	groups := map[string]*groupAcc{}

	for _, row := range rows {
		eco := normalizeRecipeEcosystem(row.Ecosystem)
		if ecosystemFilter != "" && eco != ecosystemFilter {
			continue
		}
		repo := strings.TrimSpace(row.Repo)
		sha := strings.ToLower(strings.TrimSpace(row.SHA))
		key := eco + "\x00" + strings.ToLower(repo) + "\x00" + sha

		baseImage, aptPkgs, setupCmds, err := parseDockerfileRecipe(row.DockerfileText)
		if err != nil {
			return setupRecipeBundle{}, fmt.Errorf("recipe %s %s@%s: %w", eco, repo, sha, err)
		}
		if baseImage == "" {
			baseImage = strings.TrimSpace(row.ImageTag)
		}
		envMap := map[string]string{}
		if strings.TrimSpace(row.EnvJSON) != "" {
			_ = json.Unmarshal([]byte(row.EnvJSON), &envMap)
		}
		greenTargets := extractSQLiteRowGreenTargets(row)
		swapHooks := map[string]string{"strategy": strings.TrimSpace(row.SwapHook)}
		if p := strings.TrimSpace(row.SwapProofPath); p != "" {
			swapHooks["proof_path"] = p
		}
		verifiedTime, err := parseSQLiteVerifiedAt(row.VerifiedAt)
		if err != nil {
			return setupRecipeBundle{}, fmt.Errorf("recipe %s %s@%s: %w", eco, repo, sha, err)
		}
		verifiedAt := verifiedTime.Format(time.RFC3339)

		candidate := setupRecipe{
			SchemaVersion:      setupRecipeSchemaVersion,
			Ecosystem:          eco,
			ConsumerRepo:       repo,
			PinnedSHA:          sha,
			BaseImage:          baseImage,
			AptPackages:        aptPkgs,
			Env:                envMap,
			SetupCmds:          setupCmds,
			TestCmd:            strings.TrimSpace(row.TestCmd),
			SwapHooks:          swapHooks,
			ImmutabilitySHA256: strings.ToLower(strings.TrimSpace(row.ImmutabilitySHA256)),
			AdmittedVia:        strings.TrimSpace(row.AdmittedVia),
			BasePassCount:      row.BasePassCount,
			VerifiedAt:         verifiedAt,
		}

		acc, exists := groups[key]
		if !exists {
			order = append(order, key)
			acc = &groupAcc{
				recipe:     candidate,
				upstreams:  map[string]bool{},
				greens:     map[string]bool{},
				dockerfile: row.DockerfileText,
				verifiedAt: verifiedTime,
			}
			groups[key] = acc
		} else if err := ensureCompatibleMergedRecipe(acc.recipe, candidate); err != nil {
			return setupRecipeBundle{}, fmt.Errorf("incompatible rows for %s %s@%s: %w", eco, repo, sha, err)
		}
		if pkg := strings.TrimSpace(row.UpstreamPkg); pkg != "" {
			acc.upstreams[pkg] = true
		}
		for _, gt := range greenTargets {
			if gt = strings.TrimSpace(gt); gt != "" && !acc.greens[gt] {
				acc.greens[gt] = true
				acc.recipe.GreenTests = append(acc.recipe.GreenTests, gt)
			}
		}
		acc.runtimes = append(acc.runtimes, row.BaseRuntimeS)
		if row.BasePassCount > acc.recipe.BasePassCount {
			acc.recipe.BasePassCount = row.BasePassCount
		}
		if verifiedTime.After(acc.verifiedAt) {
			acc.verifiedAt = verifiedTime
			acc.recipe.VerifiedAt = verifiedAt
		}
	}

	recipes := make([]setupRecipe, 0, len(order))
	for _, key := range order {
		acc := groups[key]
		upstreams := make([]string, 0, len(acc.upstreams))
		for pkg := range acc.upstreams {
			upstreams = append(upstreams, pkg)
		}
		sort.Strings(upstreams)
		acc.recipe.UpstreamPackages = upstreams
		sort.Strings(acc.recipe.GreenTests)
		acc.recipe.MedianRuntimeS = medianFloat64(acc.runtimes)
		if !recipeSHA256Re.MatchString(acc.recipe.ImmutabilitySHA256) {
			acc.recipe.ImmutabilitySHA256 = computeRecipeImmutabilitySHA256(
				acc.recipe.Ecosystem,
				acc.recipe.ConsumerRepo,
				acc.recipe.PinnedSHA,
				acc.dockerfile,
				acc.recipe.TestCmd,
				acc.recipe.GreenTests,
			)
		}
		recipes = append(recipes, acc.recipe)
	}

	bundle := setupRecipeBundle{
		SchemaVersion: setupRecipeSchemaVersion,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Recipes:       recipes,
	}
	if err := validateSetupRecipeBundle(bundle, true); err != nil {
		return setupRecipeBundle{}, fmt.Errorf("exported bundle failed schema validation: %w", err)
	}
	return bundle, nil
}

func lookupSetupRecipes(ctx context.Context, client *http.Client, ecosystem, pkg, registry string) (setupRecipeBundle, error) {
	eco := normalizeRecipeEcosystem(ecosystem)
	if !slices.Contains(setupRecipeEcosystems, eco) {
		return setupRecipeBundle{}, fmt.Errorf("unsupported ecosystem %q (choose npm, python, go, rust or ruby)", ecosystem)
	}
	pkg = strings.TrimSpace(pkg)
	if !recipePkgNameRe.MatchString(pkg) {
		return setupRecipeBundle{}, errors.New("--package is required")
	}

	if registry == "" {
		origin, err := cliOrigin()
		if err != nil {
			return setupRecipeBundle{}, err
		}
		registry = origin
	}

	if strings.HasPrefix(registry, "http://") || strings.HasPrefix(registry, "https://") {
		base, err := parseServiceURL(registry, true)
		if err != nil {
			return setupRecipeBundle{}, err
		}
		q := url.Values{"ecosystem": {eco}, "package": {pkg}}
		resp, err := request(ctx, client, "GET", base+"/api/setup_recipes?"+q.Encode(), "", nil)
		if err != nil {
			return setupRecipeBundle{}, err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxSetupRecipeFileBytes+1))
		if err != nil || len(data) > maxSetupRecipeFileBytes {
			return setupRecipeBundle{}, errors.New("invalid setup recipe response")
		}
		return parseSetupRecipeBundle(data, true)
	}

	var bundle setupRecipeBundle
	var err error
	if isSQLiteFile(registry) {
		bundle, err = exportRecipesFromSQLite(ctx, registry, eco)
	} else {
		var data []byte
		data, err = readBoundedFile(registry, maxSetupRecipeFileBytes)
		if err == nil {
			bundle, err = parseSetupRecipeBundle(data, true)
		}
	}
	if err != nil {
		return setupRecipeBundle{}, err
	}

	idx := indexSetupRecipes(bundle)
	matches := idx[eco][pkg]
	if matches == nil {
		matches = []setupRecipe{}
	}
	return setupRecipeBundle{
		SchemaVersion: setupRecipeSchemaVersion,
		ExportedAt:    bundle.ExportedAt,
		Recipes:       matches,
	}, nil
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file %q exceeds %d byte limit", path, limit)
	}
	return data, nil
}

const recipeUsage = `Usage:
  commitkin recipe validate <file.json> [--human]
  commitkin recipe export --db <registry.sqlite> [--out <bundle.json>] [--ecosystem <eco>] [--human]
  commitkin recipe lookup --ecosystem <eco> --package <pkg> [--registry <file_or_url>] [--human]`

func runRecipe(ctx context.Context, client *http.Client, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(recipeUsage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}

	switch args[0] {
	case "validate":
		return runRecipeValidate(args[1:])
	case "export":
		return runRecipeExport(ctx, args[1:])
	case "lookup":
		return runRecipeLookup(ctx, client, args[1:])
	default:
		fmt.Fprintln(os.Stderr, recipeUsage)
		return 2
	}
}

func runRecipeValidate(args []string) int {
	fs := flag.NewFlagSet("recipe validate", flag.ContinueOnError)
	human := fs.Bool("human", false, "show a readable validation summary")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin recipe validate [--human] <file.json>")
		fmt.Fprintln(fs.Output(), "Validate a portable commitkin.setup_recipe.v1 bundle or single recipe JSON file.")
		fs.PrintDefaults()
	}
	var positional []string
	var flagArgs []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
		} else {
			positional = append(positional, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(positional) != 1 || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	path := positional[0]
	data, err := readBoundedFile(path, maxSetupRecipeFileBytes)
	var bundle setupRecipeBundle
	if err == nil {
		bundle, err = parseSetupRecipeBundle(data, false)
	}
	if err != nil {
		if *human {
			fmt.Fprintf(os.Stderr, "invalid setup recipe bundle: %v\n", err)
		} else {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_version": setupRecipeSchemaVersion,
				"valid":          false,
				"error":          err.Error(),
			})
		}
		return 2
	}
	if *human {
		fmt.Printf("Valid %s bundle (%d recipe(s))\n", bundle.SchemaVersion, len(bundle.Recipes))
		for _, r := range bundle.Recipes {
			fmt.Printf("  [%s] %s@%s -> %s (%d tests, %.1fs offline)\n",
				r.Ecosystem, r.ConsumerRepo, r.PinnedSHA[:7], strings.Join(r.UpstreamPackages, ", "),
				r.BasePassCount, r.MedianRuntimeS)
		}
		return 0
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"schema_version": bundle.SchemaVersion,
		"valid":          true,
		"recipe_count":   len(bundle.Recipes),
	})
	return 0
}

func runRecipeExport(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("recipe export", flag.ContinueOnError)
	dbPath := fs.String("db", "", "path to local SQLite registry.sqlite")
	outPath := fs.String("out", "", "output bundle JSON path (writes to stdout when omitted)")
	eco := fs.String("ecosystem", "", "optional ecosystem filter (npm, python, go, rust, ruby)")
	human := fs.Bool("human", false, "print a readable summary after writing --out")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin recipe export --db <registry.sqlite> [--out <bundle.json>] [--ecosystem <eco>] [--human]")
		fmt.Fprintln(fs.Output(), "Export verified entries from a local SQLite Setup Registry into portable commitkin.setup_recipe.v1 JSON.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *dbPath == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}

	bundle, err := exportRecipesFromSQLite(ctx, *dbPath, *eco)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	encoded, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	encoded = append(encoded, '\n')

	if *outPath != "" && *outPath != "-" {
		if err := os.MkdirAll(filepath.Dir(*outPath), 0755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := os.WriteFile(*outPath, encoded, 0644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if *human {
			fmt.Printf("Exported %d verified recipe(s) to %s (%s)\n", len(bundle.Recipes), *outPath, bundle.SchemaVersion)
		} else {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_version": bundle.SchemaVersion,
				"output":         *outPath,
				"recipe_count":   len(bundle.Recipes),
			})
		}
		return 0
	}

	_, err = os.Stdout.Write(encoded)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}

func runRecipeLookup(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("recipe lookup", flag.ContinueOnError)
	eco := fs.String("ecosystem", "", "package ecosystem (npm, python, go, rust, ruby)")
	pkg := fs.String("package", "", "upstream package name")
	registry := fs.String("registry", "", "local bundle JSON, local registry.sqlite, or Commitkin service URL")
	human := fs.Bool("human", false, "show a readable summary")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin recipe lookup --ecosystem <eco> --package <pkg> [--registry <file_or_url>] [--human]")
		fmt.Fprintln(fs.Output(), "Find verified setup recipes covering an upstream package.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *eco == "" || *pkg == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}

	bundle, err := lookupSetupRecipes(ctx, client, *eco, *pkg, *registry)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *human {
		if len(bundle.Recipes) == 0 {
			fmt.Printf("No verified setup recipes found for %s package %s\n", normalizeRecipeEcosystem(*eco), *pkg)
			return 0
		}
		fmt.Printf("Found %d verified setup recipe(s) for %s package %s:\n", len(bundle.Recipes), normalizeRecipeEcosystem(*eco), *pkg)
		for _, r := range bundle.Recipes {
			fmt.Printf("  %s@%s (%s, %d passing tests, %.1fs offline, image %s)\n",
				r.ConsumerRepo, r.PinnedSHA[:7], r.AdmittedVia, r.BasePassCount, r.MedianRuntimeS, r.BaseImage)
		}
		return 0
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(bundle); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}
