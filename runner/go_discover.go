package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/modfile"
)

const (
	defaultPublicGoDiscoveryLimit = 10
	maxPublicGoDiscoveryLimit     = 15
	maxGapFillSymbols             = 3
	maxGapFillResults             = 3
	defaultSymbolCacheTTL         = 24 * time.Hour
	goDiscoverySignalNote         = "Static Go API discovery signals only; never a confirmed check verdict. Confirmed regressions require running verified tests under unmodified go.mod and go.sum."
)

var exportedGoIdentRe = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{0,60}$`)

type goPublicCandidate struct {
	Repository        string           `json:"repository"`
	CanonicalModule   string           `json:"canonical_module"`
	Version           string           `json:"version,omitempty"`
	Stars             int              `json:"stars"`
	Dependents        int              `json:"dependents"`
	Scorecard         float64          `json:"scorecard,omitempty"`
	Requires          int              `json:"requires"`
	LinkedTests       int              `json:"linked_tests"`
	TestNames         []string         `json:"test_names,omitempty"`
	Symbols           []string         `json:"symbols,omitempty"`
	MatchedGapSymbols []string         `json:"matched_gap_symbols,omitempty"`
	DiscoverySource   string           `json:"discovery_source,omitempty"`
	VanitySource      string           `json:"vanity_source,omitempty"`
	AdmissionRank     int              `json:"admission_rank,omitempty"`
	DiversityScore    float64          `json:"diversity_score,omitempty"`
	NewSymbols        int              `json:"new_symbols,omitempty"`
	Reasons           []string         `json:"reasons,omitempty"`
	DropReason        string           `json:"drop_reason,omitempty"`
	RangeStats        *goRangeZipStats `json:"range_stats,omitempty"`
}

type goSymbolGapSuggestion struct {
	Repository     string   `json:"repository"`
	MatchedSymbols []string `json:"matched_symbols"`
	PackageDir     string   `json:"package_dir,omitempty"`
	HasTestMatch   bool     `json:"has_test_match"`
	Stars          int      `json:"stars"`
	Status         string   `json:"status"`
	Reason         string   `json:"reason"`
}

type goPublicDiscoveryReport struct {
	Version         int                     `json:"version"`
	Module          string                  `json:"module"`
	ProducerVersion string                  `json:"producer_version,omitempty"`
	Selected        []goPublicCandidate     `json:"selected"`
	Dropped         []goPublicCandidate     `json:"dropped,omitempty"`
	GapSuggestions  []goSymbolGapSuggestion `json:"gap_suggestions,omitempty"`
	Note            string                  `json:"note"`
	Error           string                  `json:"error,omitempty"`
}

type goPublicConsumerUsage struct {
	CanonicalModule string
	Requires        int
	Symbols         []string
	TestNames       []string
	LinkedTests     int
	SelfCopy        bool
}

func matchesProducerSymbol(sym, producerModule string) bool {
	if sym == "" || producerModule == "" {
		return false
	}
	if !strings.HasPrefix(sym, producerModule) {
		return false
	}
	rest := sym[len(producerModule):]
	return strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "/")
}

func isProducerModuleCopy(consumerModule, producerModule string) bool {
	c := strings.ToLower(strings.TrimSpace(consumerModule))
	p := strings.ToLower(strings.TrimSpace(producerModule))
	if c == "" || p == "" {
		return false
	}
	return c == p || strings.HasPrefix(c, p+"/")
}

// extractGoUpstreamUsage analyzes a consumer Go module statically using Commitkin's
// topological AST + go/types analyzer (reusing inspectGoModule from go_api.go) to
// extract distinct upstream exported symbols referenced, uncapped static Test* names,
// and tests statically reaching those upstream calls.
func extractGoUpstreamUsage(producerModule string, producerSrc, consumerSrc *goModuleSource) *goPublicConsumerUsage {
	if consumerSrc == nil {
		return &goPublicConsumerUsage{}
	}
	out := &goPublicConsumerUsage{
		CanonicalModule: consumerSrc.Module,
		Requires:        consumerSrc.Requires,
		SelfCopy:        isProducerModuleCopy(consumerSrc.Module, producerModule),
	}
	if out.SelfCopy {
		return out
	}

	res := goTypeResolver{}
	if producerSrc != nil {
		inspectGoModule(res, producerSrc, true, false, nil)
	}
	analysis := inspectGoModule(res, consumerSrc, false, true, nil)
	out.TestNames = analysis.TestNames

	symSet := map[string]bool{}
	fnTouched := map[string]bool{}
	pkgInitTouched := map[string]bool{}
	reverseCalls := map[string]map[string]bool{}

	recordSym := func(fnName, pkg string, isInit bool, sym string) {
		if !matchesProducerSymbol(sym, producerModule) {
			return
		}
		// Keep only exported symbols (last segment starts with uppercase ASCII).
		parts := strings.Split(sym, ".")
		last := parts[len(parts)-1]
		if !exportedGoIdentRe.MatchString(last) {
			return
		}
		symSet[sym] = true
		fnTouched[fnName] = true
		if isInit {
			pkgInitTouched[baseImportPath(pkg)] = true
		}
	}

	for _, fn := range analysis.Functions {
		for _, c := range fn.Calls {
			recordSym(fn.Name, fn.Package, fn.Init, c)
			if strings.HasPrefix(c, consumerSrc.Module+".") || strings.HasPrefix(c, consumerSrc.Module+"/") {
				if reverseCalls[c] == nil {
					reverseCalls[c] = map[string]bool{}
				}
				reverseCalls[c][fn.Name] = true
			}
		}
		for _, t := range fn.Types {
			recordSym(fn.Name, fn.Package, fn.Init, t)
		}
		for _, d := range fn.DataRefs {
			recordSym(fn.Name, fn.Package, fn.Init, d)
		}
		for _, p := range fn.Positional {
			recordSym(fn.Name, fn.Package, fn.Init, p)
		}
		for _, k := range fn.Keyed {
			recordSym(fn.Name, fn.Package, fn.Init, k)
		}
		for _, e := range fn.EmptyLits {
			recordSym(fn.Name, fn.Package, fn.Init, e)
		}
	}

	// Fallback AST selector scan for opaque producer packages (when producer source wasn't
	// loaded or a subpackage wasn't present in producerSrc): match pkgAlias.ExportedIdent.
	collectOpaqueProducerSelectors(producerModule, consumerSrc, symSet, fnTouched, pkgInitTouched)

	// Propagate touched status backward through intra-module calls to count linked tests.
	queue := sortedMapKeys(fnTouched)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for caller := range reverseCalls[cur] {
			if !fnTouched[caller] {
				fnTouched[caller] = true
				queue = append(queue, caller)
			}
		}
	}

	linked := map[string]bool{}
	for _, fn := range analysis.Functions {
		if !fn.Test {
			continue
		}
		if fnTouched[fn.Name] || pkgInitTouched[baseImportPath(fn.Package)] {
			linked[fn.Name] = true
		}
	}
	out.Symbols = sortedMapKeys(symSet)
	out.LinkedTests = len(linked)
	return out
}

func collectOpaqueProducerSelectors(producerModule string, consumerSrc *goModuleSource, symSet, fnTouched, pkgInitTouched map[string]bool) {
	fset := token.NewFileSet()
	names := make([]string, 0, len(consumerSrc.Files))
	for name := range consumerSrc.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		src := consumerSrc.Files[name]
		if !matchesTypeCheckPlatform(name, src, nil) {
			continue
		}
		file, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		aliasToImport := map[string]string{}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, "\"`")
			if impPath != producerModule && !strings.HasPrefix(impPath, producerModule+"/") {
				continue
			}
			alias := path.Base(impPath)
			if imp.Name != nil && imp.Name.Name != "" && imp.Name.Name != "_" && imp.Name.Name != "." {
				alias = imp.Name.Name
			}
			aliasToImport[alias] = impPath
		}
		if len(aliasToImport) == 0 {
			continue
		}
		dir := path.Dir(name)
		pkg := consumerSrc.Module
		if dir != "." && dir != "" {
			pkg = path.Join(consumerSrc.Module, dir)
		}
		if strings.HasSuffix(file.Name.Name, "_test") {
			pkg += "_test"
		}
		for _, decl := range file.Decls {
			var ownerFn string
			isInit := false
			switch d := decl.(type) {
			case *ast.GenDecl:
				isInit = true
				ownerFn = pkg + ".$init"
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == "init" {
					isInit = true
					ownerFn = pkg + ".$init"
				} else if d.Recv == nil {
					ownerFn = pkg + "." + d.Name.Name
				}
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || !sel.Sel.IsExported() {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				if impPath, found := aliasToImport[id.Name]; found {
					symSet[impPath+"."+sel.Sel.Name] = true
					if ownerFn != "" {
						fnTouched[ownerFn] = true
					}
					if isInit {
						pkgInitTouched[baseImportPath(pkg)] = true
					}
				}
				return true
			})
		}
	}
}

