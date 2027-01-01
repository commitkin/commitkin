package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

const provenanceFileName = "PROVENANCE.json"

type provenanceFileRecord struct {
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	ReuseStatus string `json:"reuse_status"` // "byte_identical", "import_only", "behavior_edit", "rewrite"
	PatchNote   string `json:"patch_note,omitempty"`
}

type ecosystemProvenance struct {
	Version        int                    `json:"version"`
	Ecosystem      string                 `json:"ecosystem"`
	Adapter        string                 `json:"adapter"`
	SourceRepo     string                 `json:"source_repo"`
	PinnedCommit   string                 `json:"pinned_commit"`
	ProducerRepo   string                 `json:"producer_repo"`
	License        string                 `json:"license,omitempty"`
	ActiveSuites   []string               `json:"active_suites"`
	BulkSuites     []string               `json:"bulk_suites"`
	DisabledSuites []string               `json:"disabled_suites,omitempty"`
	Files          []provenanceFileRecord `json:"files"`
}

type snapshotResult struct {
	Version       int                 `json:"version"`
	Command       string              `json:"command"`
	OutputDir     string              `json:"output_dir"`
	Provenance    ecosystemProvenance `json:"provenance"`
	Added         []string            `json:"added,omitempty"`
	Updated       []string            `json:"updated,omitempty"`
	Preserved     []string            `json:"preserved_local_edits,omitempty"`
	Removed       []string            `json:"removed,omitempty"`
	ByteIdentical int                 `json:"byte_identical_count"`
}

func executeEcosystemSnapshotCLI(ctx context.Context, _ *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem snapshot", flag.ContinueOnError)
	adapter := fs.String("adapter", "", "ecosystem adapter: svelte, vitest, vite, vue, nuxt")
	pin := fs.String("pin", "", "pinned source commit SHA")
	outDir := fs.String("out", "", "output snapshot directory (required)")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "JSON output")

	ordered, pos := splitFlagsAndPositionals(args, map[string]bool{"adapter": true, "pin": true, "out": true})
	if err := fs.Parse(ordered); err != nil {
		return 2
	}
	if len(pos) != 1 || strings.TrimSpace(*outDir) == "" {
		fmt.Fprintln(os.Stderr, "usage: commitkin ecosystem snapshot <owner/repo | dir> --adapter <name> --out <dir> [--pin SHA]")
		return 2
	}

	res, err := exportEcosystemSnapshot(ctx, pos[0], *adapter, *pin, *outDir, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Exported self-contained snapshot to %s\n", res.OutputDir)
		fmt.Printf("  Source:         %s @ %s\n", res.Provenance.SourceRepo, shortSHA(res.Provenance.PinnedCommit))
		fmt.Printf("  Adapter:        %s (%s)\n", res.Provenance.Adapter, res.Provenance.ProducerRepo)
		fmt.Printf("  Active suites:  %d (%d bulk, %d disabled excluded)\n",
			len(res.Provenance.ActiveSuites), len(res.Provenance.BulkSuites), len(res.Provenance.DisabledSuites))
		fmt.Printf("  Byte-identical: %d / %d vendored file(s)\n", res.ByteIdentical, len(res.Provenance.Files))
		return 0
	}
	printEcosystemJSON(res)
	return 0
}

