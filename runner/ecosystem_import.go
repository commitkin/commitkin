package main

import (
	"context"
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

type ecosystemImportSummary struct {
	Version         int             `json:"version"`
	Source          string          `json:"source"`
	Revision        string          `json:"revision,omitempty"`
	EcosystemName   string          `json:"ecosystem_name"`
	ProducerRepo    string          `json:"producer_repo"`
	CompanionsFound []string        `json:"companions_found"`
	SuitesFound     []string        `json:"suites_found"`
	Warnings        []string        `json:"warnings,omitempty"`
	OutputPath      string          `json:"output_path,omitempty"`
	Written         bool            `json:"written"`
	Config          ecosystemConfig `json:"config"`
}

func executeEcosystemImportCLI(ctx context.Context, _ *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem import", flag.ContinueOnError)
	outPath := fs.String("out", ecosystemConfigFile, "output YAML file path")
	write := fs.Bool("write", false, "write generated config to --out")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "JSON output")

	orderedArgs, pos := splitFlagsAndPositionals(args, map[string]bool{"out": true})
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(os.Stderr, "usage: commitkin ecosystem import <owner/repo | dir> [--out PATH] [--write]")
		return 2
	}

	summary, yamlText, err := importEcosystemCIRepo(ctx, pos[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *write {
		if err := os.MkdirAll(filepath.Dir(*outPath), 0755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := os.WriteFile(*outPath, []byte(yamlText), 0644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		summary.OutputPath = *outPath
		summary.Written = true
	}

	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Imported ecosystem CI from %s", summary.Source)
		if summary.Revision != "" {
			fmt.Printf(" (%s)", shortSHA(summary.Revision))
		}
		fmt.Println()
		fmt.Printf("  Ecosystem:  %s (%s)\n", summary.EcosystemName, summary.ProducerRepo)
		fmt.Printf("  Companions: %d (%s)\n", len(summary.CompanionsFound), strings.Join(summary.CompanionsFound, ", "))
		fmt.Printf("  Suites:     %d\n", len(summary.SuitesFound))
		if len(summary.Warnings) > 0 {
			fmt.Println("\nMigration warnings:")
			for _, w := range summary.Warnings {
				fmt.Printf("  - %s\n", w)
			}
		}
		if summary.Written {
			fmt.Printf("\nWrote %s\n", summary.OutputPath)
		} else {
			fmt.Printf("\n--- %s ---\n%s\nPreview only. Pass --write to save to %s.\n", *outPath, yamlText, *outPath)
		}
		return 0
	}
	printEcosystemJSON(summary)
	return 0
}

// importEcosystemCIRepo statically analyzes a Vite/Vue/Nuxt/Vitest/Svelte style
// *-ecosystem-ci repository without executing any untrusted JS/TS code.
func importEcosystemCIRepo(ctx context.Context, source string) (ecosystemImportSummary, string, error) {
	var repoDir string
	var revision string
	if dirExists(source) {
		abs, err := filepath.Abs(source)
		if err != nil {
			return ecosystemImportSummary{}, "", err
		}
		repoDir = abs
		revision = gitHeadSHA(ctx, repoDir)
	} else if validRepo(source) {
		tmp, err := os.MkdirTemp("", "commitkin-eco-import-*")
		if err != nil {
			return ecosystemImportSummary{}, "", err
		}
		defer os.RemoveAll(tmp)
		repoDir = filepath.Join(tmp, "repo")
		sha, err := checkoutGitRepo(ctx, source, "main", "", repoDir, true)
		if err != nil {
			return ecosystemImportSummary{}, "", err
		}
		revision = sha
	} else {
		return ecosystemImportSummary{}, "", fmt.Errorf("expected local directory or owner/repo, got %q", source)
	}

	var warnings []string
	utilsText := readTextFileIfExists(filepath.Join(repoDir, "utils.ts"))
	if utilsText == "" {
		utilsText = readTextFileIfExists(filepath.Join(repoDir, "utils.js"))
	}
	pkgObj, _, _ := readJSONObjectFile(filepath.Join(repoDir, "package.json"))

	ecoName := inferImportedEcosystemName(source, pkgObj, utilsText)
	producerRepo := inferImportedProducerRepo(ecoName, utilsText)
	producerPkgName, producerPkgDir := inferImportedProducerPackage(ecoName, utilsText)

	cfg := ecosystemConfig{
		Version: 1,
		Kind:    "ecosystem",
		Name:    ecoName,
		Producer: ecosystemProducerConfig{
			Repo:             producerRepo,
			Ecosystem:        "npm",
			DefaultBranch:    "main",
			ExpectedRootName: extractQuotedConst(utilsText, "expected"),
			Packages:         []ecosystemPackageRef{{Name: producerPkgName, Dir: producerPkgDir}},
			Build: ecosystemProducerBuild{
				PackageManager: "pnpm",
				Workdir:        producerPkgDir,
				Install:        []string{"pnpm install --frozen-lockfile"},
				Commands:       []string{"pnpm run build"},
				VerifyCommands: []string{"pnpm run test"},
				Env:            inferProducerBuildEnv(utilsText),
			},
			ArtifactProviders: inferArtifactProviders(utilsText, producerPkgDir),
			PackageManager: ecosystemPackageManagerHints{
				YarnPreapprove: extractStringArrayConst(utilsText, "SVELTE_PACKAGES"),
			},
		},
		Companions: map[string]ecosystemCompanion{},
		Defaults: ecosystemDefaults{
			OS:             "ubuntu-24.04",
			Runtime:        "26",
			TimeoutMinutes: 30,
			Memory:         "8g",
			ShmSize:        "2g",
			PidsLimit:      2048,
			Mode:           "single",
			Env:            inferDefaultEnv(utilsText),
		},
		Suites: map[string]ecosystemSuiteConfig{},
	}

	// Parse workflows for schedule, Node overrides, timeouts, Yarn/Corepack usage.
	wfHints := parseEcosystemWorkflows(filepath.Join(repoDir, ".github", "workflows"))
	if wfHints.defaultNode != "" {
		cfg.Defaults.Runtime = wfHints.defaultNode
	}
	if wfHints.defaultTimeout > 0 {
		cfg.Defaults.TimeoutMinutes = wfHints.defaultTimeout
	}
	if wfHints.cron != "" {
		cfg.Schedule = &ecosystemScheduleConfig{
			Cron:     wfHints.cron,
			Timezone: "UTC",
			Enabled:  true,
			Mode:     "single",
		}
	}
	if wfHints.hasDiscord {
		cfg.Notifications = &ecosystemNotificationsConfig{
			Discord: &ecosystemDiscordConfig{
				WebhookURLEnv: "DISCORD_WEBHOOK_URL",
				Username:      fmt.Sprintf("commitkin-ecosystem-ci (%s)", ecoName),
			},
		}
	}

	// Parse builds/*.ts statically.
	buildsDir := filepath.Join(repoDir, "builds")
	if entries, err := os.ReadDir(buildsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || strings.HasPrefix(ent.Name(), "_") || !strings.HasSuffix(ent.Name(), ".ts") {
				continue
			}
			id := strings.TrimSuffix(ent.Name(), ".ts")
			src, err := os.ReadFile(filepath.Join(buildsDir, ent.Name()))
			if err != nil {
				continue
			}
			comp, w := parseBuildTSFile(id, string(src))
			warnings = append(warnings, w...)
			if comp.Repo != "" && len(comp.Packages) > 0 {
				cfg.Companions[id] = comp
			}
		}
	}

	// Parse tests/*.ts statically (first pass: raw sources so wrapper suites like
	// sveltekit-build.ts -> sveltekit-dev.ts can be resolved cleanly).
	testsDir := filepath.Join(repoDir, "tests")
	rawTests := map[string]string{}
	if entries, err := os.ReadDir(testsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || strings.HasPrefix(ent.Name(), "_") || !strings.HasSuffix(ent.Name(), ".ts") {
				continue
			}
			name := strings.TrimSuffix(ent.Name(), ".ts")
			if src, err := os.ReadFile(filepath.Join(testsDir, ent.Name())); err == nil {
				rawTests[name] = string(src)
			}
		}
	}

	// Parse direct suites first, then delegated wrapper suites.
	parsedSuites := map[string]ecosystemSuiteConfig{}
	var delegated []string
	testNames := make([]string, 0, len(rawTests))
	for k := range rawTests {
		testNames = append(testNames, k)
	}
	slices.Sort(testNames)

	for _, name := range testNames {
		src := rawTests[name]
		if !strings.Contains(src, "runInRepo(") {
			delegated = append(delegated, name)
			continue
		}
		suite, w := parseSuiteTSFile(name, src)
		warnings = append(warnings, w...)
		applyWorkflowHintsToSuite(&suite, name, wfHints)
		parsedSuites[name] = suite
	}
	for _, name := range delegated {
		suite, w := parseDelegatedSuiteTSFile(name, rawTests[name], parsedSuites)
		warnings = append(warnings, w...)
		if suite.Repo != "" {
			applyWorkflowHintsToSuite(&suite, name, wfHints)
			parsedSuites[name] = suite
		}
	}
	cfg.Suites = parsedSuites

	if err := cfg.validate(); err != nil {
		return ecosystemImportSummary{}, "", fmt.Errorf("imported config failed validation: %w", err)
	}
	yamlBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return ecosystemImportSummary{}, "", err
	}

	compNames := make([]string, 0, len(cfg.Companions))
	for k := range cfg.Companions {
		compNames = append(compNames, k)
	}
	slices.Sort(compNames)
	suiteNames := cfg.suiteNames()

	return ecosystemImportSummary{
		Version:         1,
		Source:          source,
		Revision:        revision,
		EcosystemName:   cfg.Name,
		ProducerRepo:    cfg.Producer.Repo,
		CompanionsFound: compNames,
		SuitesFound:     suiteNames,
		Warnings:        warnings,
		Config:          cfg,
	}, string(yamlBytes), nil
}

