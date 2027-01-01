package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAutoDiscoverLimit = 25
	maxAutoDiscoverLimit     = 100
	autoDiscoverNote         = "No tests were run."
)

type autoDiscoverOptions struct {
	eco          string
	pkg          string
	registry     bool
	github       bool
	localDirs    []string
	limit        int
	inspectLimit int
	cacheDir     string
	noCache      bool
	human        bool
	jsonOut      bool
}

type discoverySourceSummary struct {
	Source         string `json:"source"`
	Label          string `json:"label"`
	Status         string `json:"status"` // "ok", "partial", "unavailable"
	Candidates     int    `json:"candidates"`
	Inspected      int    `json:"inspected"`
	Matched        int    `json:"matched"`
	UniqueToSource int    `json:"unique_to_source,omitempty"`
	APIRequests    int    `json:"api_requests"`
	DurationMS     int64  `json:"duration_ms"`
	Incomplete     bool   `json:"incomplete,omitempty"`
	Error          string `json:"error,omitempty"`
}

func (s *discoverySourceSummary) inspectionFailed(err error) {
	s.Incomplete = true
	if s.Status != "unavailable" {
		s.Status = "partial"
	}
	if s.Error == "" {
		s.Error = err.Error()
	}
}

type discoveredConsumer struct {
	Repository     string             `json:"repository,omitempty"`
	LocalPath      string             `json:"local_path,omitempty"`
	PackageName    string             `json:"package_name,omitempty"`
	PackageVersion string             `json:"package_version,omitempty"`
	Sources        []string           `json:"sources"`
	Workdir        string             `json:"workdir"`
	Revision       string             `json:"revision,omitempty"`
	DirtyUnknown   bool               `json:"dirty_unknown,omitempty"`
	Dirty          bool               `json:"dirty,omitempty"`
	Archived       bool               `json:"archived,omitempty"`
	Stars          int                `json:"stars,omitempty"`
	Downloads      int64              `json:"downloads,omitempty"`
	Dependency     dependencyEvidence `json:"dependency"`
	TestFramework  string             `json:"test_framework,omitempty"`
	Runtime        string             `json:"runtime,omitempty"`
	Services       []string           `json:"services,omitempty"`
	AptPackages    []string           `json:"apt_packages,omitempty"`
	Setup          []string           `json:"setup,omitempty"`
	TestCommand    string             `json:"test_command,omitempty"`
	ConfigSource   string             `json:"config_source"`
	ConfigSHA256   string             `json:"config_sha256,omitempty"`
	Config         *downstreamConfig  `json:"config,omitempty"`
	Status         string             `json:"status"` // "configured", "inferred", "unsupported", "insufficient"
	Unsupported    string             `json:"unsupported_reason,omitempty"`
	Gaps           []string           `json:"gaps,omitempty"`
}

type discoverSummaryStats struct {
	UniqueConsumers        int `json:"unique_consumers"`
	VerifiedDependencies   int `json:"verified_dependencies"`
	DirectDependencies     int `json:"direct_dependencies"`
	TransitiveDependencies int `json:"transitive_dependencies"`
	WithTests              int `json:"with_tests"`
	Configured             int `json:"configured"`
	Inferred               int `json:"inferred"`
	Supported              int `json:"supported"`
	Unsupported            int `json:"unsupported"`
	Insufficient           int `json:"insufficient"`
}

type autoDiscoverReport struct {
	Version    int                      `json:"version"`
	Command    string                   `json:"command"`
	Ecosystem  string                   `json:"ecosystem,omitempty"`
	Package    string                   `json:"package,omitempty"`
	Sources    []discoverySourceSummary `json:"sources"`
	Summary    discoverSummaryStats     `json:"summary"`
	Consumers  []discoveredConsumer     `json:"consumers"`
	DurationMS int64                    `json:"duration_ms"`
	Verdict    string                   `json:"verdict"`
	Note       string                   `json:"note"`
	Error      string                   `json:"error,omitempty"`
}