func executeEcosystemRefreshCLI(ctx context.Context, _ *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem refresh", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to ecosystem.yml")
	sourceOverride := fs.String("source", "", "optional local dir or owner/repo override")
	toRef := fs.String("to", "", "target commit SHA or branch to refresh to")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, resolvedPath, _, err := loadEcosystemConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	snapDir := filepath.Dir(resolvedPath)
	provData, err := os.ReadFile(filepath.Join(snapDir, provenanceFileName))
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s: %v\n", provenanceFileName, err)
		return 2
	}
	var prov ecosystemProvenance
	if err := json.Unmarshal(provData, &prov); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	source := *sourceOverride
	if source == "" {
		source = prov.SourceRepo
	}
	res, err := exportEcosystemSnapshot(ctx, source, cfg.Adapter, *toRef, snapDir, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Refreshed %s (%s -> %s)\n", snapDir, shortSHA(prov.PinnedCommit), shortSHA(res.Provenance.PinnedCommit))
		fmt.Printf("  Added:     %d\n  Updated:   %d\n  Preserved: %d (local edits kept)\n  Removed:   %d\n",
			len(res.Added), len(res.Updated), len(res.Preserved), len(res.Removed))
		if len(res.Preserved) > 0 {
			fmt.Println("  Preserved local files:", strings.Join(res.Preserved, ", "))
		}
		return 0
	}
	printEcosystemJSON(res)
	return 0
}

type adapterMetadataDefaults struct {
	producerRepo   string
	defaultBranch  string
	defaultRuntime string
	defaultTimeout int
}

func defaultsForAdapter(adapter string) (adapterMetadataDefaults, error) {
	switch adapter {
	case "svelte":
		return adapterMetadataDefaults{"sveltejs/svelte", "main", "26", 30}, nil
	case "vitest":
		return adapterMetadataDefaults{"vitest-dev/vitest", "main", "22", 60}, nil
	case "vite":
		return adapterMetadataDefaults{"vitejs/vite", "main", "26", 30}, nil
	case "vue":
		return adapterMetadataDefaults{"vuejs/core", "main", "24", 60}, nil
	case "nuxt":
		return adapterMetadataDefaults{"nuxt/nuxt", "4.x", "24", 30}, nil
	default:
		return adapterMetadataDefaults{}, fmt.Errorf("unknown adapter %q", adapter)
	}
}