func readTextFileIfExists(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func inferImportedEcosystemName(source string, pkg map[string]any, utilsText string) string {
	if n, ok := pkg["name"].(string); ok {
		n = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), "-ecosystem-ci")
		if ecosystemNameRe.MatchString(n) {
			return n
		}
	}
	base := strings.ToLower(filepath.Base(strings.TrimSuffix(source, "/")))
	base = strings.TrimSuffix(base, "-ecosystem-ci")
	if ecosystemNameRe.MatchString(base) {
		return base
	}
	if strings.Contains(utilsText, "sveltejs/svelte") {
		return "svelte"
	}
	return "ecosystem"
}

func inferImportedProducerRepo(ecoName, utilsText string) string {
	re := regexp.MustCompile(`['"]([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+)['"]`)
	if idx := strings.Index(utilsText, "options.repo ||"); idx >= 0 {
		if m := re.FindStringSubmatch(utilsText[idx:min(len(utilsText), idx+80)]); len(m) == 2 {
			return m[1]
		}
	}
	if ecoName == "svelte" {
		return "sveltejs/svelte"
	}
	return ecoName + "/" + ecoName
}

func inferImportedProducerPackage(ecoName, utilsText string) (string, string) {
	re := regexp.MustCompile(`overrides\.([a-zA-Z0-9_-]+)\s*\|\|=\s*` + "`" + `\$\{[^}]+\}/([^` + "`" + `]+)` + "`")
	if m := re.FindStringSubmatch(utilsText); len(m) == 3 {
		return m[1], m[2]
	}
	if ecoName == "svelte" {
		return "svelte", "packages/svelte"
	}
	return ecoName, "packages/" + ecoName
}