func runAutoDiscover(ctx context.Context, client *http.Client, args []string) int {
	var o autoDiscoverOptions
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	fs.StringVar(&o.eco, "ecosystem", "", "package ecosystem: npm, python, go, rust, ruby (inferred from current repo when omitted)")
	fs.StringVar(&o.pkg, "package", "", "upstream package, module, crate, or gem name (inferred from current repo when omitted)")
	fs.BoolVar(&o.registry, "registry", false, "discover reverse dependencies from the package registry (e.g. RubyGems)")
	fs.BoolVar(&o.github, "github", false, "discover public consumers via GitHub code search and topic opt-ins")
	fs.Func("local", "scan a local directory for downstream consumers (repeatable; offline when used alone)", func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New("expected a directory path for --local")
		}
		o.localDirs = append(o.localDirs, s)
		return nil
	})
	fs.IntVar(&o.limit, "limit", defaultAutoDiscoverLimit, "maximum consumers to return (1-100)")
	fs.Func("inspect-limit", "maximum candidates to inspect per source (1-100, defaults to --limit)", func(raw string) error {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > maxAutoDiscoverLimit {
			return fmt.Errorf("--inspect-limit must be between 1 and %d", maxAutoDiscoverLimit)
		}
		o.inspectLimit = limit
		return nil
	})
	fs.StringVar(&o.cacheDir, "cache-dir", "", "discovery metadata cache directory (default: user cache dir)")
	fs.BoolVar(&o.noCache, "no-cache", false, "bypass the local discovery metadata cache")
	fs.BoolVar(&o.human, "human", false, "readable summary instead of JSON")
	fs.BoolVar(&o.jsonOut, "json", false, "output versioned JSON even on a terminal")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin discover [flags]")
		fmt.Fprintln(fs.Output(), "       commitkin discover --ecosystem ruby --package example-gem")
		fmt.Fprintln(fs.Output(), "       commitkin discover --local ~/projects")
		fmt.Fprintln(fs.Output(), "       commitkin discover --registry --github --local ~/projects")
		fmt.Fprintln(fs.Output(), "")
		fmt.Fprintln(fs.Output(), "Discover downstream consumers across package registries, GitHub, and local checkouts without running tests.")
		fmt.Fprintln(fs.Output(), "With no source flags, defaults to package registry + GitHub. Supplying only --local runs offline.")
		fmt.Fprintln(fs.Output(), "For static Go analysis, see commitkin go-discover --help.")
		fmt.Fprintln(fs.Output(), "To review a single target, use commitkin check DIR or commitkin check owner/repo.")
		fs.PrintDefaults()
	}

	positional, err := parseDownstreamArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil && len(positional) > 0 {
		err = errors.New("unexpected positional argument")
	}
	if err == nil && o.human && o.jsonOut {
		err = errors.New("choose either --human or --json")
	}
	if err == nil && (o.limit <= 0 || o.limit > maxAutoDiscoverLimit) {
		err = fmt.Errorf("--limit must be between 1 and %d", maxAutoDiscoverLimit)
	}

	report := autoDiscoverReport{
		Version:   1,
		Command:   "discover",
		Sources:   []discoverySourceSummary{},
		Consumers: []discoveredConsumer{},
		Verdict:   "incomplete",
		Note:      autoDiscoverNote,
	}
	if err == nil {
		report, err = executeAutoDiscover(ctx, client, o, nil)
	}
	if err != nil {
		report.Error = err.Error()
		if report.Verdict == "" || report.Verdict == "discovered" {
			report.Verdict = "incomplete"
		}
	}

	human := (o.human && !o.jsonOut) || (!o.jsonOut && isTerminal(os.Stdout))
	if human {
		report.printHuman()
	} else if json.NewEncoder(os.Stdout).Encode(report) != nil {
		return 2
	}
	if err == nil && (report.Verdict == "discovered" || report.Verdict == "partial") {
		return 0
	}
	return 2
}