// exportEcosystemSnapshot copies original byte-identical tests/*.ts, builds/*.ts,
// and LICENSE files from a pinned upstream *-ecosystem-ci repository into a
// self-contained producer-owned directory with PROVENANCE.json and minimal ecosystem.yml.
// In refresh mode, any locally modified file (whose hash differs from previous PROVENANCE.json)
// is preserved intact rather than overwritten!
func exportEcosystemSnapshot(ctx context.Context, source, adapter, pin, outDir string, isRefresh bool) (snapshotResult, error) {
	var srcDir, resolvedSHA, sourceRepo string
	if dirExists(source) {
		abs, err := filepath.Abs(source)
		if err != nil {
			return snapshotResult{}, err
		}
		srcDir = abs
		resolvedSHA = gitHeadSHA(ctx, srcDir)
		sourceRepo = inferSourceRepoFromDir(ctx, srcDir, adapter)
	} else if validRepo(source) {
		tmp, err := os.MkdirTemp("", "commitkin-snap-*")
		if err != nil {
			return snapshotResult{}, err
		}
		defer os.RemoveAll(tmp)
		srcDir = filepath.Join(tmp, "repo")
		sha, err := checkoutGitRepo(ctx, source, "main", pin, srcDir, true)
		if err != nil {
			return snapshotResult{}, err
		}
		resolvedSHA = sha
		sourceRepo = source
	} else {
		return snapshotResult{}, fmt.Errorf("expected local dir or owner/repo, got %q", source)
	}

	if adapter == "" {
		adapter = inferAdapterFromSource(sourceRepo, srcDir)
	}
	meta, err := defaultsForAdapter(adapter)
	if err != nil {
		return snapshotResult{}, err
	}

	// Derive exact active suite inventory from .github/workflows/ecosystem-ci-selected.yml!
	selectedSuites, bulkSuites, disabledSuites, wfInfo, err := parsePinnedWorkflowInventory(srcDir, adapter)
	if err != nil {
		return snapshotResult{}, err
	}

	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return snapshotResult{}, err
	}
	if err := os.MkdirAll(filepath.Join(absOut, "tests"), 0755); err != nil {
		return snapshotResult{}, err
	}

	// Load prior provenance for 3-way local-edit preservation during refresh.
	priorHashes := map[string]string{}
	if isRefresh {
		if data, err := os.ReadFile(filepath.Join(absOut, provenanceFileName)); err == nil {
			var prev ecosystemProvenance
			if json.Unmarshal(data, &prev) == nil {
				for _, f := range prev.Files {
					priorHashes[f.Path] = f.SHA256
				}
			}
		}
	}

	res := snapshotResult{
		Version:   1,
		Command:   "ecosystem snapshot",
		OutputDir: absOut,
	}
	if isRefresh {
		res.Command = "ecosystem refresh"
	}

	// Collect exact list of files to vendor byte-identically:
	// 1) Active tests/<suite>.ts
	// 2) All builds/*.ts (excluding _*)
	// 3) LICENSE / NOTICE files
	var filesToCopy []string
	for _, suite := range selectedSuites {
		rel := filepath.ToSlash(filepath.Join("tests", suite+".ts"))
		if !fileExists(filepath.Join(srcDir, filepath.FromSlash(rel))) {
			return snapshotResult{}, fmt.Errorf("selected suite %q missing file %s in %s", suite, rel, srcDir)
		}
		filesToCopy = append(filesToCopy, rel)
	}
	if entries, err := os.ReadDir(filepath.Join(srcDir, "builds")); err == nil {
		for _, ent := range entries {
			if !ent.IsDir() && !strings.HasPrefix(ent.Name(), "_") && strings.HasSuffix(ent.Name(), ".ts") {
				filesToCopy = append(filesToCopy, filepath.ToSlash(filepath.Join("builds", ent.Name())))
			}
		}
	}
	licenseName := ""
	for _, cand := range []string{"LICENSE", "LICENSE.md", "NOTICE"} {
		if fileExists(filepath.Join(srcDir, cand)) {
			filesToCopy = append(filesToCopy, cand)
			if licenseName == "" && strings.HasPrefix(cand, "LICENSE") {
				licenseName = cand
			}
		}
	}
	slices.Sort(filesToCopy)

	var provFiles []provenanceFileRecord
	for _, rel := range filesToCopy {
		srcPath := filepath.Join(srcDir, filepath.FromSlash(rel))
		dstPath := filepath.Join(absOut, filepath.FromSlash(rel))
		srcBytes, err := os.ReadFile(srcPath)
		if err != nil {
			return snapshotResult{}, err
		}
		srcSum := sha256Hex(srcBytes)

		if isRefresh && fileExists(dstPath) {
			curBytes, _ := os.ReadFile(dstPath)
			curSum := sha256Hex(curBytes)
			if prevSum, hadPrev := priorHashes[rel]; hadPrev && curSum != prevSum {
				// Maintainer modified this file locally -> preserve local edit!
				res.Preserved = append(res.Preserved, rel)
				provFiles = append(provFiles, provenanceFileRecord{
					Path:        rel,
					SHA256:      curSum,
					ReuseStatus: "behavior_edit",
					PatchNote:   "local modification preserved during refresh",
				})
				continue
			}
			if curSum != srcSum {
				res.Updated = append(res.Updated, rel)
			}
		} else {
			res.Added = append(res.Added, rel)
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0755); err != nil {
			return snapshotResult{}, err
		}
		if err := os.WriteFile(dstPath, srcBytes, 0644); err != nil {
			return snapshotResult{}, err
		}
		provFiles = append(provFiles, provenanceFileRecord{
			Path:        rel,
			SHA256:      srcSum,
			ReuseStatus: "byte_identical",
		})
		res.ByteIdentical++
	}

	bulkSet := map[string]bool{}
	for _, b := range bulkSuites {
		bulkSet[b] = true
	}

	suitesCfg := map[string]ecosystemSuiteConfig{}
	for _, suite := range selectedSuites {
		sc := ecosystemSuiteConfig{}
		if rt, ok := wfInfo.suiteRuntimes[suite]; ok && rt != wfInfo.defaultRuntime {
			sc.Runtime = rt
		}
		if to, ok := wfInfo.suiteTimeouts[suite]; ok && to != wfInfo.defaultTimeout {
			sc.TimeoutMinutes = to
		}
		if !bulkSet[suite] {
			f := false
			sc.Bulk = &f
		}
		if reason, ok := wfInfo.expectedFailures[suite]; ok {
			sc.ExpectedFailureReason = reason
		}
		suitesCfg[suite] = sc
	}

	defaultRuntime := wfInfo.defaultRuntime
	if defaultRuntime == "" {
		defaultRuntime = meta.defaultRuntime
	}
	defaultTimeout := wfInfo.defaultTimeout
	if defaultTimeout <= 0 {
		defaultTimeout = meta.defaultTimeout
	}

	cfg := ecosystemConfig{
		Version:   1,
		Kind:      "ecosystem",
		Name:      adapter,
		Adapter:   adapter,
		SuitesDir: "tests",
		BuildsDir: "builds",
		Producer: ecosystemProducerConfig{
			Repo:          meta.producerRepo,
			Ecosystem:     "npm",
			DefaultBranch: meta.defaultBranch,
		},
		Defaults: ecosystemDefaults{
			OS:             "ubuntu-24.04",
			Runtime:        defaultRuntime,
			TimeoutMinutes: defaultTimeout,
			Memory:         "8g",
			ShmSize:        "2g",
			PidsLimit:      2048,
			Mode:           "single",
			Env: map[string]string{
				"CI":                         "true",
				"TURBO_TELEMETRY_DISABLED":   "1",
				"DO_NOT_TRACK":               "1",
				"NODE_OPTIONS":               "--max-old-space-size=6144",
				"COREPACK_DEFAULT_TO_LATEST": "0",
				"COREPACK_ENABLE_AUTO_PIN":   "0",
				"COREPACK_ENABLE_STRICT":     "1",
			},
		},
		Schedules: wfInfo.schedules,
		Notifications: &ecosystemNotificationsConfig{
			Discord: &ecosystemDiscordConfig{
				WebhookURLEnv: "DISCORD_WEBHOOK_URL",
				Username:      fmt.Sprintf("commitkin-ecosystem-ci (%s)", adapter),
			},
		},
		Suites:         suitesCfg,
		DisabledSuites: disabledSuites,
	}
	if adapter == "vue" {
		cfg.Defaults.Env["COREPACK_ENABLE_STRICT"] = "0"
	}

	cfgBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return snapshotResult{}, err
	}
	if err := os.WriteFile(filepath.Join(absOut, ecosystemConfigFile), cfgBytes, 0644); err != nil {
		return snapshotResult{}, err
	}

	prov := ecosystemProvenance{
		Version:        1,
		Ecosystem:      adapter,
		Adapter:        adapter,
		SourceRepo:     sourceRepo,
		PinnedCommit:   resolvedSHA,
		ProducerRepo:   meta.producerRepo,
		License:        licenseName,
		ActiveSuites:   selectedSuites,
		BulkSuites:     bulkSuites,
		DisabledSuites: disabledSuites,
		Files:          provFiles,
	}
	provBytes, err := json.MarshalIndent(prov, "", "  ")
	if err != nil {
		return snapshotResult{}, err
	}
	if err := os.WriteFile(filepath.Join(absOut, provenanceFileName), append(provBytes, '\n'), 0644); err != nil {
		return snapshotResult{}, err
	}

	res.Provenance = prov
	return res, nil
}

