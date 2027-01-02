package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
	"golang.org/x/sys/unix"
)

var isTerminal = defaultIsTerminal

func defaultIsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

func shortRev(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func shortImageID(id string) string {
	if strings.HasPrefix(id, "sha256:") && len(id) > len("sha256:")+12 {
		return id[:len("sha256:")+12]
	}
	return id
}

type initReport struct {
	Version         int                   `json:"version"`
	Command         string                `json:"command"`
	Ecosystem       string                `json:"ecosystem,omitempty"`
	Packages        []producerPackageSpec `json:"packages,omitempty"`
	ConfigPath      string                `json:"config_path,omitempty"`
	ConfigPreview   string                `json:"config_preview,omitempty"`
	ConfigWritten   bool                  `json:"config_written,omitempty"`
	WorkflowPath    string                `json:"workflow_path,omitempty"`
	WorkflowPreview string                `json:"workflow_preview,omitempty"`
	WorkflowWritten bool                  `json:"workflow_written,omitempty"`
	Assumptions     []string              `json:"assumptions,omitempty"`
	Verdict         string                `json:"verdict"`
	Error           string                `json:"error,omitempty"`
}

func runDownstreamInit(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	var dir, eco string
	var suites, sources []string
	var workflow, write, human, jsonOut bool
	fs.StringVar(&dir, "dir", ".", "producer repository root")
	fs.StringVar(&eco, "ecosystem", "", "producer ecosystem (npm or ruby)")
	fs.Func("suite", "downstream consumer repo or local path (repeatable; optional @ref)", func(s string) error {
		suites = append(suites, s)
		return nil
	})
	fs.Func("source", "external suite source repo@ref or local path (repeatable)", func(s string) error {
		sources = append(sources, s)
		return nil
	})
	fs.BoolVar(&workflow, "workflow", false, "also preview/create .github/workflows/downstream-ci.yml")
	fs.BoolVar(&write, "write", false, "write files without overwriting existing work")
	fs.BoolVar(&human, "human", false, "readable summary instead of JSON")
	fs.BoolVar(&jsonOut, "json", false, "output JSON even on a terminal")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin init [--dir DIR] [--suite owner/repo[@ref]|path] [--source owner/repo@ref|path] [--workflow] [--write]")
		fmt.Fprintln(fs.Output(), "Preview or write a minimal producer Downstream CI .commitkin.yml (and optional GitHub Actions workflow) without overwriting existing files.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	report := initReport{Version: 1, Command: "init", Verdict: "incomplete"}
	if human && jsonOut {
		report.Error = "choose either --human or --json"
		return emitInitReport(report, human, jsonOut)
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		report.Error = err.Error()
		return emitInitReport(report, human, jsonOut)
	}
	snap, err := localDirSnapshot(ctx, absDir, "")
	if err != nil {
		report.Error = err.Error()
		return emitInitReport(report, human, jsonOut)
	}

	inferredEco, pkgs, assumptions, err := inferProducerEcosystemAndPackages(snap.files, eco, nil)
	if err != nil {
		report.Error = err.Error()
		return emitInitReport(report, human, jsonOut)
	}
	report.Ecosystem = inferredEco
	report.Packages = pkgs
	report.Assumptions = assumptions

	cfg := downstreamCIConfig{
		Version:   1,
		Ecosystem: inferredEco,
	}
	if len(suites) > 0 {
		cfg.Suites = map[string]suiteConfig{}
		for _, raw := range suites {
			target, ref, _ := strings.Cut(raw, "@")
			name := sanitizeSuiteName(target)
			if _, exists := cfg.Suites[name]; exists {
				report.Error = fmt.Sprintf("duplicate generated suite name %q for %s", name, target)
				return emitInitReport(report, human, jsonOut)
			}
			sc := suiteConfig{Ref: ref}
			if isExistingDir(absDir, target) || strings.HasPrefix(target, ".") || filepath.IsAbs(target) {
				sc.Path = target
			} else {
				sc.Repo = normalizeGitHubRepo(target)
				if sc.Ref == "" {
					sc.Ref = "main"
				}
			}
			if inferredEco == "ruby" {
				sc.Test = commandList{{Shell: "bundle exec rake test"}}
			} else {
				sc.Test = commandList{{Shell: "npm test"}}
			}
			cfg.Suites[name] = sc
		}
	}
	if len(sources) > 0 {
		for _, raw := range sources {
			target, ref, _ := strings.Cut(raw, "@")
			sc := sourceConfig{Name: sanitizeSuiteName(target), Ref: ref}
			if isExistingDir(absDir, target) || strings.HasPrefix(target, ".") || filepath.IsAbs(target) {
				sc.Path = target
			} else {
				sc.Repo = normalizeGitHubRepo(target)
			}
			cfg.Sources = append(cfg.Sources, sc)
		}
	}
	if len(cfg.Suites) == 0 && len(cfg.Sources) == 0 {
		defaultTest := "npm test"
		if inferredEco == "ruby" {
			defaultTest = "bundle exec rake test"
		}
		cfg.Suites = map[string]suiteConfig{
			"example-consumer": {
				Repo: "owner/example-consumer",
				Ref:  "main",
				Test: commandList{{Shell: defaultTest}},
			},
		}
		report.Assumptions = append(report.Assumptions, "added example-consumer placeholder; replace with real downstream consumers or pass --suite")
	}

	rawYAML, err := yaml.Marshal(cfg)
	if err != nil {
		report.Error = err.Error()
		return emitInitReport(report, human, jsonOut)
	}
	report.ConfigPath = filepath.Join(absDir, downstreamFile)
	report.ConfigPreview = string(rawYAML)

	if workflow {
		report.WorkflowPath = filepath.Join(absDir, ".github", "workflows", "downstream-ci.yml")
		report.WorkflowPreview = renderDownstreamWorkflowYAML()
	}

	if write {
		if err := writeExclusiveFile(report.ConfigPath, rawYAML); err != nil {
			report.Error = fmt.Sprintf("refusing to overwrite %s: %v", downstreamFile, err)
			return emitInitReport(report, human, jsonOut)
		}
		report.ConfigWritten = true
		if workflow {
			if err := os.MkdirAll(filepath.Dir(report.WorkflowPath), 0755); err != nil {
				report.Error = err.Error()
				return emitInitReport(report, human, jsonOut)
			}
			if err := writeExclusiveFile(report.WorkflowPath, []byte(report.WorkflowPreview)); err != nil {
				report.Error = fmt.Sprintf("refusing to overwrite %s: %v", report.WorkflowPath, err)
				return emitInitReport(report, human, jsonOut)
			}
			report.WorkflowWritten = true
		}
		report.Verdict = "written"
	} else {
		report.Verdict = "preview"
	}

	return emitInitReport(report, human, jsonOut)
}

func emitInitReport(r initReport, human, jsonOut bool) int {
	useHuman := (human && !jsonOut) || (!jsonOut && isTerminal(os.Stdout))
	if useHuman {
		if r.Error != "" {
			fmt.Fprintln(os.Stderr, r.Error)
			return 2
		}
		fmt.Printf("Downstream CI %s (%s)\n", r.Verdict, r.Ecosystem)
		for _, a := range r.Assumptions {
			fmt.Printf("  assumption: %s\n", a)
		}
		fmt.Printf("\n# %s\n%s", r.ConfigPath, r.ConfigPreview)
		if r.WorkflowPreview != "" {
			fmt.Printf("\n# %s\n%s", r.WorkflowPath, r.WorkflowPreview)
		}
		if !r.ConfigWritten {
			fmt.Println("\nRun with --write to create these files without overwriting existing work.")
		}
		return 0
	}
	_ = json.NewEncoder(os.Stdout).Encode(r)
	if r.Error != "" {
		return 2
	}
	return 0
}

func writeExclusiveFile(filePath string, data []byte) error {
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	return errors.Join(werr, f.Close())
}

func isExistingDir(baseDir, raw string) bool {
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func sanitizeSuiteName(raw string) string {
	base := path.Base(strings.TrimSuffix(strings.TrimRight(raw, "/"), ".git"))
	base = strings.ToLower(base)
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "suite"
	}
	return out
}

func renderDownstreamWorkflowYAML() string {
	return `name: Downstream CI

on:
  workflow_dispatch:
    inputs:
      suite:
        description: Optional single suite name to run
        required: false
        default: ""
      base:
        description: Base Git ref to compare against
        required: false
        default: main
      candidate:
        description: Candidate Git ref to test
        required: false
        default: HEAD
  # schedule:
  #   - cron: "0 6 * * 1"

permissions:
  contents: read

jobs:
  downstream:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - name: Run Commitkin Downstream CI
        uses: commitkin/commitkin/actions/downstream-ci@master
        with:
          base: ${{ inputs.base || 'main' }}
          candidate: ${{ inputs.candidate || 'HEAD' }}
          suite: ${{ inputs.suite || '' }}
          concurrency: "2"
          result-out: downstream-ci-result.json

      - name: Upload replayable result artifact
        if: always()
        uses: actions/upload-artifact@v4
        with:
          name: downstream-ci-result
          path: downstream-ci-result.json
          if-no-files-found: ignore
`
}

// ============================================================================
// Static Planner (`commitkin plan`)
// ============================================================================

type producerRefPlan struct {
	Requested   string   `json:"requested"`
	SHA         string   `json:"sha,omitempty"`
	TreeSHA256  string   `json:"tree_sha256,omitempty"`
	OutputPaths []string `json:"output_paths,omitempty"`
	Worktree    bool     `json:"worktree,omitempty"`
}

type producerPlan struct {
	Root        string                `json:"root"`
	Ecosystem   string                `json:"ecosystem"`
	Base        producerRefPlan       `json:"base"`
	Candidate   producerRefPlan       `json:"candidate"`
	Packages    []producerPackageSpec `json:"packages"`
	Env         map[string]string     `json:"env,omitempty"`
	TimeoutSec  float64               `json:"timeout_sec"`
	Workdir     string                `json:"workdir,omitempty"`
	Build       commandList           `json:"build,omitempty"`
	Image       string                `json:"image"`
	AptPackages []string              `json:"apt_packages,omitempty"`
	Assumptions []string              `json:"assumptions,omitempty"`
}

type downstreamPlanReport struct {
	Version    int              `json:"version"`
	Command    string           `json:"command"`
	ConfigPath string           `json:"config_path,omitempty"`
	Producer   *producerPlan    `json:"producer,omitempty"`
	Sources    []resolvedSource `json:"sources,omitempty"`
	Suites     []resolvedSuite  `json:"suites"`
	Verdict    string           `json:"verdict"`
	Error      string           `json:"error,omitempty"`
}

type planOptions struct {
	configPath      string
	producerDir     string
	baseRef         string
	candidateRef    string
	suiteFilter     []string
	sourceFilter    []string
	adhocTarget     string
	adhocTest       string
	consumerSHA     string
	consumerWorkdir string
	expectedConfig  string
	packageName     string
	outputPaths     []string
}

func resolveProducerGitRef(ctx context.Context, root, ref string) (string, error) {
	candidates := []string{ref}
	if !strings.Contains(ref, "/") && !revisionPattern.MatchString(ref) {
		candidates = append(candidates, "origin/"+ref)
	}
	for _, cand := range candidates {
		out, err := git(ctx, root, nil, "rev-parse", "--verify", cand+"^{commit}")
		if err == nil {
			sha := strings.TrimSpace(string(out))
			if revisionPattern.MatchString(sha) {
				return sha, nil
			}
		}
	}
	return "", fmt.Errorf("cannot resolve Git ref %q in %s (in shallow CI clones, checkout with fetch-depth: 0 or fetch the base branch)", ref, root)
}

func worktreeReportPaths(ctx context.Context, absRoot string, outputs []string) ([]string, error) {
	var paths []string
	for _, output := range outputs {
		if output == "" {
			continue
		}
		if info, e := os.Lstat(output); e == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("report output %q must not be a symlink", output)
		}
		abs, err := filepath.Abs(output)
		if err != nil {
			return nil, err
		}
		if parent, e := filepath.EvalSymlinks(filepath.Dir(abs)); e == nil {
			abs = filepath.Join(parent, filepath.Base(abs))
		}
		rel, err := filepath.Rel(absRoot, abs)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		tracked, err := git(ctx, absRoot, nil, "--literal-pathspecs", "ls-files", "--", rel)
		if err != nil || len(tracked) != 0 {
			return nil, fmt.Errorf("report output %q must be outside tracked producer files", rel)
		}
		paths = append(paths, rel)
	}
	return paths, nil
}

// buildStaticPlan resolves producer refs, config, sources, and suites purely statically
// without ever importing or executing third-party code on the host.
func buildStaticPlan(ctx context.Context, client *http.Client, opts planOptions) (downstreamPlanReport, downstreamCIConfig, error) {
	report := downstreamPlanReport{Version: 1, Command: "plan", Suites: []resolvedSuite{}, Verdict: "incomplete"}
	var cfg downstreamCIConfig

	producerRoot := opts.producerDir
	if producerRoot == "" {
		producerRoot = "."
	}
	absRoot, err := filepath.Abs(producerRoot)
	if err != nil {
		return report, cfg, err
	}
	if topOut, gerr := git(ctx, absRoot, nil, "rev-parse", "--show-toplevel"); gerr == nil {
		absRoot = strings.TrimSpace(string(topOut))
	}

	// Resolve base and candidate producer refs ONCE
	baseReq := opts.baseRef
	if baseReq == "" {
		baseReq = "HEAD"
	}
	baseSHA, err := resolveProducerGitRef(ctx, absRoot, baseReq)
	if err != nil {
		return report, cfg, err
	}
	baseSnap, err := committedDownstream(ctx, absRoot, baseSHA)
	if err != nil {
		return report, cfg, fmt.Errorf("snapshot producer base %s: %w", shortRev(baseSHA), err)
	}

	candReq := opts.candidateRef
	var candPlan producerRefPlan
	if candReq == "" || strings.EqualFold(candReq, "WORKTREE") {
		paths, err := worktreeReportPaths(ctx, absRoot, opts.outputPaths)
		if err != nil {
			return report, cfg, err
		}
		wt, err := localDownstream(ctx, absRoot, "", paths...)
		if err != nil {
			return report, cfg, fmt.Errorf("snapshot producer working tree: %w", err)
		}
		candPlan = producerRefPlan{
			Requested:   "WORKTREE",
			OutputPaths: paths,
			SHA:         wt.Revision,
			TreeSHA256:  wt.Digest,
			Worktree:    true,
		}
	} else {
		candSHA, err := resolveProducerGitRef(ctx, absRoot, candReq)
		if err != nil {
			return report, cfg, err
		}
		candSnap, err := committedDownstream(ctx, absRoot, candSHA)
		if err != nil {
			return report, cfg, fmt.Errorf("snapshot producer candidate %s: %w", shortRev(candSHA), err)
		}
		candPlan = producerRefPlan{
			Requested:  candReq,
			SHA:        candSHA,
			TreeSHA256: candSnap.Digest,
		}
	}

	head := candPlan.SHA
	if candPlan.Worktree {
		head = ""
	}
	if err := checkProducerExclusions(ctx, absRoot, baseSHA, head, candPlan.OutputPaths); err != nil {
		return report, cfg, err
	}

	// Load config or construct ad-hoc suite
	configDir := absRoot
	if opts.adhocTarget != "" {
		sc := suiteConfig{Workdir: opts.consumerWorkdir, Ref: opts.consumerSHA}
		if opts.consumerSHA != "" && !revisionPattern.MatchString(opts.consumerSHA) {
			return report, cfg, errors.New("expected --consumer-sha with a full commit SHA")
		}
		if opts.expectedConfig != "" && (!digestPattern.MatchString(opts.expectedConfig) || opts.adhocTest != "") {
			return report, cfg, errors.New("--expect-config requires a SHA-256 digest and cannot be combined with --test")
		}
		if (opts.consumerSHA == "" && isExistingDir(absRoot, opts.adhocTarget)) || strings.HasPrefix(opts.adhocTarget, ".") || filepath.IsAbs(opts.adhocTarget) {
			sc.Path = opts.adhocTarget
		} else {
			sc.Repo = normalizeGitHubRepo(opts.adhocTarget)
			if sc.Ref == "" {
				sc.Ref = "HEAD"
			}
		}
		if opts.adhocTest != "" {
			sc.Test = commandList{{Shell: opts.adhocTest}}
		}
		if err := validateSuiteConfig("adhoc", sc, true); err != nil {
			return report, cfg, err
		}
		cfg = downstreamCIConfig{
			Version: 1,
			Suites:  map[string]suiteConfig{sanitizeSuiteName(opts.adhocTarget): sc},
		}
	} else {
		cfgPath := opts.configPath
		if cfgPath == "" {
			cfgPath = filepath.Join(absRoot, downstreamFile)
		} else if !filepath.IsAbs(cfgPath) {
			cfgPath = filepath.Join(absRoot, cfgPath)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			return report, cfg, fmt.Errorf("read %s: %w (run `commitkin init --write` to create one)", cfgPath, err)
		}
		if !isDownstreamCIConfig(raw) {
			return report, cfg, fmt.Errorf("%s is not a producer Downstream CI config (expected suites: or sources:)", cfgPath)
		}
		cfg, err = parseDownstreamCIConfig(raw)
		if err != nil {
			return report, cfg, err
		}
		report.ConfigPath = cfgPath
		configDir = filepath.Dir(cfgPath)
	}

	var explicitPkgs []producerPackageSpec
	var producerBuild commandList
	var producerImg, producerRT string
	var producerApt []string
	producerTimeout := 900.0
	producerWorkdir := "."
	var producerEnv map[string]string
	if cfg.Producer != nil {
		explicitPkgs = cfg.Producer.Packages
		producerBuild = cfg.Producer.Build
		producerImg = cfg.Producer.Image
		producerRT = cfg.Producer.Runtime
		producerApt = cfg.Producer.AptPackages
		producerEnv = cfg.Producer.Env
		if cfg.Producer.Workdir != "" {
			producerWorkdir = cfg.Producer.Workdir
		}
		if cfg.Producer.Timeout != "" {
			d, _ := parsePositiveDuration(cfg.Producer.Timeout)
			producerTimeout = d.Seconds()
		}
	}
	eco, pkgs, assumptions, err := inferProducerEcosystemAndPackages(baseSnap.files, cfg.Ecosystem, explicitPkgs)
	if err != nil {
		return report, cfg, err
	}
	if producerImg == "" {
		producerImg = defaultImageForEcosystem(eco, producerRT)
		assumptions = append(assumptions, fmt.Sprintf("inferred producer image=%s", producerImg))
	}
	pkgNames := make([]string, len(pkgs))
	for i, p := range pkgs {
		pkgNames[i] = p.Name
	}

	report.Producer = &producerPlan{
		Root:        absRoot,
		Ecosystem:   eco,
		Base:        producerRefPlan{Requested: baseReq, SHA: baseSHA, TreeSHA256: baseSnap.Digest},
		Candidate:   candPlan,
		Packages:    pkgs,
		Build:       producerBuild,
		Env:         producerEnv,
		Workdir:     producerWorkdir,
		TimeoutSec:  producerTimeout,
		Image:       producerImg,
		AptPackages: producerApt,
		Assumptions: assumptions,
	}

	// Expand inline suites
	for _, name := range slices.Sorted(maps.Keys(cfg.Suites)) {
		if len(opts.sourceFilter) > 0 {
			continue
		}
		if len(opts.suiteFilter) > 0 && !slices.Contains(opts.suiteFilter, name) {
			continue
		}
		sc := cfg.Suites[name]
		s := resolvedSuite{
			Name:           name,
			Origin:         "inline",
			Repo:           normalizeGitHubRepo(sc.Repo),
			Path:           sc.Path,
			Ref:            sc.Ref,
			Workdir:        sc.Workdir,
			Ecosystem:      sc.Ecosystem,
			PackageManager: sc.PackageManager,
			Image:          sc.Image,
			Runtime:        sc.Runtime,
			AptPackages:    slices.Clone(sc.AptPackages),
			Services:       slices.Clone(sc.Services),
			ShmSize:        sc.ShmSize,
			PidsLimit:      sc.PidsLimit,
			Packages:       slices.Clone(sc.Packages),
			Gemfile:        sc.Gemfile,
			Setup:          slices.Clone(sc.Setup),
			BeforeBuild:    slices.Clone(sc.BeforeBuild),
			Build:          slices.Clone(sc.Build),
			BeforeTest:     slices.Clone(sc.BeforeTest),
			Test:           slices.Clone(sc.Test),
			AfterTest:      slices.Clone(sc.AfterTest),
			Env:            maps.Clone(sc.Env),
			TimeoutSec:     900,
			NetworkTest:    "none",
			VerifyMode:     "auto",
		}
		if opts.adhocTarget != "" {
			s.Origin = "adhoc"
		}
		if s.Workdir == "" {
			s.Workdir = "."
		}
		if s.Ecosystem == "" {
			s.Ecosystem = eco
		}
		s.producerPackages = pkgNames
		if sc.Timeout != "" {
			if d, derr := parsePositiveDuration(sc.Timeout); derr == nil {
				s.TimeoutSec = d.Seconds()
			}
		}
		if sc.Network != nil && sc.Network.Test != "" {
			s.NetworkTest = sc.Network.Test
		}
		if sc.VerifyMode != "" {
			s.VerifyMode = sc.VerifyMode
		}
		if s.Path != "" && !filepath.IsAbs(s.Path) {
			s.Path = filepath.Join(configDir, s.Path)
		}
		if s.Path != "" || opts.expectedConfig != "" || opts.consumerSHA != "" {
			snap, err := fetchConsumerSnapshot(ctx, client, s)
			if err != nil {
				return report, cfg, err
			}
			if opts.consumerSHA != "" && snap.Revision != opts.consumerSHA {
				return report, cfg, errors.New("consumer revision changed since discovery")
			}
			if opts.expectedConfig != "" {
				pkg := opts.packageName
				if pkg == "" && len(pkgNames) == 1 {
					pkg = pkgNames[0]
				}
				if !slices.Contains(pkgNames, pkg) {
					return report, cfg, errors.New("expected --package naming the discovered producer package")
				}
				ev := evaluateConsumerTree(eco, pkg, snap.files, s.Workdir)
				if ev.ConfigSHA256 != opts.expectedConfig || (ev.Status != "configured" && ev.Status != "inferred") {
					return report, cfg, errors.New("consumer configuration changed or is unavailable since discovery")
				}
				s.Runtime, s.Services, s.AptPackages = ev.Runtime, ev.Services, ev.AptPackages
				for _, step := range ev.Setup {
					s.Setup = append(s.Setup, commandSpec{Shell: step})
				}
				s.Test = commandList{{Shell: ev.TestCommand}}
				s.Packages = []string{pkg}
			}
			s.snapshot = &snap
			inferConsumerDefaultsFromTree(&s, snap.files)
		} else {
			s.Assumptions = append(s.Assumptions, "consumer manifests and missing defaults resolved at execution")
		}
		if s.PackageManager == "" {
			s.PackageManager = "auto"
		}
		report.Suites = append(report.Suites, s)
	}

	// Expand external sources statically (NEVER executing third-party code!)
	for _, srcCfg := range cfg.Sources {
		if len(opts.sourceFilter) > 0 && !slices.Contains(opts.sourceFilter, srcCfg.Name) {
			continue
		}
		rs, err := fetchSourceSnapshot(ctx, client, configDir, srcCfg)
		if err != nil {
			return report, cfg, err
		}
		expanded, err := expandSourceSuites(srcCfg, &rs, eco, pkgNames)
		if err != nil {
			return report, cfg, err
		}
		report.Sources = append(report.Sources, rs)
		for _, s := range expanded {
			if len(opts.suiteFilter) > 0 && !slices.Contains(opts.suiteFilter, s.Name) {
				continue
			}
			// Rebind pointer into slice after loop via source name lookup
			report.Suites = append(report.Suites, s)
		}
	}
	// Attach stable sourceRef pointers
	sourceByName := map[string]*resolvedSource{}
	for i := range report.Sources {
		sourceByName[report.Sources[i].Name] = &report.Sources[i]
	}
	seen := map[string]bool{}
	for i := range report.Suites {
		suite := &report.Suites[i]
		if seen[suite.Name] {
			return report, cfg, fmt.Errorf("duplicate suite identity %q", suite.Name)
		}
		seen[suite.Name] = true
		if suite.Ecosystem != eco {
			return report, cfg, fmt.Errorf("suite %q: ecosystem must match producer", suite.Name)
		}
		if report.Suites[i].SourceName != "" {
			report.Suites[i].sourceRef = sourceByName[report.Suites[i].SourceName]
		}
	}

	if len(report.Suites) == 0 {
		return report, cfg, errors.New("no suites matched the current selection")
	}
	report.Verdict = "planned"
	return report, cfg, nil
}

func runDownstreamPlan(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	var opts planOptions
	var human, jsonOut bool
	fs.StringVar(&opts.configPath, "config", "", "path to Downstream CI config (default .commitkin.yml)")
	fs.StringVar(&opts.baseRef, "base", "HEAD", "producer base Git ref")
	fs.StringVar(&opts.candidateRef, "candidate", "WORKTREE", "producer candidate Git ref or WORKTREE")
	fs.Func("suite", "select suite name (repeatable or comma-separated)", func(s string) error {
		for part := range strings.SplitSeq(s, ",") {
			if p := strings.TrimSpace(part); p != "" {
				opts.suiteFilter = append(opts.suiteFilter, p)
			}
		}
		return nil
	})
	fs.Func("source", "select source name (repeatable)", func(s string) error {
		if p := strings.TrimSpace(s); p != "" {
			opts.sourceFilter = append(opts.sourceFilter, p)
		}
		return nil
	})
	fs.BoolVar(&human, "human", false, "readable summary instead of JSON")
	fs.BoolVar(&jsonOut, "json", false, "output JSON even on a terminal")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin plan [--config FILE] [--base REF] [--candidate REF|WORKTREE] [--suite NAME...] [--source NAME...] [--human|--json]")
		fmt.Fprintln(fs.Output(), "Show selected consumers, sources, producer builds, package substitutions, services, commands, and assumptions without executing third-party code.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if human && jsonOut {
		fmt.Fprintln(os.Stderr, "choose either --human or --json")
		return 2
	}
	report, _, err := buildStaticPlan(ctx, client, opts)
	if err != nil {
		report.Error = err.Error()
		report.Verdict = "incomplete"
	}
	useHuman := (human && !jsonOut) || (!jsonOut && isTerminal(os.Stdout))
	if useHuman {
		printPlanHuman(report)
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(report)
	}
	if err != nil {
		return 2
	}
	return 0
}

func printPlanHuman(r downstreamPlanReport) {
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, "Error:", r.Error)
		return
	}
	p := r.Producer
	fmt.Printf("Downstream CI Plan (%s)\n", p.Ecosystem)
	fmt.Printf("  Producer base:      %s (%s)\n", p.Base.Requested, shortRev(p.Base.SHA))
	if p.Candidate.Worktree {
		fmt.Printf("  Producer candidate: WORKTREE (HEAD %s, tree %s)\n", shortRev(p.Candidate.SHA), shortRev(p.Candidate.TreeSHA256))
	} else {
		fmt.Printf("  Producer candidate: %s (%s)\n", p.Candidate.Requested, shortRev(p.Candidate.SHA))
	}
	var names []string
	for _, pkg := range p.Packages {
		names = append(names, fmt.Sprintf("%s (%s)", pkg.Name, pkg.Path))
	}
	fmt.Printf("  Packages:           %s\n", strings.Join(names, ", "))
	fmt.Printf("  Producer image:     %s\n", p.Image)
	if len(p.AptPackages) > 0 {
		fmt.Printf("  Producer apt:       %s\n", strings.Join(p.AptPackages, ", "))
	}
	printPhase("producer.build", p.Workdir, p.Build)
	if len(p.Build) == 0 && p.Ecosystem == "npm" {
		fmt.Println("  Producer build:     infer build scripts from package.json")
	}
	for _, a := range p.Assumptions {
		fmt.Printf("  Assumption:         %s\n", a)
	}
	if len(r.Sources) > 0 {
		fmt.Println("\nSources:")
		for _, src := range r.Sources {
			loc := src.Repo
			if loc == "" {
				loc = src.Path
			}
			fmt.Printf("  - %s [%s] %s @ %s\n", src.Name, src.Kind, loc, shortRev(src.Revision))
		}
	}
	fmt.Printf("\nSuites (%d):\n", len(r.Suites))
	for _, s := range r.Suites {
		target := s.Repo
		if target == "" {
			target = s.Path
		}
		if target == "" {
			target = "<unresolved>"
		}
		fmt.Printf("  - %s [%s] target=%s", s.Name, s.Origin, target)
		if s.Ref != "" {
			fmt.Printf(" ref=%s", s.Ref)
		}
		image := s.Image
		if image == "" {
			image = "<unresolved>"
		}
		fmt.Printf(" workdir=%s pm=%s image=%s\n", s.Workdir, s.PackageManager, image)
		if len(s.AptPackages) > 0 {
			fmt.Printf("      apt: %s\n", strings.Join(s.AptPackages, ", "))
		}
		if len(s.Services) > 0 {
			fmt.Printf("      services: %s\n", strings.Join(s.Services, ", "))
		}
		if len(s.Packages) > 0 {
			fmt.Printf("      substitutions: %s\n", strings.Join(s.Packages, ", "))
		}
		if len(s.Packages) == 0 {
			fmt.Println("      substitutions: installed producer packages")
		}
		printPhase("setup", s.Workdir, s.Setup)
		printPhase("before_build", s.Workdir, s.BeforeBuild)
		printPhase("build", s.Workdir, s.Build)
		printPhase("before_test", s.Workdir, s.BeforeTest)
		printPhase("test", s.Workdir, s.Test)
		printPhase("after_test", s.Workdir, s.AfterTest)
		for _, a := range s.Assumptions {
			fmt.Printf("      assumption: %s\n", a)
		}
		for _, k := range slices.Sorted(maps.Keys(s.Unresolved)) {
			fmt.Printf("      unresolved[%s]: %s\n", k, s.Unresolved[k])
		}
	}
}

func printPhase(phase, dir string, cmds commandList) {
	for _, cmd := range cmds {
		label := cmd.Shell
		if len(cmd.Argv) > 0 {
			args := make([]string, len(cmd.Argv))
			for i, a := range cmd.Argv {
				args[i] = shellQuoteArg(a)
			}
			label = strings.Join(args, " ")
		}
		fmt.Printf("      %s (cwd %s): %s\n", phase, path.Join(dir, cmd.Workdir), label)
	}
}