func inferProducerFromCWD(ctx context.Context, explicitEco, explicitPkg string) (eco, pkg, producerRepo, producerCommonDir, producerRoot string, err error) {
	eco = strings.TrimSpace(explicitEco)
	pkg = strings.TrimSpace(explicitPkg)
	if eco != "" && !slices.Contains(setupRecipeEcosystems, eco) {
		return "", "", "", "", "", errors.New("unsupported ecosystem; use npm, python, go, rust or ruby")
	}

	dir := "."
	if top, gerr := git(ctx, ".", nil, "rev-parse", "--show-toplevel"); gerr == nil {
		dir = strings.TrimSpace(string(top))
	}
	files, _ := readRootManifestFiles(dir)
	if eco == "" {
		eco, err = detectProducerEcosystem(files)
		if err != nil {
			return "", "", "", "", "", errors.New("could not detect producer ecosystem; run from a library repository or pass --ecosystem and --package")
		}
	}
	name := detectProducerHint(eco, files)
	if pkg == "" {
		if name == "" {
			return "", "", "", "", "", fmt.Errorf("could not detect %s package name in current repository; pass --package NAME", eco)
		}
		pkg = name
	}
	if eco == "python" {
		pkg, name = distributionKey(pkg), distributionKey(name)
	}
	if !validDownstreamPackage(eco, pkg) {
		return "", "", producerRepo, producerCommonDir, producerRoot, fmt.Errorf("invalid %s package name %q", eco, pkg)
	}
	if dir != "." && name == pkg {
		producerRoot = dir
		producerCommonDir = resolveGitCommonDir(ctx, dir)
		if raw, rerr := git(ctx, dir, nil, "config", "--get", "remote.origin.url"); rerr == nil {
			producerRepo, _, _ = remoteName(strings.TrimSpace(string(raw)))
		}
	}
	return eco, pkg, producerRepo, producerCommonDir, producerRoot, nil
}

func readRootManifestFiles(dir string) (tree, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := tree{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if name == "package.json" || name == "pyproject.toml" || name == "go.mod" || name == "Cargo.toml" || strings.HasSuffix(name, ".gemspec") {
			data, rerr := readBoundedFile(filepath.Join(dir, name), discoverRawBodyLimit)
			if rerr == nil {
				files[name] = regularFile(data)
			}
		}
	}
	return files, nil
}