func extractQuotedConst(src, name string) string {
	re := regexp.MustCompile(`const\s+` + regexp.QuoteMeta(name) + `\s*=\s*['"]([^'"]+)['"]`)
	if m := re.FindStringSubmatch(src); len(m) == 2 {
		return m[1]
	}
	return ""
}

func extractStringArrayConst(src, name string) []string {
	re := regexp.MustCompile(`const\s+` + regexp.QuoteMeta(name) + `\s*=\s*\[([\s\S]*?)\]`)
	m := re.FindStringSubmatch(src)
	if len(m) != 2 {
		return nil
	}
	return extractQuotedStrings(m[1])
}

func inferProducerBuildEnv(utilsText string) map[string]string {
	env := map[string]string{}
	if strings.Contains(utilsText, "process.env.PUBLISH = '1'") || strings.Contains(utilsText, `process.env.PUBLISH = "1"`) {
		env["PUBLISH"] = "1"
	}
	return env
}

func inferArtifactProviders(utilsText, unpackDir string) []ecosystemArtifactProvider {
	reg := extractQuotedConst(utilsText, "REGISTRY")
	if reg == "" || !strings.HasPrefix(reg, "https://") {
		return nil
	}
	host := strings.TrimPrefix(reg, "https://")
	return []ecosystemArtifactProvider{{
		Type:                    "commit_tarball",
		Name:                    host,
		URLTemplate:             strings.TrimRight(reg, "/") + "/{package}/c/{sha}",
		UnpackDir:               unpackDir,
		Retry503:                true,
		MaxRetries:              4,
		DefaultRetryAfterSecond: 15,
	}}
}