// deduplicatePublicGoConsumers removes producer self-copies, duplicate canonical go.mod
// module paths (preferring canonical module owners then stars), and clone test suites
// with uncapped static Test* Jaccard similarity > 0.70 (when both have >= 5 tests).
func deduplicatePublicGoConsumers(producerModule string, candidates []goPublicCandidate) (kept, dropped []goPublicCandidate) {
	ordered := append([]goPublicCandidate(nil), candidates...)
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		aOwner := isCanonicalGoModuleOwner(a.Repository, a.CanonicalModule)
		bOwner := isCanonicalGoModuleOwner(b.Repository, b.CanonicalModule)
		if aOwner != bOwner {
			return aOwner
		}
		if a.Stars != b.Stars {
			return a.Stars > b.Stars
		}
		if len(a.TestNames) != len(b.TestNames) {
			return len(a.TestNames) > len(b.TestNames)
		}
		return strings.ToLower(a.Repository) < strings.ToLower(b.Repository)
	})

	type keptSuite struct {
		repo  string
		tests []string
	}
	seenRepos := map[string]bool{}
	seenModules := map[string]string{}
	var seenSuites []keptSuite

	for _, c := range ordered {
		repoKey := strings.ToLower(strings.TrimSpace(c.Repository))
		if repoKey == "" || seenRepos[repoKey] {
			c.DropReason = "duplicate_repo"
			dropped = append(dropped, c)
			continue
		}
		if isProducerModuleCopy(c.CanonicalModule, producerModule) {
			c.DropReason = "producer_module_copy"
			dropped = append(dropped, c)
			continue
		}
		modKey := strings.ToLower(strings.TrimSpace(c.CanonicalModule))
		if modKey != "" {
			if primary, exists := seenModules[modKey]; exists {
				c.DropReason = "duplicate_module:" + primary
				dropped = append(dropped, c)
				continue
			}
		}
		if len(c.TestNames) >= goCloneMinTests {
			dupReason := ""
			for _, prev := range seenSuites {
				if len(prev.tests) < goCloneMinTests {
					continue
				}
				if sim := goTestJaccard(c.TestNames, prev.tests); sim > goCloneJaccardThreshold {
					dupReason = fmt.Sprintf("clone_jaccard:%s:%.3f", prev.repo, sim)
					break
				}
			}
			if dupReason != "" {
				c.DropReason = dupReason
				dropped = append(dropped, c)
				continue
			}
		}

		seenRepos[repoKey] = true
		if modKey != "" {
			seenModules[modKey] = c.Repository
		}
		seenSuites = append(seenSuites, keptSuite{repo: c.Repository, tests: c.TestNames})
		kept = append(kept, c)
	}
	return kept, dropped
}