type parsedWorkflowMeta struct {
	defaultRuntime   string
	defaultTimeout   int
	suiteRuntimes    map[string]string
	suiteTimeouts    map[string]int
	schedules        []ecosystemScheduleConfig
	expectedFailures map[string]string
}

func parsePinnedWorkflowInventory(srcDir, adapter string) (selected, bulk, disabled []string, meta parsedWorkflowMeta, err error) {
	meta = parsedWorkflowMeta{
		suiteRuntimes:    map[string]string{},
		suiteTimeouts:    map[string]int{},
		expectedFailures: map[string]string{},
	}

	selPath := filepath.Join(srcDir, ".github", "workflows", "ecosystem-ci-selected.yml")
	selBytes, rerr := os.ReadFile(selPath)
	if rerr != nil {
		return nil, nil, nil, meta, fmt.Errorf("read %s: %w", selPath, rerr)
	}
	var selDoc map[string]any
	if err := yaml.Unmarshal(selBytes, &selDoc); err != nil {
		return nil, nil, nil, meta, fmt.Errorf("parse %s: %w", selPath, err)
	}
	selected = extractSuiteOptionsFromWorkflow(selDoc)
	if len(selected) == 0 {
		return nil, nil, nil, meta, errors.New("no suite options found in ecosystem-ci-selected.yml")
	}
	slices.Sort(selected)

	// Extract bulk matrix from ecosystem-ci.yml (defaults to all selected if dynamic plan like Nuxt).
	bulkPath := filepath.Join(srcDir, ".github", "workflows", "ecosystem-ci.yml")
	if bulkBytes, berr := os.ReadFile(bulkPath); berr == nil {
		var bulkDoc map[string]any
		if yaml.Unmarshal(bulkBytes, &bulkDoc) == nil {
			bulk = extractBulkMatrixFromWorkflow(bulkDoc)
			meta.schedules = extractSchedulesFromWorkflow(bulkDoc, adapter)
		}
		parseWorkflowHintsFromText(string(bulkBytes), &meta)
	}
	parseWorkflowHintsFromText(string(selBytes), &meta)

	if len(bulk) == 0 {
		bulk = slices.Clone(selected)
	}
	slices.Sort(bulk)

	// Record disabled tests/*.ts files outside the active selected set separately.
	selSet := map[string]bool{}
	for _, s := range selected {
		selSet[s] = true
	}
	if entries, rerr := os.ReadDir(filepath.Join(srcDir, "tests")); rerr == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".ts") {
				continue
			}
			id := strings.TrimSuffix(ent.Name(), ".ts")
			if !selSet[id] {
				disabled = append(disabled, id)
			}
		}
	}
	slices.Sort(disabled)

	// Check Vite Rolldown workflow schedule if present.
	rdPath := filepath.Join(srcDir, ".github", "workflows", "ecosystem-ci-rolldown.yml")
	if rdBytes, err := os.ReadFile(rdPath); err == nil {
		var rdDoc map[string]any
		if yaml.Unmarshal(rdBytes, &rdDoc) == nil {
			for _, sc := range extractSchedulesFromWorkflow(rdDoc, adapter) {
				sc.Name = "rolldown-preview"
				sc.RolldownRef = "main"
				meta.schedules = append(meta.schedules, sc)
			}
		}
	}

	return selected, bulk, disabled, meta, nil
}

