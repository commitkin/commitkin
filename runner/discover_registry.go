package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type discoveryProviderResult struct {
	Summary   discoverySourceSummary
	Consumers []discoveredConsumer
}

type registryDiscoveryProvider interface {
	Name() string
	Discover(ctx context.Context, h *discoveryHTTPClient, pkg, producerRepo string, limit int) discoveryProviderResult
}

func registryProviderForEcosystem(eco string) registryDiscoveryProvider {
	switch eco {
	case "ruby":
		return rubygemsRegistryProvider{}
	case "rust":
		return cratesIORegistryProvider{}
	case "npm":
		return ecosysteMsRegistryProvider{eco: "npm", registry: "npmjs.org", label: "npm registry"}
	case "python":
		return ecosysteMsRegistryProvider{eco: "python", registry: "pypi.org", label: "PyPI registry"}
	case "go":
		return ecosysteMsRegistryProvider{eco: "go", registry: "proxy.golang.org", label: "Go registry"}
	default:
		return unsupportedRegistryProvider{eco: eco}
	}
}

type unsupportedRegistryProvider struct {
	eco string
}

func (p unsupportedRegistryProvider) Name() string { return "registry" }

func (p unsupportedRegistryProvider) Discover(_ context.Context, _ *discoveryHTTPClient, _ string, _ string, _ int) discoveryProviderResult {
	hint := "registry reverse-dependency provider not yet implemented for " + p.eco
	switch p.eco {
	case "rust":
		hint = "crates.io reverse-dependency provider is not yet implemented; use --github or --local"
	case "npm", "python", "go":
		hint = fmt.Sprintf("official %s registry lacks a native reverse-dependency endpoint; use --github or --local (deps.dev/ecosyste.ms integration planned)", p.eco)
	case "php":
		hint = "Packagist reverse-dependency provider is not yet implemented; use --github or --local"
	}
	return discoveryProviderResult{
		Summary: discoverySourceSummary{
			Source: "registry",
			Label:  "Registry",
			Status: "unavailable",
			Error:  hint,
		},
	}
}

type rubygemsRegistryProvider struct{}

func (rubygemsRegistryProvider) Name() string { return "rubygems" }

type rubyGemMetadata struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Downloads     int64  `json:"downloads"`
	SourceCodeURI string `json:"source_code_uri"`
	HomepageURI   string `json:"homepage_uri"`
	BugTrackerURI string `json:"bug_tracker_uri"`
	Metadata      struct {
		SourceCodeURI string `json:"source_code_uri"`
		HomepageURI   string `json:"homepage_uri"`
		BugTrackerURI string `json:"bug_tracker_uri"`
	} `json:"metadata"`
	Dependencies struct {
		Runtime []struct {
			Name         string `json:"name"`
			Requirements string `json:"requirements"`
		} `json:"runtime"`
		Development []struct {
			Name         string `json:"name"`
			Requirements string `json:"requirements"`
		} `json:"development"`
	} `json:"dependencies"`
}

var githubRepoLinkRe = regexp.MustCompile(`(?i)^https?://(?:www\.)?github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?(?:/(.*))?$`)

func parseGitHubRepoAndSubpath(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	if u, err := url.Parse(raw); err == nil {
		u.RawQuery = ""
		u.Fragment = ""
		raw = u.String()
	}
	m := githubRepoLinkRe.FindStringSubmatch(raw)
	if m == nil {
		return "", "", false
	}
	repo := strings.TrimSuffix(m[1], ".git")
	if !validRepo(repo) {
		return "", "", false
	}
	subpath := "."
	rest := strings.Trim(m[2], "/")
	// Handle monorepo links such as github.com/org/mono/tree/main/gems/foo.
	if parts := strings.Split(rest, "/"); len(parts) >= 3 && (parts[0] == "tree" || parts[0] == "blob") {
		cand := path.Clean(strings.Join(parts[2:], "/"))
		if cand != "." && safePath(cand) && !strings.HasPrefix(cand, "..") {
			subpath = cand
		}
	}
	return repo, subpath, true
}