// selectDiversePublicGoConsumers greedily selects up to limit deduplicated consumers
// maximizing distinct upstream exported symbols covered (IDF + harmonic diminishing returns
// alpha=0.5), weighted by popularity, dependents, linked tests, and soft dependency cost.
func selectDiversePublicGoConsumers(candidates []goPublicCandidate, limit int, targetSymbols []string) []goPublicCandidate {
	if limit <= 0 || len(candidates) == 0 {
		return nil
	}
	if limit > maxPublicGoDiscoveryLimit {
		limit = maxPublicGoDiscoveryLimit
	}
	targetSet := make(map[string]bool, len(targetSymbols))
	for _, s := range targetSymbols {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			targetSet[trimmed] = true
		}
	}

	docFreq := map[string]int{}
	for _, c := range candidates {
		seen := map[string]bool{}
		for _, s := range c.Symbols {
			if !seen[s] {
				seen[s] = true
				docFreq[s]++
			}
		}
	}
	nDocs := max(1, len(candidates))
	seenSyms := map[string]int{}
	remaining := append([]goPublicCandidate(nil), candidates...)
	selected := make([]goPublicCandidate, 0, min(limit, len(candidates)))

	for len(remaining) > 0 && len(selected) < limit {
		bestIdx := -1
		bestScore := -1.0
		bestNew := 0

		for i, c := range remaining {
			symGain := 0.0
			newCnt := 0
			uniq := map[string]bool{}
			for _, s := range c.Symbols {
				if uniq[s] {
					continue
				}
				uniq[s] = true
				cnt := seenSyms[s]
				if cnt == 0 {
					newCnt++
				}
				idf := 1.0 + math.Log2(1.0+float64(nDocs)/float64(1+docFreq[s]))
				w := idf
				if targetSet[s] {
					w *= 4.0
				}
				symGain += w / math.Pow(1.0+float64(cnt), goDiminishingAlpha)
			}
			popMult := 1.0 + 0.15*math.Log2(1.0+float64(max(0, c.Stars))) + 0.08*math.Log2(1.0+float64(max(0, c.Dependents)))
			if c.Scorecard > 0 {
				popMult *= 1.0 + 0.03*min(10.0, c.Scorecard)
			}
			testBonus := 1.0 + 0.10*math.Log2(1.0+float64(max(0, c.LinkedTests)))
			costMult := goDepCostWeight(c.Requires)
			score := (symGain + 0.25) * popMult * testBonus * costMult

			if bestIdx < 0 || score > bestScore ||
				(score == bestScore && (c.Stars > remaining[bestIdx].Stars ||
					(c.Stars == remaining[bestIdx].Stars && strings.ToLower(c.Repository) < strings.ToLower(remaining[bestIdx].Repository)))) {
				bestIdx = i
				bestScore = score
				bestNew = newCnt
			}
		}

		chosen := remaining[bestIdx]
		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
		uniq := map[string]bool{}
		for _, s := range chosen.Symbols {
			if !uniq[s] {
				uniq[s] = true
				seenSyms[s]++
			}
		}
		chosen.DiversityScore = math.Round(bestScore*10000) / 10000
		chosen.NewSymbols = bestNew
		chosen.AdmissionRank = len(selected) + 1
		chosen.Reasons = buildCandidateReasons(chosen, targetSet)
		if chosen.DiscoverySource == "" {
			chosen.DiscoverySource = "automatic"
		}
		selected = append(selected, chosen)
	}
	return selected
}

func buildCandidateReasons(c goPublicCandidate, targetSet map[string]bool) []string {
	var reasons []string
	if c.NewSymbols > 0 {
		reasons = append(reasons, fmt.Sprintf("Covers %d new exported symbol(s) (%d total)", c.NewSymbols, len(c.Symbols)))
	} else if len(c.Symbols) > 0 {
		reasons = append(reasons, fmt.Sprintf("References %d exported symbol(s)", len(c.Symbols)))
	}
	if len(targetSet) > 0 {
		matched := 0
		for _, s := range c.Symbols {
			if targetSet[s] {
				matched++
			}
		}
		if matched > 0 {
			reasons = append(reasons, fmt.Sprintf("Matches %d target symbol(s)", matched))
		}
	}
	if c.LinkedTests > 0 {
		reasons = append(reasons, fmt.Sprintf("%d test(s) statically reach module APIs", c.LinkedTests))
	}
	if c.Stars > 0 {
		reasons = append(reasons, fmt.Sprintf("%d GitHub stars", c.Stars))
	}
	if c.Scorecard > 0 {
		reasons = append(reasons, fmt.Sprintf("OpenSSF Scorecard %.1f/10 via deps.dev", c.Scorecard))
	}
	if c.Dependents > 0 {
		reasons = append(reasons, fmt.Sprintf("%d dependents", c.Dependents))
	}
	return reasons
}