func inferDefaultEnv(utilsText string) map[string]string {
	env := map[string]string{
		"CI":                                 "true",
		"ECOSYSTEM_CI":                       "true",
		"TURBO_FORCE":                        "true",
		"TURBO_TELEMETRY_DISABLED":           "1",
		"DO_NOT_TRACK":                       "1",
		"YARN_ENABLE_IMMUTABLE_INSTALLS":     "false",
		"NODE_OPTIONS":                       "--max-old-space-size=6144",
		"COREPACK_DEFAULT_TO_LATEST":         "0",
		"COREPACK_ENABLE_AUTO_PIN":           "0",
		"COREPACK_ENABLE_STRICT":             "1",
		"pnpm_config_verify_deps_before_run": "false",
	}
	if m := regexp.MustCompile(`NODE_OPTIONS:\s*['"]([^'"]+)['"]`).FindStringSubmatch(utilsText); len(m) == 2 {
		env["NODE_OPTIONS"] = m[1]
	}
	return env
}

type importedWorkflowHints struct {
	defaultNode    string
	defaultTimeout int
	cron           string
	hasDiscord     bool
	suiteNodes     map[string]string
	suiteTimeouts  map[string]int
	yarnSuites     map[string]bool
}

func parseEcosystemWorkflows(wfDir string) importedWorkflowHints {
	h := importedWorkflowHints{
		suiteNodes:    map[string]string{},
		suiteTimeouts: map[string]int{},
		yarnSuites:    map[string]bool{},
	}
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return h
	}
	nodeCondRe := regexp.MustCompile(`contains\(fromJSON\('(\[[^\]]+\])'\)[^&]+&&\s*'\^?(\d+)'\s*\|\|\s*'\^?(\d+)'`)
	timeoutCondRe := regexp.MustCompile(`suite\s*==\s*'([a-z0-9._-]+)'\s*&&\s*(\d+)\s*\|\|\s*(\d+)`)
	cronRe := regexp.MustCompile(`cron:\s*["']([^"']+)["']`)

	for _, ent := range entries {
		if ent.IsDir() || (!strings.HasSuffix(ent.Name(), ".yml") && !strings.HasSuffix(ent.Name(), ".yaml")) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(wfDir, ent.Name()))
		if err != nil {
			continue
		}
		text := string(data)
		if strings.Contains(text, "DISCORD_WEBHOOK_URL") {
			h.hasDiscord = true
		}
		if h.cron == "" {
			if m := cronRe.FindStringSubmatch(text); len(m) == 2 {
				h.cron = m[1]
			}
		}
		if m := nodeCondRe.FindStringSubmatch(text); len(m) == 4 {
			h.defaultNode = m[3]
			for _, sn := range extractQuotedStrings(m[1]) {
				h.suiteNodes[sn] = m[2]
			}
		}
		if m := timeoutCondRe.FindStringSubmatch(text); len(m) == 4 {
			if high, err := strconv.Atoi(m[2]); err == nil {
				h.suiteTimeouts[m[1]] = high
			}
			if def, err := strconv.Atoi(m[3]); err == nil {
				h.defaultTimeout = def
			}
		}
		if strings.Contains(text, "corepack enable yarn") && strings.Contains(text, "storybook") {
			h.yarnSuites["storybook"] = true
		}
	}
	return h
}

func applyWorkflowHintsToSuite(s *ecosystemSuiteConfig, name string, h importedWorkflowHints) {
	if node, ok := h.suiteNodes[name]; ok {
		s.Runtime = node
	}
	if to, ok := h.suiteTimeouts[name]; ok {
		s.TimeoutMinutes = to
	}
	if h.yarnSuites[name] && s.PackageManager == "" {
		s.PackageManager = "yarn"
	}
}

func parseBuildTSFile(id, src string) (ecosystemCompanion, []string) {
	var warnings []string
	body := extractRunInRepoBlock(src)
	comp := ecosystemCompanion{
		Repo:          extractPropString(body, "repo"),
		Branch:        extractPropString(body, "branch"),
		BeforeInstall: extractTaskProp(body, "beforeInstall", src, &warnings, "builds/"+id+".ts"),
		BeforeBuild:   extractTaskProp(body, "beforeBuild", src, &warnings, "builds/"+id+".ts"),
		Build:         extractTaskProp(body, "build", src, &warnings, "builds/"+id+".ts"),
		Overrides:     extractOverridesBlock(body),
		Packages:      extractExportedPackagesMap(src),
	}
	if comp.Branch == "" {
		comp.Branch = "main"
	}
	return comp, warnings
}