func extractGemGitHubSource(meta rubyGemMetadata) (string, string, bool) {
	for _, raw := range []string{
		meta.Metadata.SourceCodeURI,
		meta.SourceCodeURI,
		meta.Metadata.HomepageURI,
		meta.HomepageURI,
		meta.Metadata.BugTrackerURI,
		meta.BugTrackerURI,
	} {
		if repo, subpath, ok := parseGitHubRepoAndSubpath(raw); ok {
			return repo, subpath, true
		}
	}
	return "", "", false
}

func fetchRubyGemsReverseDeps(ctx context.Context, h *discoveryHTTPClient, pkg, only string) ([]string, error) {
	base := strings.TrimRight(h.withDefaults().RubyGemsBase, "/")
	u := fmt.Sprintf("%s/api/v1/gems/%s/reverse_dependencies.json", base, url.PathEscape(pkg))
	if only != "" {
		u += "?only=" + url.QueryEscape(only)
	}
	st, _, body, _, err := h.get(ctx, "rubygems", u, map[string]string{"Accept": "application/json"}, discoverAPIBodyLimit, discoverCacheSearchTTL)
	if err != nil {
		return nil, err
	}
	if st == http.StatusNotFound {
		return nil, fmt.Errorf("gem %q not found on RubyGems", pkg)
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("RubyGems reverse_dependencies returned HTTP %d", st)
	}
	var names []string
	if err := json.Unmarshal(body, &names); err != nil {
		return nil, fmt.Errorf("invalid RubyGems reverse_dependencies JSON: %w", err)
	}
	return names, nil
}

func fetchRubyGemMeta(ctx context.Context, h *discoveryHTTPClient, gem string) (*rubyGemMetadata, error) {
	base := strings.TrimRight(h.withDefaults().RubyGemsBase, "/")
	u := fmt.Sprintf("%s/api/v1/gems/%s.json", base, url.PathEscape(gem))
	st, _, body, _, err := h.get(ctx, "rubygems", u, map[string]string{"Accept": "application/json"}, 1<<20, discoverCacheSearchTTL)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("RubyGems gem metadata for %s returned HTTP %d", gem, st)
	}
	var meta rubyGemMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (rubygemsRegistryProvider) Discover(ctx context.Context, h *discoveryHTTPClient, pkg, producerRepo string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "rubygems",
		Label:  "RubyGems",
		Status: "ok",
	}
	startReqs := h.requestCount("rubygems")

	runtimeDeps, rErr := fetchRubyGemsReverseDeps(ctx, h, pkg, "runtime")
	devDeps, dErr := fetchRubyGemsReverseDeps(ctx, h, pkg, "development")
	if rErr != nil && dErr != nil {
		summary.Status = "unavailable"
		summary.Error = rErr.Error()
		summary.APIRequests = h.requestCount("rubygems") - startReqs
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}
	if rErr != nil || dErr != nil {
		summary.Status = "partial"
		summary.Incomplete = true
		if rErr != nil {
			summary.Error = rErr.Error()
		} else {
			summary.Error = dErr.Error()
		}
	}

	type gemEntry struct {
		name string
		kind string
	}
	seen := map[string]bool{}
	var ordered []gemEntry
	for _, name := range runtimeDeps {
		name = strings.TrimSpace(name)
		if name == "" || name == pkg || seen[name] {
			continue
		}
		seen[name] = true
		ordered = append(ordered, gemEntry{name: name, kind: "runtime"})
	}
	for _, name := range devDeps {
		name = strings.TrimSpace(name)
		if name == "" || name == pkg || seen[name] {
			continue
		}
		seen[name] = true
		ordered = append(ordered, gemEntry{name: name, kind: "development"})
	}

	summary.Candidates = len(ordered)
	if len(ordered) > limit {
		ordered = ordered[:limit]
		summary.Incomplete = true
	}

	type workerOut struct {
		consumer *discoveredConsumer
		err      error
	}
	jobs := make(chan gemEntry, len(ordered))
	for _, entry := range ordered {
		jobs <- entry
	}
	close(jobs)
	results := make(chan workerOut, len(ordered))

	workerCount := 4
	if len(ordered) < workerCount {
		workerCount = max(1, len(ordered))
	}
	var wg sync.WaitGroup
	var rateLimited atomic.Bool
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range jobs {
				if ctx.Err() != nil || rateLimited.Load() {
					return
				}
				c, err := inspectRubyGemsDependent(ctx, h, pkg, producerRepo, entry.name, entry.kind)
				var rl *rateLimitError
				if errors.As(err, &rl) {
					rateLimited.Store(true)
				}
				results <- workerOut{consumer: c, err: err}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var consumers []discoveredConsumer
	for res := range results {
		if res.err != nil {
			summary.inspectionFailed(res.err)
		}
		if res.consumer != nil {
			consumers = append(consumers, *res.consumer)
			if res.consumer.Dependency.Found {
				summary.Matched++
			}
		}
		summary.Inspected++
	}

	summary.APIRequests = h.requestCount("rubygems") - startReqs
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}