// fetchProxyLatestVersion fetches the latest published version of a Go module from proxy.golang.org.
func fetchProxyLatestVersion(ctx context.Context, modPath string, cfg goDiscoveryHTTPConfig) (string, error) {
	cfg = cfg.withDefaults()
	u, err := buildGoProxyURL(cfg.ProxyBase, modPath, "", "@latest")
	if err != nil {
		return "", err
	}
	st, _, body, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, u, nil, 64<<10)
	if err != nil {
		return "", err
	}
	if st != http.StatusOK {
		return "", fmt.Errorf("proxy @latest returned HTTP %d", st)
	}
	var payload struct {
		Version string `json:"Version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Version == "" {
		return "", errors.New("invalid proxy @latest response")
	}
	return payload.Version, nil
}

type depsDevMetadata struct {
	SourceRepo     string
	StarsCount     int
	ForksCount     int
	ScorecardScore float64
}

// fetchDepsDevMetadata queries the supported deps.dev v3 package-version and project APIs
// for a Go module's authoritative SOURCE_REPO relation, stars count, and OpenSSF Scorecard score.
func fetchDepsDevMetadata(ctx context.Context, modPath, ver string, cfg goDiscoveryHTTPConfig) depsDevMetadata {
	cfg = cfg.withDefaults()
	if modPath == "" || ver == "" {
		return depsDevMetadata{}
	}
	verURL := fmt.Sprintf("%s/v3/systems/go/packages/%s/versions/%s",
		strings.TrimRight(cfg.DepsDevBase, "/"),
		url.PathEscape(modPath),
		url.PathEscape(ver),
	)
	st, _, body, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, verURL, nil, 512<<10)
	if err != nil || st != http.StatusOK {
		return depsDevMetadata{}
	}
	var verPayload struct {
		RelatedProjects []struct {
			ProjectKey struct {
				ID string `json:"id"`
			} `json:"projectKey"`
			RelationType string `json:"relationType"`
		} `json:"relatedProjects"`
	}
	if json.Unmarshal(body, &verPayload) != nil {
		return depsDevMetadata{}
	}
	var projectID string
	for _, rp := range verPayload.RelatedProjects {
		if rp.RelationType == "SOURCE_REPO" && rp.ProjectKey.ID != "" {
			projectID = rp.ProjectKey.ID
			break
		}
	}
	if projectID == "" {
		return depsDevMetadata{}
	}
	out := depsDevMetadata{}
	if m := githubPathRegexp.FindStringSubmatch(projectID); len(m) == 2 {
		out.SourceRepo = strings.ToLower(m[1])
	}
	projURL := fmt.Sprintf("%s/v3/projects/%s",
		strings.TrimRight(cfg.DepsDevBase, "/"),
		url.PathEscape(projectID),
	)
	st, _, pbody, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, projURL, nil, 512<<10)
	if err != nil || st != http.StatusOK {
		return out
	}
	var projPayload struct {
		StarsCount int `json:"starsCount"`
		ForksCount int `json:"forksCount"`
		Scorecard  *struct {
			OverallScore float64 `json:"overallScore"`
		} `json:"scorecard"`
	}
	if json.Unmarshal(pbody, &projPayload) == nil {
		out.StarsCount = projPayload.StarsCount
		out.ForksCount = projPayload.ForksCount
		if projPayload.Scorecard != nil && projPayload.Scorecard.OverallScore > 0 {
			out.ScorecardScore = projPayload.Scorecard.OverallScore
		}
	}
	return out
}

// fetchGitHubGoModModule reads the matched go.mod file from a public GitHub repository
// to obtain its exact declared module path (preserving /v2+ suffixes, nested module paths,
// vanity paths, and case) and confirm it requires producerModule.
func fetchGitHubGoModModule(ctx context.Context, repo, manifestPath, producerModule string, cfg goDiscoveryHTTPConfig) (string, bool) {
	cfg = cfg.withDefaults()
	if !validRepo(repo) || manifestPath == "" {
		return "", false
	}
	cleanPath := path.Clean(strings.TrimPrefix(manifestPath, "/"))
	if cleanPath == "." || strings.HasPrefix(cleanPath, "..") || path.Base(cleanPath) != "go.mod" {
		return "", false
	}
	segments := strings.Split(cleanPath, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	u := fmt.Sprintf("%s/repos/%s/contents/%s", strings.TrimRight(cfg.GitHubBase, "/"), repo, strings.Join(segments, "/"))
	headers := githubSearchHeaders(cfg.GitHubToken)
	headers["Accept"] = "application/vnd.github.raw+json"
	st, _, body, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, u, headers, goDiscoverySingleFileCap)
	if err != nil || st != http.StatusOK {
		return "", false
	}
	mf, err := modfile.Parse(cleanPath, body, nil)
	if err != nil || mf.Module == nil || mf.Module.Mod.Path == "" {
		return "", false
	}
	requiresProducer := false
	for _, req := range mf.Require {
		if req.Mod.Path == producerModule {
			requiresProducer = true
			break
		}
	}
	return mf.Module.Mod.Path, requiresProducer
}

type goSymbolLookupCacheEntry struct {
	Status    string               `json:"status"`
	FetchedAt int64                `json:"fetched_at"`
	Items     []goCodeSearchResult `json:"items"`
}

type goCodeSearchResult struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	PkgDir     string `json:"pkg_dir"`
	IsTest     bool   `json:"is_test"`
}

// goSymbolLookupCache provides bounded, TTL-backed caching for lazy on-demand symbol lookups
// so repeat queries cost 0 GitHub search requests.
type goSymbolLookupCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	path    string
	entries map[string]goSymbolLookupCacheEntry
}

func newGoSymbolLookupCache(filePath string, ttl time.Duration) *goSymbolLookupCache {
	if ttl <= 0 {
		ttl = defaultSymbolCacheTTL
	}
	c := &goSymbolLookupCache{
		ttl:     ttl,
		path:    filePath,
		entries: map[string]goSymbolLookupCacheEntry{},
	}
	if filePath != "" {
		if data, err := os.ReadFile(filePath); err == nil {
			_ = json.Unmarshal(data, &c.entries)
		}
	}
	return c
}

func (c *goSymbolLookupCache) get(key string, now time.Time) ([]goCodeSearchResult, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if now.Unix()-e.FetchedAt > int64(c.ttl.Seconds()) {
		delete(c.entries, key)
		return nil, false
	}
	return e.Items, true
}

func (c *goSymbolLookupCache) put(key, status string, items []goCodeSearchResult, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) > 500 {
		// Evict expired entries first, then reset if still full.
		cutoff := now.Unix() - int64(c.ttl.Seconds())
		for k, v := range c.entries {
			if v.FetchedAt < cutoff {
				delete(c.entries, k)
			}
		}
		if len(c.entries) > 500 {
			c.entries = map[string]goSymbolLookupCacheEntry{}
		}
	}
	c.entries[key] = goSymbolLookupCacheEntry{
		Status:    status,
		FetchedAt: now.Unix(),
		Items:     items,
	}
	if c.path != "" {
		if data, err := json.Marshal(c.entries); err == nil {
			_ = os.WriteFile(c.path, data, 0o600)
		}
	}
}

func githubSearchHeaders(token string) map[string]string {
	h := map[string]string{
		"Accept": "application/vnd.github+json",
	}
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	return h
}

// splitGoSymbolForSearch splits a qualified symbol like
// "github.com/spf13/cobra.Command.ExecuteContext" or "github.com/spf13/cobra/doc.GenMarkdown"
// into its Go package import path and exported short symbol identifier.
func splitGoSymbolForSearch(producerModule, symbol string) (pkgImport, shortSym string, ok bool) {
	sym := strings.TrimSpace(symbol)
	if !matchesProducerSymbol(sym, producerModule) {
		return "", "", false
	}
	rest := sym[len(producerModule):]
	var pkg string
	var member string
	if strings.HasPrefix(rest, ".") {
		pkg = producerModule
		member = rest[1:]
	} else {
		// rest starts with "/" e.g. "/doc.GenMarkdown" or "/sub/pkg.Type.Method"
		dot := strings.IndexByte(rest, '.')
		if dot <= 1 {
			return "", "", false
		}
		pkg = producerModule + rest[:dot]
		member = rest[dot+1:]
	}
	parts := strings.Split(member, ".")
	short := parts[len(parts)-1]
	if !exportedGoIdentRe.MatchString(short) {
		return "", "", false
	}
	return pkg, short, true
}

func searchGitHubCode(ctx context.Context, query string, producerOwner string, cfg goDiscoveryHTTPConfig, cache *goSymbolLookupCache) ([]goCodeSearchResult, bool, error) {
	cfg = cfg.withDefaults()
	sum := sha256.Sum256([]byte(query))
	key := hex.EncodeToString(sum[:12])
	now := time.Now()
	if cached, ok := cache.get(key, now); ok {
		return cached, false, nil
	}

	u := fmt.Sprintf("%s/search/code?q=%s&per_page=25",
		strings.TrimRight(cfg.GitHubBase, "/"),
		url.QueryEscape(query),
	)
	st, hdrs, body, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, u, githubSearchHeaders(cfg.GitHubToken), 2<<20)
	if err != nil {
		return nil, false, err
	}
	if st == http.StatusForbidden || st == http.StatusTooManyRequests {
		// Respect rate limit immediately without spinning.
		return nil, true, fmt.Errorf("GitHub code search rate limited (HTTP %d, retry-after=%s)", st, hdrs.Get("Retry-After"))
	}
	if st != http.StatusOK {
		cache.put(key, fmt.Sprintf("http_%d", st), nil, now)
		return nil, false, fmt.Errorf("GitHub code search returned HTTP %d", st)
	}

	var payload struct {
		Items []struct {
			Path       string `json:"path"`
			Repository struct {
				FullName string `json:"full_name"`
				Fork     bool   `json:"fork"`
				Private  bool   `json:"private"`
			} `json:"repository"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}
	seen := map[[2]string]bool{}
	var results []goCodeSearchResult
	for _, it := range payload.Items {
		full := strings.TrimSpace(it.Repository.FullName)
		if !validRepo(full) || it.Repository.Fork || it.Repository.Private {
			continue
		}
		owner, _, _ := strings.Cut(full, "/")
		if producerOwner != "" && strings.EqualFold(owner, producerOwner) {
			continue
		}
		if strings.Contains(it.Path, "vendor/") || strings.HasPrefix(it.Path, "vendor/") {
			continue
		}
		pkgDir := "."
		if dir := path.Dir(it.Path); dir != "." && dir != "" {
			pkgDir = "./" + dir
		}
		k := [2]string{strings.ToLower(full), pkgDir}
		if seen[k] {
			continue
		}
		seen[k] = true
		results = append(results, goCodeSearchResult{
			Repository: full,
			Path:       it.Path,
			PkgDir:     pkgDir,
			IsTest:     strings.HasSuffix(it.Path, "_test.go"),
		})
	}
	cache.put(key, "ok", results, now)
	return results, false, nil
}