func parseSuiteTSFile(name, src string) (ecosystemSuiteConfig, []string) {
	var warnings []string
	body := extractRunInRepoBlock(src)
	s := ecosystemSuiteConfig{
		Repo:          extractPropString(body, "repo"),
		Branch:        extractPropString(body, "branch"),
		BeforeInstall: extractTaskProp(body, "beforeInstall", src, &warnings, "tests/"+name+".ts"),
		BeforeBuild:   extractTaskProp(body, "beforeBuild", src, &warnings, "tests/"+name+".ts"),
		Build:         extractTaskProp(body, "build", src, &warnings, "tests/"+name+".ts"),
		BeforeTest:    extractTaskProp(body, "beforeTest", src, &warnings, "tests/"+name+".ts"),
		Test:          extractTaskProp(body, "test", src, &warnings, "tests/"+name+".ts"),
		Overrides:     extractOverridesBlock(body),
	}
	if s.Branch == "" {
		s.Branch = "main"
	}
	if strings.Contains(body, "os.tmpdir()") {
		s.IsolatedDir = true
	}
	s.Browsers = inferBrowsersFromCommands(s.BeforeTest)
	if len(s.Test) == 0 {
		// Handle default parameter tasks = [ ... ] (e.g. sveltekit-dev.ts).
		if m := regexp.MustCompile(`tasks\s*=\s*\[([\s\S]*?)\]`).FindStringSubmatch(src); len(m) == 2 {
			s.Test = extractQuotedStrings(m[1])
		}
	}
	if m := regexp.MustCompile(`rolldownViteExpectedFailureReason\s*=\s*['"]([^'"]+)['"]`).FindStringSubmatch(src); len(m) == 2 {
		s.ExpectedFailureReason = m[1]
	}
	return s, warnings
}

func parseDelegatedSuiteTSFile(name, src string, parsed map[string]ecosystemSuiteConfig) (ecosystemSuiteConfig, []string) {
	var warnings []string
	impRe := regexp.MustCompile(`from\s+['"]\./([a-zA-Z0-9._-]+)\.ts['"]`)
	m := impRe.FindStringSubmatch(src)
	if len(m) != 2 {
		warnings = append(warnings, fmt.Sprintf("tests/%s.ts does not call runInRepo or import a known suite helper; review manually", name))
		return ecosystemSuiteConfig{}, warnings
	}
	base, ok := parsed[m[1]]
	if !ok {
		warnings = append(warnings, fmt.Sprintf("tests/%s.ts delegates to %s.ts which could not be resolved", name, m[1]))
		return ecosystemSuiteConfig{}, warnings
	}
	cloned := base
	cloned.Test = slices.Clone(base.Test)
	cloned.Build = slices.Clone(base.Build)
	cloned.BeforeTest = slices.Clone(base.BeforeTest)
	cloned.Browsers = slices.Clone(base.Browsers)
	if arr := regexp.MustCompile(`\(\s*options\s*,\s*\[([\s\S]*?)\]\s*\)`).FindStringSubmatch(src); len(arr) == 2 {
		cloned.Test = extractQuotedStrings(arr[1])
	}
	return cloned, warnings
}

func extractRunInRepoBlock(src string) string {
	idx := strings.Index(src, "runInRepo(")
	if idx < 0 {
		return src
	}
	start := strings.IndexByte(src[idx:], '{')
	if start < 0 {
		return src[idx:]
	}
	return extractBalancedBraces(src[idx+start:])
}

func extractBalancedBraces(s string) string {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return s
}

func stripTSLineComments(s string) string {
	var out strings.Builder
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		var quote byte
		cut := len(line)
		for i := 0; i < len(line); i++ {
			c := line[i]
			if quote != 0 {
				if c == '\\' && i+1 < len(line) {
					i++
					continue
				}
				if c == quote {
					quote = 0
				}
				continue
			}
			if c == '\'' || c == '"' || c == '`' {
				quote = c
				continue
			}
			if c == '/' && i+1 < len(line) && line[i+1] == '/' {
				cut = i
				break
			}
		}
		out.WriteString(line[:cut])
		out.WriteByte('\n')
	}
	return out.String()
}