func inspectRubyGemsDependent(ctx context.Context, h *discoveryHTTPClient, pkg, producerRepo, gemName, depKind string) (*discoveredConsumer, error) {
	meta, err := fetchRubyGemMeta(ctx, h, gemName)
	if err != nil {
		var rl *rateLimitError
		if errors.As(err, &rl) {
			return nil, rl
		}
		return &discoveredConsumer{
			PackageName:    gemName,
			PackageVersion: "",
			Sources:        []string{"rubygems"},
			Workdir:        ".",
			Dependency: dependencyEvidence{
				Found:  false,
				Direct: true,
				Kind:   depKind,
			},
			TestFramework: "Unknown",
			ConfigSource:  "none",
			Status:        "insufficient",
			Gaps:          []string{err.Error()},
		}, err
	}

	declaredReq := ""
	actualKind := depKind
	for _, d := range meta.Dependencies.Runtime {
		if d.Name == pkg {
			declaredReq = d.Requirements
			actualKind = "runtime"
			break
		}
	}
	if declaredReq == "" {
		for _, d := range meta.Dependencies.Development {
			if d.Name == pkg {
				declaredReq = d.Requirements
				if actualKind == "" {
					actualKind = "development"
				}
				break
			}
		}
	}

	repo, subpath, hasRepo := extractGemGitHubSource(*meta)
	if !hasRepo {
		return &discoveredConsumer{
			PackageName:    meta.Name,
			PackageVersion: meta.Version,
			Downloads:      meta.Downloads,
			Sources:        []string{"rubygems"},
			Workdir:        ".",
			Dependency: dependencyEvidence{
				Found:       false,
				Direct:      true,
				Kind:        actualKind,
				Requirement: declaredReq,
			},
			TestFramework: "Unknown",
			ConfigSource:  "none",
			Status:        "insufficient",
			Gaps:          []string{"no GitHub source repository URL in RubyGems metadata"},
		}, nil
	}
	if producerRepo != "" && strings.EqualFold(repo, producerRepo) {
		return nil, nil
	}

	return inspectRegistryGitHubRepo(ctx, h, "rubygems", "ruby", pkg, repo, subpath, meta.Name, meta.Version, actualKind, declaredReq, meta.Downloads)
}

type cratesIORegistryProvider struct{}

func (cratesIORegistryProvider) Name() string { return "crates_io" }