func extractSuiteOptionsFromWorkflow(doc map[string]any) []string {
	onBlock, _ := doc["on"].(map[string]any)
	if onBlock == nil {
		return nil
	}
	wd, _ := onBlock["workflow_dispatch"].(map[string]any)
	inputs, _ := wd["inputs"].(map[string]any)
	suiteInput, _ := inputs["suite"].(map[string]any)
	opts, _ := suiteInput["options"].([]any)
	var out []string
	for _, o := range opts {
		if s, ok := o.(string); ok && s != "" && s != "-" {
			out = append(out, s)
		}
	}
	return out
}

func extractBulkMatrixFromWorkflow(doc map[string]any) []string {
	jobs, _ := doc["jobs"].(map[string]any)
	for _, rawJob := range jobs {
		job, _ := rawJob.(map[string]any)
		strat, _ := job["strategy"].(map[string]any)
		matrix, _ := strat["matrix"].(map[string]any)
		rawSuites, ok := matrix["suite"].([]any)
		if !ok {
			continue
		}
		var out []string
		for _, item := range rawSuites {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func extractSchedulesFromWorkflow(doc map[string]any, adapter string) []ecosystemScheduleConfig {
	onBlock, _ := doc["on"].(map[string]any)
	rawScheds, _ := onBlock["schedule"].([]any)
	var out []ecosystemScheduleConfig
	for i, item := range rawScheds {
		m, _ := item.(map[string]any)
		cron, _ := m["cron"].(string)
		if cron == "" {
			continue
		}
		sc := ecosystemScheduleConfig{
			Name:     fmt.Sprintf("schedule-%d", i+1),
			Cron:     cron,
			Timezone: "UTC",
			Enabled:  true,
			Mode:     "single",
		}
		if adapter == "nuxt" {
			if strings.Contains(cron, " 7 ") {
				sc.Name = "nuxt-5-main"
				sc.Branch = "main"
			} else {
				sc.Name = "nuxt-4"
				sc.Branch = "4.x"
			}
		} else {
			sc.Name = "default"
			sc.Branch = "main"
		}
		out = append(out, sc)
	}
	return out
}

func parseWorkflowHintsFromText(text string, meta *parsedWorkflowMeta) {
	nodeCondRe := regexp.MustCompile(`contains\(fromJSON\('(\[[^\]]+\])'\)[^&]+&&\s*'\^?(\d+)'\s*\|\|\s*'\^?(\d+)'`)
	if m := nodeCondRe.FindStringSubmatch(text); len(m) == 4 {
		meta.defaultRuntime = m[3]
		var list []string
		if json.Unmarshal([]byte(m[1]), &list) == nil {
			for _, sn := range list {
				meta.suiteRuntimes[sn] = m[2]
			}
		}
	}
	timeoutCondRe := regexp.MustCompile(`suite\s*==\s*'([a-z0-9._-]+)'\s*&&\s*(\d+)\s*\|\|\s*(\d+)`)
	if m := timeoutCondRe.FindStringSubmatch(text); len(m) == 4 {
		if hi, err := strconv.Atoi(m[2]); err == nil {
			meta.suiteTimeouts[m[1]] = hi
		}
		if def, err := strconv.Atoi(m[3]); err == nil {
			meta.defaultTimeout = def
		}
	}
	if meta.defaultTimeout == 0 {
		plainTimeoutRe := regexp.MustCompile(`timeout-minutes:\s*(\d+)`)
		if m := plainTimeoutRe.FindStringSubmatch(text); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				meta.defaultTimeout = n
			}
		}
	}
}

func inferSourceRepoFromDir(ctx context.Context, dir, adapter string) string {
	if out, err := git(ctx, dir, nil, "config", "--get", "remote.origin.url"); err == nil {
		if n, _, err := remoteName(strings.TrimSpace(string(out))); err == nil {
			return n
		}
	}
	switch adapter {
	case "svelte":
		return "sveltejs/svelte-ecosystem-ci"
	case "vitest":
		return "vitest-dev/vitest-ecosystem-ci"
	case "vite":
		return "vitejs/vite-ecosystem-ci"
	case "vue":
		return "vuejs/ecosystem-ci"
	case "nuxt":
		return "nuxt/ecosystem-ci"
	default:
		return "unknown/ecosystem-ci"
	}
}

func inferAdapterFromSource(sourceRepo, srcDir string) string {
	lower := strings.ToLower(sourceRepo + " " + filepath.Base(srcDir))
	switch {
	case strings.Contains(lower, "svelte"):
		return "svelte"
	case strings.Contains(lower, "vitest"):
		return "vitest"
	case strings.Contains(lower, "vite"):
		return "vite"
	case strings.Contains(lower, "vue"):
		return "vue"
	case strings.Contains(lower, "nuxt"):
		return "nuxt"
	default:
		return ""
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