type githubRepoMeta struct {
	FullName      string
	Stars         int
	Archived      bool
	Fork          bool
	Private       bool
	DefaultBranch string
}

func fetchGitHubRepoMeta(ctx context.Context, repo string, cfg goDiscoveryHTTPConfig) (*githubRepoMeta, error) {
	cfg = cfg.withDefaults()
	if !validRepo(repo) {
		return nil, errors.New("invalid repository name")
	}
	u := fmt.Sprintf("%s/repos/%s", strings.TrimRight(cfg.GitHubBase, "/"), repo)
	st, _, body, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, u, githubSearchHeaders(cfg.GitHubToken), 256<<10)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("GitHub repo metadata returned HTTP %d", st)
	}
	var payload struct {
		FullName      string `json:"full_name"`
		Stars         int    `json:"stargazers_count"`
		Archived      bool   `json:"archived"`
		Fork          bool   `json:"fork"`
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return &githubRepoMeta{
		FullName:      payload.FullName,
		Stars:         payload.Stars,
		Archived:      payload.Archived,
		Fork:          payload.Fork,
		Private:       payload.Private,
		DefaultBranch: payload.DefaultBranch,
	}, nil
}

// lookupGoSymbolGapCallers performs bounded, cached, rate-limit-safe GitHub code search
// to suggest 1-3 public Go repositories calling modified exported symbols that 0 enrolled
// or discovered consumers currently reference.
func lookupGoSymbolGapCallers(ctx context.Context, producerModule, producerOwner string, uncoveredSymbols []string, excludeRepos map[string]bool, maxResults int, cfg goDiscoveryHTTPConfig, cache *goSymbolLookupCache) []goSymbolGapSuggestion {
	if maxResults <= 0 || maxResults > maxGapFillResults {
		maxResults = maxGapFillResults
	}
	if cache == nil {
		cache = newGoSymbolLookupCache("", defaultSymbolCacheTTL)
	}

	type repoHit struct {
		repo         string
		symbols      map[string]bool
		pkgDir       string
		hasTestMatch bool
	}
	byRepo := map[string]*repoHit{}
	queried := 0
	seenSym := map[string]bool{}

	for _, sym := range uncoveredSymbols {
		if queried >= maxGapFillSymbols {
			break
		}
		if seenSym[sym] {
			continue
		}
		pkgImport, shortSym, ok := splitGoSymbolForSearch(producerModule, sym)
		if !ok {
			continue
		}
		seenSym[sym] = true
		queried++

		qTest := fmt.Sprintf(`"%s" "%s" language:Go path:*_test.go`, pkgImport, shortSym)
		hits, rateLimited, _ := searchGitHubCode(ctx, qTest, producerOwner, cfg, cache)
		if rateLimited {
			break
		}
		if len(hits) == 0 {
			qAny := fmt.Sprintf(`"%s" "%s" language:Go`, pkgImport, shortSym)
			hits, rateLimited, _ = searchGitHubCode(ctx, qAny, producerOwner, cfg, cache)
			if rateLimited {
				break
			}
		}
		for _, h := range hits {
			key := strings.ToLower(h.Repository)
			if excludeRepos[key] {
				continue
			}
			entry := byRepo[key]
			if entry == nil {
				entry = &repoHit{repo: h.Repository, symbols: map[string]bool{}, pkgDir: h.PkgDir}
				byRepo[key] = entry
			}
			entry.symbols[sym] = true
			if h.IsTest {
				entry.hasTestMatch = true
				entry.pkgDir = h.PkgDir
			}
		}
	}

	if len(byRepo) == 0 {
		return nil
	}

	candidates := make([]*repoHit, 0, len(byRepo))
	for _, h := range byRepo {
		candidates = append(candidates, h)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].hasTestMatch != candidates[j].hasTestMatch {
			return candidates[i].hasTestMatch
		}
		if len(candidates[i].symbols) != len(candidates[j].symbols) {
			return len(candidates[i].symbols) > len(candidates[j].symbols)
		}
		return strings.ToLower(candidates[i].repo) < strings.ToLower(candidates[j].repo)
	})

	var suggestions []goSymbolGapSuggestion
	checked := 0
	for _, cand := range candidates {
		if len(suggestions) >= maxResults || checked >= maxResults*3 {
			break
		}
		checked++
		meta, err := fetchGitHubRepoMeta(ctx, cand.repo, cfg)
		if err != nil || meta == nil || meta.Archived || meta.Fork || meta.Private {
			continue
		}
		matched := sortedMapKeys(cand.symbols)
		repoName := cand.repo
		if meta.FullName != "" {
			repoName = meta.FullName
		}
		reason := fmt.Sprintf("References %d uncovered exported symbol(s) (%s)", len(matched), strings.Join(matched, ", "))
		if cand.hasTestMatch {
			reason += " in Go test files"
		}
		suggestions = append(suggestions, goSymbolGapSuggestion{
			Repository:     repoName,
			MatchedSymbols: matched,
			PackageDir:     cand.pkgDir,
			HasTestMatch:   cand.hasTestMatch,
			Stars:          meta.Stars,
			Status:         "suggested",
			Reason:         reason,
		})
	}
	sort.Slice(suggestions, func(i, j int) bool {
		if len(suggestions[i].MatchedSymbols) != len(suggestions[j].MatchedSymbols) {
			return len(suggestions[i].MatchedSymbols) > len(suggestions[j].MatchedSymbols)
		}
		if suggestions[i].Stars != suggestions[j].Stars {
			return suggestions[i].Stars > suggestions[j].Stars
		}
		return strings.ToLower(suggestions[i].Repository) < strings.ToLower(suggestions[j].Repository)
	})
	return suggestions
}