func (cratesIORegistryProvider) Discover(ctx context.Context, h *discoveryHTTPClient, pkg, producerRepo string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "crates_io",
		Label:  "crates.io",
		Status: "ok",
	}
	startReqs := h.requestCount("crates_io")

	inspectBudget := clampInspectBudget(limit)
	seen := map[string]bool{}
	var ordered []crateDep
	fetched := 0
	for page := 1; len(ordered) < inspectBudget; page++ {
		deps, total, err := fetchCrateDependents(ctx, h, pkg, page)
		if err != nil {
			summary.inspectionFailed(err)
			if page == 1 {
				summary.Status = "unavailable"
			}
			break
		}
		before := len(ordered)
		fetched += len(deps)
		for _, dep := range deps {
			if dep.name != "" && dep.name != pkg && !seen[dep.name] {
				seen[dep.name] = true
				ordered = append(ordered, dep)
			}
		}
		summary.Candidates = max(summary.Candidates, total, len(ordered))
		if len(ordered) == before || fetched >= total {
			break
		}
	}
	ordered = ordered[:min(len(ordered), inspectBudget)]

	var consumers []discoveredConsumer
	for _, dep := range ordered {
		if ctx.Err() != nil {
			summary.inspectionFailed(ctx.Err())
			break
		}
		summary.Inspected++
		meta, err := fetchCrateMetadata(ctx, h, dep.name)
		repo, subpath, hasRepo := parseGitHubRepoAndSubpath(meta.Repository)
		if !hasRepo {
			repo, subpath, hasRepo = parseGitHubRepoAndSubpath(meta.Homepage)
		}
		if err != nil || !hasRepo {
			gap := "no GitHub source repository URL in crates.io metadata"
			if err != nil {
				summary.inspectionFailed(err)
				gap = err.Error()
			}
			consumers = append(consumers, discoveredConsumer{
				PackageName:    dep.name,
				PackageVersion: dep.version,
				Downloads:      max(dep.downloads, meta.Downloads),
				Sources:        []string{"crates_io"},
				Workdir:        ".",
				Dependency:     dependencyEvidence{Direct: true, Kind: dep.kind, Requirement: dep.req},
				TestFramework:  "Unknown",
				ConfigSource:   "none",
				Status:         "insufficient",
				Gaps:           []string{gap},
			})
			var rl *rateLimitError
			if errors.As(err, &rl) {
				break
			}
			continue
		}
		if producerRepo != "" && strings.EqualFold(repo, producerRepo) {
			continue
		}
		c, ierr := inspectRegistryGitHubRepo(ctx, h, "crates_io", "rust", pkg, repo, subpath, dep.name, dep.version, dep.kind, dep.req, max(dep.downloads, meta.Downloads))
		if ierr != nil {
			summary.inspectionFailed(ierr)
			var rl *rateLimitError
			if errors.As(ierr, &rl) {
				if c != nil {
					consumers = append(consumers, *c)
				}
				break
			}
		}
		if c != nil {
			consumers = append(consumers, *c)
			if c.Dependency.Found {
				summary.Matched++
			}
		}
	}

	summary.Incomplete = summary.Incomplete || summary.Inspected < summary.Candidates
	summary.APIRequests = h.requestCount("crates_io") - startReqs
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}

type crateDep struct {
	name, version, kind, req string
	downloads                int64
}