func extractPropString(block, prop string) string {
	clean := stripTSLineComments(block)
	re := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(prop) + `\s*:\s*['"]([^'"]+)['"]`)
	if m := re.FindStringSubmatch(clean); len(m) == 2 {
		return m[1]
	}
	return ""
}

func extractTaskProp(block, prop, fullSrc string, warnings *[]string, fileLabel string) []string {
	clean := stripTSLineComments(block)
	// Case 1: ['a', 'b'].map((x) => `prefix ${x}`)
	mapRe := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(prop) + `\s*:\s*\[([^\]]+)\]\.map\(\s*\(\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*(?::[^)]+)?\)\s*=>\s*` + "`([^`]+)`")
	if m := mapRe.FindStringSubmatch(clean); len(m) == 4 {
		items := extractQuotedStrings(m[1])
		varName := m[2]
		tmpl := m[3]
		var out []string
		for _, item := range items {
			out = append(out, strings.ReplaceAll(tmpl, "${"+varName+"}", item))
		}
		return out
	}
	// Case 2: prop: ['a', 'b']
	arrRe := regexp.MustCompile(`(?s)(?:^|[,\n{])\s*` + regexp.QuoteMeta(prop) + `\s*:\s*\[([\s\S]*?)\]`)
	if m := arrRe.FindStringSubmatch(clean); len(m) == 2 {
		return extractQuotedStrings(m[1])
	}
	// Case 3: prop: 'cmd'
	if s := extractPropString(clean, prop); s != "" {
		return []string{s}
	}
	// Case 4: async () => { ... } callback — warn explicitly (never execute!).
	cbRe := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(prop) + `\s*:\s*(?:async\s*)?\(`)
	if cbRe.MatchString(clean) {
		*warnings = append(*warnings, fmt.Sprintf("%s: %s uses a JavaScript callback; convert manually to declarative commands or a reviewed trusted hook", fileLabel, prop))
	}
	_ = fullSrc
	return nil
}

func extractOverridesBlock(block string) map[string]ecosystemOverrideValue {
	clean := stripTSLineComments(block)
	idx := strings.Index(clean, "overrides:")
	if idx < 0 {
		return nil
	}
	brace := strings.IndexByte(clean[idx:], '{')
	if brace < 0 {
		return nil
	}
	inner := extractBalancedBraces(clean[idx+brace:])
	out := map[string]ecosystemOverrideValue{}
	entryRe := regexp.MustCompile(`(?m)['"]?([@a-zA-Z0-9._/>-]+)['"]?\s*:\s*(true|false|'[^']*'|"[^"]*")`)
	for _, m := range entryRe.FindAllStringSubmatch(inner, -1) {
		k, raw := m[1], m[2]
		switch raw {
		case "true":
			out[k] = overrideBool(true)
		case "false":
			out[k] = overrideBool(false)
		default:
			out[k] = overrideStr(strings.Trim(raw, `'"`))
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func extractExportedPackagesMap(src string) map[string]string {
	clean := stripTSLineComments(src)
	idx := strings.Index(clean, "export const packages")
	if idx < 0 {
		return nil
	}
	brace := strings.IndexByte(clean[idx:], '{')
	if brace < 0 {
		return nil
	}
	inner := extractBalancedBraces(clean[idx+brace:])
	out := map[string]string{}
	entryRe := regexp.MustCompile(`(?m)['"]([^'"]+)['"]\s*:\s*['"]([^'"]+)['"]`)
	for _, m := range entryRe.FindAllStringSubmatch(inner, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func extractQuotedStrings(s string) []string {
	re := regexp.MustCompile(`'([^']*)'|"([^"]*)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		if m[1] != "" {
			out = append(out, m[1])
		} else if m[2] != "" {
			out = append(out, m[2])
		}
	}
	return out
}

func inferBrowsersFromCommands(cmds []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(b string) {
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	for _, cmd := range cmds {
		lower := strings.ToLower(cmd)
		if !strings.Contains(lower, "playwright install") {
			continue
		}
		mentioned := false
		for _, b := range []string{"chromium", "firefox", "webkit"} {
			if strings.Contains(lower, b) {
				add(b)
				mentioned = true
			}
		}
		if !mentioned {
			add("chromium")
			add("firefox")
			add("webkit")
		}
	}
	return out
}