func executeAutoDiscover(ctx context.Context, client *http.Client, o autoDiscoverOptions, hOverride *discoveryHTTPClient) (autoDiscoverReport, error) {
	started := time.Now()
	report := autoDiscoverReport{
		Version:   1,
		Command:   "discover",
		Sources:   []discoverySourceSummary{},
		Consumers: []discoveredConsumer{},
		Verdict:   "incomplete",
		Note:      autoDiscoverNote,
	}

	eco, pkg, producerRepo, producerCommonDir, producerRoot, err := inferProducerFromCWD(ctx, o.eco, o.pkg)
	if err != nil {
		return report, err
	}
	report.Ecosystem = eco
	report.Package = pkg

	// Source selection:
	// - No explicit source flags -> default public sources (registry + github).
	// - Only --local DIR -> offline local-only discovery (zero network calls).
	useRegistry := o.registry
	useGitHub := o.github
	useLocal := len(o.localDirs) > 0
	if !useRegistry && !useGitHub && !useLocal {
		useRegistry = true
		useGitHub = true
	}

	// Only resolve GitHub tokens or create an HTTP client when a networked source is enabled.
	var h *discoveryHTTPClient
	if useRegistry || useGitHub {
		if hOverride != nil {
			h = hOverride.withDefaults()
		} else {
			cacheDir := o.cacheDir
			if cacheDir == "" && !o.noCache {
				cacheDir = defaultDiscoverCacheDir()
			}
			token, _ := resolveGitHubToken(ctx)
			h = newDiscoveryHTTPClient(client, token, cacheDir, o.noCache)
		}
	}

	if o.limit <= 0 {
		o.limit = defaultAutoDiscoverLimit
	}

	if o.inspectLimit == 0 {
		o.inspectLimit = o.limit
	}

	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		providerRs = map[string]discoveryProviderResult{}
		order      []string
	)
	runProvider := func(key string, fn func() discoveryProviderResult) {
		order = append(order, key)
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := fn()
			if err := ctx.Err(); err != nil {
				res.Summary.inspectionFailed(err)
			}
			mu.Lock()
			providerRs[key] = res
			mu.Unlock()
		}()
	}

	if useRegistry {
		prov := registryProviderForEcosystem(eco)
		runProvider("registry", func() discoveryProviderResult {
			return prov.Discover(ctx, h, pkg, producerRepo, o.inspectLimit)
		})
	}
	if useGitHub {
		runProvider("github", func() discoveryProviderResult {
			return discoverGitHubCodeConsumers(ctx, h, eco, pkg, producerRepo, o.inspectLimit)
		})
		runProvider("github_topic", func() discoveryProviderResult {
			return discoverGitHubTopicOptIns(ctx, h, eco, pkg, producerRepo, o.inspectLimit)
		})
	}
	if useLocal {
		runProvider("local", func() discoveryProviderResult {
			return discoverLocalConsumers(ctx, o.localDirs, eco, pkg, producerCommonDir, producerRoot, o.inspectLimit)
		})
	}
	wg.Wait()

	var allConsumers []discoveredConsumer
	okSources := 0
	partialOrFailed := 0
	var primaryErrs []string

	for _, key := range order {
		pr := providerRs[key]
		report.Sources = append(report.Sources, pr.Summary)
		allConsumers = append(allConsumers, pr.Consumers...)
		switch pr.Summary.Status {
		case "ok":
			okSources++
		case "partial":
			okSources++
			partialOrFailed++
			if pr.Summary.Error != "" {
				primaryErrs = append(primaryErrs, pr.Summary.Label+": "+pr.Summary.Error)
			}
		default:
			partialOrFailed++
			if pr.Summary.Error != "" {
				primaryErrs = append(primaryErrs, pr.Summary.Label+": "+pr.Summary.Error)
			}
		}
	}

	merged := mergeAndRankConsumers(allConsumers)
	computeIncrementalCoverage(report.Sources, merged)
	report.Summary = summarizeDiscoveredConsumers(merged)
	if len(merged) > o.limit {
		merged = merged[:o.limit]
	}
	report.Consumers = merged
	report.DurationMS = time.Since(started).Milliseconds()

	if err := ctx.Err(); err != nil {
		return report, err
	}
	if okSources == 0 {
		report.Verdict = "incomplete"
		if len(primaryErrs) > 0 {
			return report, errors.New(strings.Join(primaryErrs, "; "))
		}
		return report, errors.New("all discovery sources failed")
	}
	if partialOrFailed > 0 {
		report.Verdict = "partial"
	} else {
		report.Verdict = "discovered"
	}
	return report, nil
}

func consumerDedupKey(c discoveredConsumer) string {
	wd := path.Clean(c.Workdir)
	if wd == "" {
		wd = "."
	}
	if c.Repository != "" {
		return "repo:" + strings.ToLower(c.Repository) + ":" + wd
	}
	if c.LocalPath != "" {
		return "local:" + filepath.Clean(c.LocalPath) + ":" + wd
	}
	return "pkg:" + strings.ToLower(c.PackageName)
}

func statusPriority(status, configSource string) int {
	switch status {
	case "configured":
		return 0
	case "inferred":
		if configSource == "ci" {
			return 1
		}
		return 2
	case "unsupported":
		return 3
	default:
		return 4
	}
}