func fetchCrateDependents(ctx context.Context, h *discoveryHTTPClient, pkg string, page int) ([]crateDep, int, error) {
	base := strings.TrimRight(h.withDefaults().CratesIOBase, "/")
	u := fmt.Sprintf("%s/api/v1/crates/%s/reverse_dependencies?per_page=%d&page=%d", base, url.PathEscape(pkg), maxAutoDiscoverLimit, page)
	st, _, body, _, err := h.get(ctx, "crates_io", u, map[string]string{"Accept": "application/json"}, discoverAPIBodyLimit, discoverCacheSearchTTL)
	if err != nil {
		return nil, 0, err
	}
	if st == http.StatusNotFound {
		return nil, 0, fmt.Errorf("crate %q not found on crates.io", pkg)
	}
	if st != http.StatusOK {
		return nil, 0, fmt.Errorf("crates.io reverse_dependencies returned HTTP %d", st)
	}

	type version struct {
		ID        int    `json:"id"`
		Crate     string `json:"crate"`
		Num       string `json:"num"`
		Downloads int64  `json:"downloads"`
		Yanked    bool   `json:"yanked"`
	}
	var payload struct {
		Dependencies []struct {
			VersionID int    `json:"version_id"`
			Req       string `json:"req"`
			Kind      string `json:"kind"`
		} `json:"dependencies"`
		Versions []version `json:"versions"`
		Meta     struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Dependencies == nil {
		return nil, 0, errors.New("invalid crates.io reverse_dependencies JSON")
	}
	versions := map[int]version{}
	for _, v := range payload.Versions {
		versions[v.ID] = v
	}
	// Preserve page length for pagination even when a version is yanked.
	deps := make([]crateDep, len(payload.Dependencies))
	for i, d := range payload.Dependencies {
		v, ok := versions[d.VersionID]
		if !ok || v.Yanked || v.Crate == "" {
			continue
		}
		kind := "runtime"
		if d.Kind == "dev" || d.Kind == "build" {
			kind = "development"
		}
		deps[i] = crateDep{name: v.Crate, version: v.Num, kind: kind, req: d.Req, downloads: v.Downloads}
	}
	return deps, payload.Meta.Total, nil
}

type crateMetadata struct {
	Repository string `json:"repository"`
	Homepage   string `json:"homepage"`
	Downloads  int64  `json:"downloads"`
}

func fetchCrateMetadata(ctx context.Context, h *discoveryHTTPClient, name string) (crateMetadata, error) {
	base := strings.TrimRight(h.CratesIOBase, "/")
	u := fmt.Sprintf("%s/api/v1/crates/%s", base, url.PathEscape(name))
	st, _, body, _, err := h.get(ctx, "crates_io", u, map[string]string{"Accept": "application/json"}, 1<<20, discoverCacheSearchTTL)
	if err != nil {
		return crateMetadata{}, fmt.Errorf("crates.io metadata for %s: %w", name, err)
	}
	if st != http.StatusOK {
		return crateMetadata{}, fmt.Errorf("crates.io metadata for %s returned HTTP %d", name, st)
	}
	var meta struct {
		Crate *crateMetadata `json:"crate"`
	}
	if json.Unmarshal(body, &meta) != nil || meta.Crate == nil {
		return crateMetadata{}, fmt.Errorf("invalid crates.io metadata for %s", name)
	}
	return *meta.Crate, nil
}

type ecosysteMsRegistryProvider struct {
	eco      string
	registry string
	label    string
}

func (p ecosysteMsRegistryProvider) Name() string { return "ecosystems" }

type ecosysteMsPackage struct {
	Name                string `json:"name"`
	LatestReleaseNumber string `json:"latest_release_number"`
	RepositoryURL       string `json:"repository_url"`
	Homepage            string `json:"homepage"`
	Downloads           int64  `json:"downloads"`
}

func (p ecosysteMsRegistryProvider) dependents(ctx context.Context, h *discoveryHTTPClient, pkg string, page, perPage int) ([]ecosysteMsPackage, int, error) {
	const ecosysteMsAPIBodyLimit = 32 << 20
	base := strings.TrimRight(h.withDefaults().EcosysteMsBase, "/")
	u := fmt.Sprintf("%s/api/v1/registries/%s/packages/%s/dependent_packages?per_page=%d&page=%d&sort=downloads&order=desc",
		base, url.PathEscape(p.registry), url.PathEscape(pkg), perPage, page)
	st, hdr, body, _, err := h.get(ctx, "ecosystems", u, map[string]string{"Accept": "application/json"}, ecosysteMsAPIBodyLimit, discoverCacheSearchTTL)
	if err != nil {
		return nil, 0, err
	}
	if st == http.StatusNotFound {
		return nil, 0, fmt.Errorf("package %q not found in %s", pkg, p.registry)
	}
	if st != http.StatusOK {
		return nil, 0, fmt.Errorf("%s dependent_packages returned HTTP %d", p.registry, st)
	}
	var items []ecosysteMsPackage
	if json.Unmarshal(body, &items) != nil || items == nil {
		return nil, 0, errors.New("invalid dependent_packages JSON")
	}
	total, _ := strconv.Atoi(strings.TrimSpace(hdr.Get("Total-Count")))
	return items, total, nil
}

func (p ecosysteMsRegistryProvider) Discover(ctx context.Context, h *discoveryHTTPClient, pkg, producerRepo string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "ecosystems",
		Label:  p.label,
		Status: "ok",
	}
	startReqs := h.requestCount("ecosystems")

	inspectBudget := clampInspectBudget(limit)
	perPage := min(max(inspectBudget, 10), 25)
	seen := map[string]bool{}
	fetched := 0
	var items []ecosysteMsPackage
	for page := 1; len(items) < inspectBudget; page++ {
		batch, total, err := p.dependents(ctx, h, pkg, page, perPage)
		if err != nil {
			summary.inspectionFailed(err)
			if page == 1 {
				summary.Status = "unavailable"
			}
			break
		}
		before := len(items)
		fetched += len(batch)
		for _, item := range batch {
			if item.Name != "" && !strings.EqualFold(item.Name, pkg) && !seen[item.Name] {
				seen[item.Name] = true
				items = append(items, item)
			}
		}
		summary.Candidates = max(summary.Candidates, total, len(items))
		if (total > 0 && fetched >= total) || (total == 0 && len(batch) < perPage) {
			break
		}
		if len(items) == before {
			summary.inspectionFailed(fmt.Errorf("%s returned no new packages on page %d", p.registry, page))
			break
		}
		if total == 0 && len(items) >= inspectBudget {
			summary.Incomplete = true
		}
	}
	items = items[:min(len(items), inspectBudget)]

	type workerOut struct {
		consumer *discoveredConsumer
		err      error
	}
	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)
	results := make(chan workerOut, len(items))
	workerCount := min(4, max(1, len(items)))
	var wg sync.WaitGroup
	var rateLimited atomic.Bool
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil || rateLimited.Load() {
					return
				}
				it := items[idx]
				repo, subpath, hasRepo := parseGitHubRepoAndSubpath(it.RepositoryURL)
				if !hasRepo {
					repo, subpath, hasRepo = parseGitHubRepoAndSubpath(it.Homepage)
				}
				if !hasRepo {
					results <- workerOut{consumer: &discoveredConsumer{
						PackageName:    it.Name,
						PackageVersion: it.LatestReleaseNumber,
						Downloads:      it.Downloads,
						Sources:        []string{"ecosystems"},
						Workdir:        ".",
						Dependency:     dependencyEvidence{Direct: true, Kind: "runtime"},
						TestFramework:  "Unknown",
						ConfigSource:   "none",
						Status:         "insufficient",
						Gaps:           []string{"no GitHub source repository URL in registry metadata"},
					}}
					continue
				}
				if producerRepo != "" && strings.EqualFold(repo, producerRepo) {
					continue
				}
				c, ierr := inspectRegistryGitHubRepo(ctx, h, "ecosystems", p.eco, pkg, repo, subpath, it.Name, it.LatestReleaseNumber, "runtime", "", it.Downloads)
				var rl *rateLimitError
				if errors.As(ierr, &rl) {
					rateLimited.Store(true)
				}
				results <- workerOut{consumer: c, err: ierr}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	var consumers []discoveredConsumer
	for res := range results {
		summary.Inspected++
		if res.err != nil {
			summary.inspectionFailed(res.err)
		}
		if res.consumer != nil {
			consumers = append(consumers, *res.consumer)
			if res.consumer.Dependency.Found {
				summary.Matched++
			}
		}
	}

	summary.Incomplete = summary.Incomplete || summary.Inspected < summary.Candidates
	summary.APIRequests = h.requestCount("ecosystems") - startReqs
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}