// discoverPublicGoConsumers discovers candidate public Go repositories depending on
// producerModule using GitHub go.mod search + proxy.golang.org HTTP Range ZIP CD
// inspection + deps.dev dependent counts + static AST/go/types analysis + dedup + diversity ranking.
func discoverPublicGoConsumers(ctx context.Context, producerModule, producerOwner string, limit int, targetSymbols []string, cfg goDiscoveryHTTPConfig) goPublicDiscoveryReport {
	cfg = cfg.withDefaults()
	if limit <= 0 {
		limit = defaultPublicGoDiscoveryLimit
	}
	if limit > maxPublicGoDiscoveryLimit {
		limit = maxPublicGoDiscoveryLimit
	}
	report := goPublicDiscoveryReport{
		Version:  1,
		Module:   producerModule,
		Selected: []goPublicCandidate{},
		Note:     goDiscoverySignalNote,
	}
	if _, err := escapeGoModulePath(producerModule); err != nil {
		report.Error = err.Error()
		return report
	}
	if producerOwner == "" {
		if m := githubPathRegexp.FindStringSubmatch(producerModule); len(m) == 2 {
			producerOwner, _, _ = strings.Cut(m[1], "/")
		}
	}

	// Best-effort: fetch producer latest version and source for full go/types resolution.
	var producerSrc *goModuleSource
	if ver, err := fetchProxyLatestVersion(ctx, producerModule, cfg); err == nil {
		report.ProducerVersion = ver
		if src, _, err := fetchGoModuleSourcesRange(ctx, producerModule, ver, cfg); err == nil {
			producerSrc = src
		}
	}

	// Step 1: Discover candidate public Go repos mentioning producerModule in go.mod via GitHub search.
	q := fmt.Sprintf(`"%s" filename:go.mod`, producerModule)
	cache := newGoSymbolLookupCache("", defaultSymbolCacheTTL)
	searchHits, _, searchErr := searchGitHubCode(ctx, q, producerOwner, cfg, cache)
	if len(searchHits) == 0 && searchErr != nil {
		report.Error = searchErr.Error()
		return report
	}

	type cachedModBundle struct {
		ok        bool
		version   string
		usage     *goPublicConsumerUsage
		depsMeta  depsDevMetadata
		vanitySrc string
		rstats    goRangeZipStats
	}
	seenRepos := map[string]bool{}
	modCache := map[string]cachedModBundle{}
	var rawCandidates []goPublicCandidate
	budget := max(limit*3, 20)

	for _, hit := range searchHits {
		if len(rawCandidates) >= budget || ctx.Err() != nil {
			break
		}
		repoName := strings.TrimSpace(hit.Repository)
		owner, _, _ := strings.Cut(repoName, "/")
		if producerOwner != "" && strings.EqualFold(owner, producerOwner) {
			continue
		}
		repoKey := strings.ToLower(repoName)
		if seenRepos[repoKey] {
			continue
		}

		// Read the matched go.mod file to get its exact declared module path (preserving
		// /v2+ major suffixes, nested module paths, vanity domains, and case).
		modPath, requiresProducer := fetchGitHubGoModModule(ctx, repoName, hit.Path, producerModule, cfg)
		if modPath == "" {
			continue
		}
		if !requiresProducer || isProducerModuleCopy(modPath, producerModule) {
			continue
		}
		seenRepos[repoKey] = true

		meta, err := fetchGitHubRepoMeta(ctx, repoName, cfg)
		if err != nil || meta == nil || meta.Archived || meta.Fork || meta.Private {
			continue
		}
		if meta.FullName != "" {
			repoName = meta.FullName
		}

		// Defer module deduplication until deduplicatePublicGoConsumers so a detached mirror
		// appearing earlier in GitHub search cannot displace the canonical module owner.
		modKey := strings.ToLower(modPath)
		bundle, cached := modCache[modKey]
		if !cached {
			if ver, err := fetchProxyLatestVersion(ctx, modPath, cfg); err == nil {
				if src, rstats, err := fetchGoModuleSourcesRange(ctx, modPath, ver, cfg); err == nil {
					usage := extractGoUpstreamUsage(producerModule, producerSrc, src)
					if !usage.SelfCopy && len(usage.Symbols) > 0 {
						_, vanitySrc, _ := resolveGoVanityRepo(ctx, modPath, ver, cfg)
						depsMeta := fetchDepsDevMetadata(ctx, modPath, ver, cfg)
						if vanitySrc == "" && depsMeta.SourceRepo != "" {
							vanitySrc = "deps_dev_source"
						}
						bundle = cachedModBundle{
							ok:        true,
							version:   ver,
							usage:     usage,
							depsMeta:  depsMeta,
							vanitySrc: vanitySrc,
							rstats:    rstats,
						}
					}
				}
			}
			modCache[modKey] = bundle
		}
		if !bundle.ok {
			continue
		}
		stars := max(meta.Stars, bundle.depsMeta.StarsCount)
		statsCopy := bundle.rstats
		rawCandidates = append(rawCandidates, goPublicCandidate{
			Repository:      repoName,
			CanonicalModule: bundle.usage.CanonicalModule,
			Version:         bundle.version,
			Stars:           stars,
			Scorecard:       bundle.depsMeta.ScorecardScore,
			Requires:        bundle.usage.Requires,
			LinkedTests:     bundle.usage.LinkedTests,
			TestNames:       bundle.usage.TestNames,
			Symbols:         bundle.usage.Symbols,
			DiscoverySource: "automatic",
			VanitySource:    bundle.vanitySrc,
			RangeStats:      &statsCopy,
		})
	}

	kept, dropped := deduplicatePublicGoConsumers(producerModule, rawCandidates)
	report.Selected = selectDiversePublicGoConsumers(kept, limit, targetSymbols)
	if len(dropped) > 0 {
		report.Dropped = dropped
	}

	// Step 2: If target symbols were requested and some have 0 hits across selected consumers,
	// run bounded lazy on-demand symbol gap lookup.
	if len(targetSymbols) > 0 {
		covered := map[string]bool{}
		for _, sel := range report.Selected {
			for _, s := range sel.Symbols {
				covered[s] = true
			}
		}
		var uncovered []string
		for _, ts := range targetSymbols {
			if !covered[ts] {
				uncovered = append(uncovered, ts)
			}
		}
		if len(uncovered) > 0 {
			exclude := map[string]bool{}
			for _, sel := range report.Selected {
				exclude[strings.ToLower(sel.Repository)] = true
			}
			report.GapSuggestions = lookupGoSymbolGapCallers(ctx, producerModule, producerOwner, uncovered, exclude, maxGapFillResults, cfg, cache)
		}
	}

	return report
}