func mergeTwoConsumers(a, b discoveredConsumer) discoveredConsumer {
	// Prefer stronger status, then verified dependencies, then a local checkout.
	primary, secondary := a, b
	pa, pb := statusPriority(a.Status, a.ConfigSource), statusPriority(b.Status, b.ConfigSource)
	if pb < pa || (pb == pa && b.Dependency.Found && !a.Dependency.Found) ||
		(pb == pa && a.Dependency.Found == b.Dependency.Found && b.LocalPath != "" && a.LocalPath == "") {
		primary, secondary = b, a
	}
	out := primary
	out.Sources = uniqueSortedStrings(append(slices.Clone(primary.Sources), secondary.Sources...))
	// A local checkout can differ even at the same commit. Preserve one
	// snapshot and only enrich it with release details for that public SHA.
	out.Stars = max(primary.Stars, secondary.Stars)
	if out.LocalPath == "" && secondary.LocalPath == "" && out.Revision != "" &&
		out.Revision == secondary.Revision && out.PackageName == "" {
		out.PackageName, out.PackageVersion, out.Downloads = secondary.PackageName, secondary.PackageVersion, secondary.Downloads
	}
	return out
}

func mergeAndRankConsumers(in []discoveredConsumer) []discoveredConsumer {
	byKey := map[string]discoveredConsumer{}
	for _, c := range in {
		if c.Workdir == "" {
			c.Workdir = "."
		}
		key := consumerDedupKey(c)
		if existing, ok := byKey[key]; ok {
			byKey[key] = mergeTwoConsumers(existing, c)
		} else {
			c.Sources = uniqueSortedStrings(c.Sources)
			byKey[key] = c
		}
	}
	out := make([]discoveredConsumer, 0, len(byKey))
	for _, c := range byKey {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b discoveredConsumer) int {
		if a.Dependency.Found != b.Dependency.Found {
			if a.Dependency.Found {
				return -1
			}
			return 1
		}
		pa, pb := statusPriority(a.Status, a.ConfigSource), statusPriority(b.Status, b.ConfigSource)
		if pa != pb {
			if pa < pb {
				return -1
			}
			return 1
		}
		if a.Dependency.Direct != b.Dependency.Direct {
			if a.Dependency.Direct {
				return -1
			}
			return 1
		}
		aLocal, bLocal := a.LocalPath != "", b.LocalPath != ""
		if aLocal != bLocal {
			if aLocal {
				return -1
			}
			return 1
		}
		if a.Stars != b.Stars {
			if a.Stars > b.Stars {
				return -1
			}
			return 1
		}
		if a.Downloads != b.Downloads {
			if a.Downloads > b.Downloads {
				return -1
			}
			return 1
		}
		return strings.Compare(consumerDisplayName(a), consumerDisplayName(b))
	})
	return out
}

func computeIncrementalCoverage(sources []discoverySourceSummary, merged []discoveredConsumer) {
	uniqueCounts := map[string]int{}
	for _, c := range merged {
		if len(c.Sources) == 1 {
			uniqueCounts[c.Sources[0]]++
		}
	}
	for i := range sources {
		sources[i].UniqueToSource = uniqueCounts[sources[i].Source]
	}
}

func summarizeDiscoveredConsumers(consumers []discoveredConsumer) discoverSummaryStats {
	var s discoverSummaryStats
	s.UniqueConsumers = len(consumers)
	for _, c := range consumers {
		if c.Dependency.Found {
			s.VerifiedDependencies++
			if c.Dependency.Direct {
				s.DirectDependencies++
			} else {
				s.TransitiveDependencies++
			}
		}
		if c.TestFramework != "" && c.TestFramework != "None" && c.TestFramework != "Unknown" {
			s.WithTests++
		}
		switch c.Status {
		case "configured":
			s.Configured++
			s.Supported++
		case "inferred":
			s.Inferred++
			s.Supported++
		case "unsupported":
			s.Unsupported++
		default:
			s.Insufficient++
		}
	}
	return s
}

func consumerDisplayName(c discoveredConsumer) string {
	base := c.Repository
	if base == "" {
		base = c.LocalPath
	}
	if base == "" {
		base = c.PackageName
	}
	if c.Workdir != "" && c.Workdir != "." {
		return base + " (" + c.Workdir + ")"
	}
	return base
}