func clampInspectBudget(limit int) int {
	if limit < 1 {
		return defaultAutoDiscoverLimit
	}
	return min(limit, maxAutoDiscoverLimit)
}

func inspectRegistryGitHubRepo(ctx context.Context, h *discoveryHTTPClient, source, eco, pkg, repo, subpath, pkgName, pkgVer, depKind, declaredReq string, downloads int64) (*discoveredConsumer, error) {
	unresolved := discoveredConsumer{
		PackageName:    pkgName,
		PackageVersion: pkgVer,
		Downloads:      downloads,
		Sources:        []string{source},
		Workdir:        subpath,
		Dependency:     dependencyEvidence{Direct: true, Kind: depKind, Requirement: declaredReq},
		TestFramework:  "Unknown",
		ConfigSource:   "none",
		Status:         "insufficient",
	}
	var workdirs []string
	if subpath != "." {
		workdirs = []string{subpath}
	}
	snap, err := loadPublicGitHubTree(ctx, h, source, eco, githubInspection{repo: repo, workdirs: workdirs})
	if err != nil {
		unresolved.Repository = repo
		unresolved.Gaps = []string{err.Error()}
		return &unresolved, err
	}
	if snap.Repo.Private {
		return nil, errors.New("registry source repository is private")
	}
	if snap.Repo.Archived || snap.Repo.Disabled {
		unresolved.Repository = snap.Repo.FullName
		unresolved.Revision = snap.Revision
		unresolved.Stars = snap.Repo.Stars
		unresolved.Archived = true
		unresolved.Gaps = []string{"repository is archived"}
		return &unresolved, nil
	}
	if len(workdirs) == 0 {
		workdirs = discoverAppWorkdirs(eco, snap.Paths)
	}
	wd := registryPackageWorkdir(eco, pkgName, snap.Files, workdirs)
	if wd == "" {
		// Keep unmatched releases out of the repository/workdir merge.
		unresolved.Workdir = "."
		unresolved.Gaps = []string{fmt.Sprintf("cannot uniquely match package %s to a manifest in %s at %s", pkgName, snap.Repo.FullName, shortRev(snap.Revision))}
		err := snap.inspectionError()
		if err != nil {
			unresolved.Gaps = append(unresolved.Gaps, err.Error())
		}
		return &unresolved, err
	}
	chosen := evaluateConsumerTree(eco, pkg, snap.Files, wd)
	if chosen.Config == nil {
		chosen.ConfigSHA256 = ""
	}
	dep := chosen.Dependency
	if dep.Requirement == "" {
		dep.Requirement = declaredReq
	}
	if dep.Kind == "" {
		dep.Kind = depKind
	}
	c := snap.consumer(source, chosen)
	c.PackageName = pkgName
	c.PackageVersion = pkgVer
	c.Downloads = downloads
	c.Dependency = dep
	if !dep.Found {
		c.Status = "insufficient"
		if snap.InspectionErr == nil {
			c.Dependency.SourceMismatch = fmt.Sprintf("published package %s %s depends on %s, but default branch at %s does not", pkgName, pkgVer, pkg, shortRev(snap.Revision))
			c.Gaps = append(c.Gaps, c.Dependency.SourceMismatch)
		}
	}
	return &c, snap.inspectionError()
}

func registryPackageWorkdir(eco, pkgName string, files tree, workdirs []string) string {
	if eco == "python" {
		pkgName = distributionKey(pkgName)
	}
	match := ""
	for _, wd := range workdirs {
		manifest := downstreamAdapters[eco].manifest
		if eco == "ruby" {
			// A single Gemfile-only repository has no gemspec to disambiguate.
			if len(workdirs) == 1 && !hasGemspec(files, wd) {
				return wd
			}
			manifest = pkgName + ".gemspec"
		}
		f, ok := files[workdirJoin(wd, manifest)]
		if !ok {
			continue
		}
		name := detectProducerHint(eco, tree{manifest: f})
		if eco == "python" {
			name = distributionKey(name)
		}
		if name != "" && name == pkgName {
			if match != "" {
				return ""
			}
			match = wd
		}
	}
	return match
}

func hasGemspec(files tree, wd string) bool {
	for file := range files {
		if path.Dir(file) == wd && strings.HasSuffix(file, ".gemspec") {
			return true
		}
	}
	return false
}