// analyzeGoDiscoveryStdinRequest is the offline JSON contract used by Rails (or tooling)
// to invoke Commitkin's compiled Go AST/go/types analyzer and diversity selector without
// duplicating Go type-checking in Ruby.
type analyzeGoDiscoveryStdinRequest struct {
	ProducerModule string                    `json:"producer_module"`
	ProducerFiles  map[string]string         `json:"producer_files,omitempty"`
	TargetSymbols  []string                  `json:"target_symbols,omitempty"`
	Limit          int                       `json:"limit,omitempty"`
	Candidates     []analyzeGoStdinCandidate `json:"candidates"`
}

type analyzeGoStdinCandidate struct {
	Repository   string            `json:"repository"`
	Version      string            `json:"version,omitempty"`
	Stars        int               `json:"stars"`
	Dependents   int               `json:"dependents"`
	Scorecard    float64           `json:"scorecard,omitempty"`
	VanitySource string            `json:"vanity_source,omitempty"`
	GoMod        string            `json:"go_mod"`
	Files        map[string]string `json:"files"`
}

func analyzeGoDiscoveryFromStdin(r io.Reader) goPublicDiscoveryReport {
	report := goPublicDiscoveryReport{
		Version:  1,
		Selected: []goPublicCandidate{},
		Note:     goDiscoverySignalNote,
	}
	const maxInput = 32 << 20
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil || len(data) > maxInput {
		report.Error = "invalid or oversized discovery input"
		return report
	}
	var req analyzeGoDiscoveryStdinRequest
	if err := json.Unmarshal(data, &req); err != nil {
		report.Error = "invalid JSON discovery input"
		return report
	}
	report.Module = req.ProducerModule
	limit := req.Limit
	if limit <= 0 {
		limit = defaultPublicGoDiscoveryLimit
	}
	var producerSrc *goModuleSource
	if len(req.ProducerFiles) > 0 && req.ProducerModule != "" {
		producerSrc = &goModuleSource{
			Module: req.ProducerModule,
			Files:  req.ProducerFiles,
		}
	}

	var analyzed []goPublicCandidate
	var rejected []goPublicCandidate
	for _, cand := range req.Candidates {
		rawFiles := make(map[string][]byte, len(cand.Files)+1)
		rawFiles["go.mod"] = []byte(cand.GoMod)
		for name, content := range cand.Files {
			if name == "go.mod" {
				continue
			}
			rawFiles[name] = []byte(content)
		}
		src, err := buildGoModuleSourceFromFiles(rawFiles)
		if err != nil {
			rejected = append(rejected, goPublicCandidate{
				Repository: cand.Repository,
				DropReason: "invalid_go_mod",
			})
			continue
		}
		usage := extractGoUpstreamUsage(req.ProducerModule, producerSrc, src)
		if usage.SelfCopy {
			rejected = append(rejected, goPublicCandidate{
				Repository:      cand.Repository,
				CanonicalModule: usage.CanonicalModule,
				DropReason:      "producer_module_copy",
			})
			continue
		}
		if len(usage.Symbols) == 0 {
			rejected = append(rejected, goPublicCandidate{
				Repository:      cand.Repository,
				CanonicalModule: usage.CanonicalModule,
				DropReason:      "no_upstream_symbols",
			})
			continue
		}
		analyzed = append(analyzed, goPublicCandidate{
			Repository:      cand.Repository,
			CanonicalModule: usage.CanonicalModule,
			Version:         cand.Version,
			Stars:           cand.Stars,
			Dependents:      cand.Dependents,
			Scorecard:       cand.Scorecard,
			Requires:        usage.Requires,
			LinkedTests:     usage.LinkedTests,
			TestNames:       usage.TestNames,
			Symbols:         usage.Symbols,
			DiscoverySource: "automatic",
			VanitySource:    cand.VanitySource,
		})
	}

	kept, dropped := deduplicatePublicGoConsumers(req.ProducerModule, analyzed)
	report.Selected = selectDiversePublicGoConsumers(kept, limit, req.TargetSymbols)
	dropped = append(rejected, dropped...)
	if len(dropped) > 0 {
		report.Dropped = dropped
	}
	return report
}

