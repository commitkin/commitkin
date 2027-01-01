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

	workdirs := []string{subpath}
	if subpath == "." {
		workdirs = nil
	}
	snap, err := loadPublicGitHubTree(ctx, h, "rubygems", "ruby", githubInspection{repo: repo, workdirs: workdirs})
	if err != nil {
		return &discoveredConsumer{
			Repository:     repo,
			PackageName:    meta.Name,
			PackageVersion: meta.Version,
			Downloads:      meta.Downloads,
			Sources:        []string{"rubygems"},
			Workdir:        subpath,
			Dependency: dependencyEvidence{
				Found:       false,
				Direct:      true,
				Kind:        actualKind,
				Requirement: declaredReq,
			},
			TestFramework: "Unknown",
			ConfigSource:  "none",
			Status:        "insufficient",
			Gaps:          []string{err.Error()},
		}, err
	}

	if snap.Repo.Private {
		return nil, errors.New("RubyGems source repository is private")
	}
	if snap.Repo.Archived || snap.Repo.Disabled {
		return &discoveredConsumer{
			Repository:     snap.Repo.FullName,
			PackageName:    meta.Name,
			PackageVersion: meta.Version,
			Downloads:      meta.Downloads,
			Stars:          snap.Repo.Stars,
			Archived:       true,
			Sources:        []string{"rubygems"},
			Workdir:        subpath,
			Revision:       snap.Revision,
			Dependency: dependencyEvidence{
				Found:       false,
				Direct:      true,
				Kind:        actualKind,
				Requirement: declaredReq,
			},
			TestFramework: "Unknown",
			ConfigSource:  "none",
			Status:        "insufficient",
			Gaps:          []string{"repository is archived"},
		}, nil
	}

	// Pick the best workdir (subpath if provided, else the workdir in this repo that declares pkg).
	candidates := workdirs
	if len(candidates) == 0 {
		candidates = discoverAppWorkdirs("ruby", snap.Paths)
		if len(candidates) == 0 {
			candidates = []string{"."}
		}
	}
	var chosen evaluatedConsumer
	for i, wd := range candidates {
		ev := evaluateConsumerTree("ruby", pkg, snap.Files, wd)
		if i == 0 || (ev.Dependency.Found && (!chosen.Dependency.Found ||
			statusPriority(ev.Status, ev.ConfigSource) < statusPriority(chosen.Status, chosen.ConfigSource))) {
			chosen = ev
		}
	}

	dep := chosen.Dependency
	if dep.Requirement == "" {
		dep.Requirement = declaredReq
	}
	if dep.Kind == "" {
		dep.Kind = actualKind
	}

	c := snap.consumer("rubygems", chosen)
	c.PackageName = meta.Name
	c.PackageVersion = meta.Version
	c.Downloads = meta.Downloads
	c.Dependency = dep
	if !dep.Found {
		c.Status = "insufficient"
		if snap.InspectionErr == nil {
			c.Dependency.SourceMismatch = fmt.Sprintf("published gem %s %s depends on %s, but default branch at %s does not", meta.Name, meta.Version, pkg, shortRev(snap.Revision))
			c.Gaps = append(c.Gaps, c.Dependency.SourceMismatch)
		}
	}
	return &c, snap.inspectionError()
}