// collectUncoveredModifiedGoSymbols returns modified existing exported symbols from apiDiff
// that 0 currently checked consumers matched statically.
func collectUncoveredModifiedGoSymbols(diff *goAPIDiff, risks []*goStaticRisk) []string {
	if diff == nil || len(diff.Changes) == 0 {
		return nil
	}
	matched := map[string]bool{}
	for _, r := range risks {
		if r == nil {
			continue
		}
		for _, sym := range r.MatchedChanges {
			matched[sym] = true
		}
	}
	var uncovered []string
	seen := map[string]bool{}
	for _, ch := range diff.Changes {
		if ch.Action == "added" && ch.Kind != "interface_method" && ch.Kind != "interface_embed" && ch.Kind != "struct_field" {
			continue
		}
		if ch.Symbol == "" || matched[ch.Symbol] || seen[ch.Symbol] {
			continue
		}
		if _, _, ok := splitGoSymbolForSearch(diff.Module, ch.Symbol); ok {
			seen[ch.Symbol] = true
			uncovered = append(uncovered, ch.Symbol)
		}
	}
	sort.Strings(uncovered)
	return uncovered
}

func runDiscover(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	modPath := fs.String("module", "", "Go module path (e.g. github.com/spf13/cobra)")
	limit := fs.Int("limit", defaultPublicGoDiscoveryLimit, "maximum diverse public consumers to select (1-15)")
	symbolsFlag := fs.String("symbols", "", "comma-separated exported symbols to prioritize and gap-fill")
	human := fs.Bool("human", false, "show a readable summary instead of JSON")
	analyzeStdin := fs.Bool("analyze-stdin", false, "read pre-fetched candidate sources as JSON on stdin and analyze offline")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin discover --module <go-module-path> [--limit 10] [--symbols pkg.Sym,...] [--human]")
		fmt.Fprintln(fs.Output(), "For anonymous Python discovery use commitkin discover --package NAME --help.")
		fmt.Fprintln(fs.Output(), "Discover diverse public Go consumers via static AST/go/types analysis and Range-ZIP inspection.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	var report goPublicDiscoveryReport
	if *analyzeStdin {
		report = analyzeGoDiscoveryFromStdin(os.Stdin)
	} else {
		if strings.TrimSpace(*modPath) == "" {
			fmt.Fprintln(os.Stderr, "discover requires --module <go-module-path> or --analyze-stdin")
			return 2
		}
		var targetSymbols []string
		if *symbolsFlag != "" {
			for _, part := range strings.Split(*symbolsFlag, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					targetSymbols = append(targetSymbols, trimmed)
				}
			}
		}
		cfg := goDiscoveryHTTPConfig{
			Client:      client,
			GitHubToken: os.Getenv("GITHUB_TOKEN"),
		}
		report = discoverPublicGoConsumers(ctx, strings.TrimSpace(*modPath), "", *limit, targetSymbols, cfg)
	}

	if *human {
		printGoDiscoveryHuman(report)
	} else if json.NewEncoder(os.Stdout).Encode(report) != nil {
		return 2
	}
	if report.Error != "" {
		return 2
	}
	return 0
}

func printGoDiscoveryHuman(r goPublicDiscoveryReport) {
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
		return
	}
	fmt.Printf("Public Go consumer discovery for %s", r.Module)
	if r.ProducerVersion != "" {
		fmt.Printf(" (%s)", r.ProducerVersion)
	}
	fmt.Printf(" — %d selected\n", len(r.Selected))
	for _, c := range r.Selected {
		fmt.Printf("  #%d %s (%s", c.AdmissionRank, c.Repository, c.CanonicalModule)
		if c.Version != "" {
			fmt.Printf(" %s", c.Version)
		}
		fmt.Printf(") — score %.2f, %d symbols (%d new), %d stars", c.DiversityScore, len(c.Symbols), c.NewSymbols, c.Stars)
		if c.Dependents > 0 {
			fmt.Printf(", %d dependents", c.Dependents)
		}
		fmt.Println()
		if len(c.Reasons) > 0 {
			fmt.Printf("     why: %s\n", strings.Join(c.Reasons, "; "))
		}
	}
	if len(r.GapSuggestions) > 0 {
		fmt.Println("\nUncovered symbol gap suggestions (static signal only):")
		for _, g := range r.GapSuggestions {
			fmt.Printf("  %s (%d stars) — %s\n", g.Repository, g.Stars, g.Reason)
		}
	}
	fmt.Println("\n" + r.Note)
}
