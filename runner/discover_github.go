package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

func githubManifestQueries(eco, pkg string) []string {
	switch eco {
	case "ruby":
		return []string{
			fmt.Sprintf(`"%s" filename:Gemfile`, pkg),
			fmt.Sprintf(`"%s" filename:Gemfile.lock`, pkg),
			fmt.Sprintf(`"%s" extension:gemspec`, pkg),
		}
	case "npm":
		return []string{
			fmt.Sprintf(`"%s" filename:package.json`, pkg),
			fmt.Sprintf(`"%s" filename:package-lock.json`, pkg),
		}
	case "python":
		return []string{
			fmt.Sprintf(`"%s" filename:pyproject.toml`, pkg),
			fmt.Sprintf(`"%s" filename:requirements.txt`, pkg),
			fmt.Sprintf(`"%s" filename:requirements-dev.txt`, pkg),
			fmt.Sprintf(`"%s" filename:requirements-test.txt`, pkg),
		}
	case "go":
		return []string{
			fmt.Sprintf(`"%s" filename:go.mod`, pkg),
		}
	case "rust":
		return []string{
			fmt.Sprintf(`"%s" filename:Cargo.toml`, pkg),
			fmt.Sprintf(`"%s" filename:Cargo.lock`, pkg),
		}
	}
	return nil
}

func discoverGitHubCodeConsumers(ctx context.Context, h *discoveryHTTPClient, eco, pkg, producerRepo string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "github",
		Label:  "GitHub",
		Status: "ok",
	}
	startReqs := h.requestCount("github")

	if strings.TrimSpace(h.GitHubToken) == "" {
		summary.Status = "unavailable"
		summary.Error = "GitHub code search requires authentication (set GITHUB_TOKEN or run gh auth login)"
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}

	queries := githubManifestQueries(eco, pkg)
	if len(queries) == 0 {
		summary.Status = "unavailable"
		summary.Error = "no GitHub code search queries defined for " + eco
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}

	type repoTargets struct {
		repo     string
		workdirs map[string]bool
	}
	byRepo := map[string]*repoTargets{}
	var repoOrder []string
	totalRaw := 0
	searchFailed := 0
	for qi, query := range queries {
		if ctx.Err() != nil {
			break
		}
		if qi > 0 && !h.AllowInsecureTestHosts {
			// Gentle pacing to avoid GitHub secondary abuse detection (code search limit is 10 req/min).
			select {
			case <-ctx.Done():
			case <-time.After(750 * time.Millisecond):
			}
		}
		for page := 1; page <= 2; page++ {
			if ctx.Err() != nil {
				break
			}
			u := fmt.Sprintf("%s/search/code?q=%s&per_page=100&page=%d",
				strings.TrimRight(h.withDefaults().GitHubBase, "/"),
				url.QueryEscape(query),
				page,
			)
			headers := map[string]string{"Accept": "application/vnd.github+json"}
			st, _, body, _, err := h.get(ctx, "github", u, headers, discoverAPIBodyLimit, discoverCacheSearchTTL)
			if err != nil {
				var rl *rateLimitError
				if errors.As(err, &rl) {
					summary.Status = "partial"
					summary.Incomplete = true
					if summary.Error == "" {
						summary.Error = rl.Error()
					}
					goto inspect
				}
				searchFailed++
				summary.Status = "partial"
				summary.Incomplete = true
				if summary.Error == "" {
					summary.Error = err.Error()
				}
				break
			}
			if st == http.StatusUnauthorized {
				summary.Status = "unavailable"
				summary.Error = "GitHub authentication rejected (HTTP 401); check GITHUB_TOKEN or gh auth status"
				summary.APIRequests = h.requestCount("github") - startReqs
				summary.DurationMS = time.Since(started).Milliseconds()
				return discoveryProviderResult{Summary: summary}
			}
			if st != http.StatusOK {
				searchFailed++
				summary.Status = "partial"
				summary.Incomplete = true
				if summary.Error == "" {
					summary.Error = fmt.Sprintf("GitHub code search returned HTTP %d", st)
				}
				break
			}
			var payload struct {
				TotalCount        int  `json:"total_count"`
				IncompleteResults bool `json:"incomplete_results"`
				Items             []struct {
					Path       string `json:"path"`
					Repository struct {
						FullName string `json:"full_name"`
						Fork     bool   `json:"fork"`
						Private  bool   `json:"private"`
					} `json:"repository"`
				} `json:"items"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				searchFailed++
				summary.Status = "partial"
				if summary.Error == "" {
					summary.Error = "invalid GitHub code search JSON"
				}
				break
			}
			if page == 1 {
				totalRaw += payload.TotalCount
			}
			if payload.IncompleteResults {
				summary.Incomplete = true
			}
			for _, it := range payload.Items {
				repo := strings.TrimSpace(it.Repository.FullName)
				if !validRepo(repo) || it.Repository.Fork || it.Repository.Private {
					continue
				}
				if producerRepo != "" && strings.EqualFold(repo, producerRepo) {
					continue
				}
				cleanPath := path.Clean(strings.TrimPrefix(it.Path, "/"))
				if !isManifestForEcosystem(eco, cleanPath) || isIgnoredManifestPath(cleanPath) {
					continue
				}
				wd := path.Dir(cleanPath)
				if wd == "" {
					wd = "."
				}
				key := strings.ToLower(repo)
				entry := byRepo[key]
				if entry == nil {
					entry = &repoTargets{repo: repo, workdirs: map[string]bool{}}
					byRepo[key] = entry
					repoOrder = append(repoOrder, key)
				}
				entry.workdirs[wd] = true
			}
			if len(repoOrder) >= limit {
				if qi+1 < len(queries) || page*100 < payload.TotalCount {
					summary.Incomplete = true
				}
				goto inspect
			}
			if len(payload.Items) < 100 {
				break
			}
		}
	}

inspect:
	if searchFailed == len(queries) && len(repoOrder) == 0 {
		summary.Status = "unavailable"
		summary.APIRequests = h.requestCount("github") - startReqs
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}

	if totalRaw > len(repoOrder) {
		summary.Candidates = totalRaw
	} else {
		summary.Candidates = len(repoOrder)
	}
	if len(repoOrder) > limit {
		repoOrder = repoOrder[:limit]
		summary.Incomplete = true
	}

	type inspectOut struct {
		consumers []discoveredConsumer
		err       error
	}
	jobs := make(chan *repoTargets)
	results := make(chan inspectOut, len(repoOrder))

	workerCount := 4
	if len(repoOrder) < workerCount {
		workerCount = max(1, len(repoOrder))
	}
	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				wds := make([]string, 0, len(job.workdirs))
				for wd := range job.workdirs {
					wds = append(wds, wd)
				}
				slices.Sort(wds)
				cs, err := inspectGitHubCandidateRepo(ctx, h, "github", eco, pkg, githubInspection{repo: job.repo, workdirs: wds})
				results <- inspectOut{consumers: cs, err: err}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, key := range repoOrder {
			select {
			case <-ctx.Done():
				return
			case jobs <- byRepo[key]:
			}
		}
	}()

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
		for _, c := range res.consumers {
			consumers = append(consumers, c)
			if c.Dependency.Found {
				summary.Matched++
			}
		}
	}

	summary.APIRequests = h.requestCount("github") - startReqs
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}

func inspectGitHubCandidateRepo(ctx context.Context, h *discoveryHTTPClient, source, eco, pkg string, target githubInspection) ([]discoveredConsumer, error) {
	snap, err := loadPublicGitHubTree(ctx, h, source, eco, target)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", target.repo, err)
	}
	if snap.Repo.Archived || snap.Repo.Fork || snap.Repo.Private || snap.Repo.Disabled {
		return nil, nil
	}
	var out []discoveredConsumer
	for _, wd := range target.workdirs {
		ev := evaluateConsumerTree(eco, pkg, snap.Files, wd)
		if ev.Dependency.Found || ev.Status == "configured" {
			out = append(out, snap.consumer(source, ev))
		}
	}
	if err := snap.inspectionError(); err != nil {
		return out, fmt.Errorf("%s: %w", target.repo, err)
	}
	return out, nil
}

// discoverGitHubTopicOptIns preserves Commitkin's existing topic:commitkin repository
// search as an additive source of explicit opt-ins (works even without a GitHub token).
func discoverGitHubTopicOptIns(ctx context.Context, h *discoveryHTTPClient, eco, pkg, producerRepo string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "github_topic",
		Label:  "GitHub topic",
		Status: "ok",
	}
	startReqs := h.requestCount("github_topic")
	u := fmt.Sprintf("%s/search/repositories?q=%s&per_page=%d",
		strings.TrimRight(h.withDefaults().GitHubBase, "/"),
		url.QueryEscape("topic:commitkin archived:false"), limit,
	)
	headers := map[string]string{"Accept": "application/vnd.github+json"}
	st, _, body, _, err := h.get(ctx, "github_topic", u, headers, 1<<20, discoverCacheSearchTTL)
	if err != nil {
		summary.Status = "unavailable"
		summary.Error = err.Error()
		summary.APIRequests = h.requestCount("github_topic") - startReqs
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}
	if st != http.StatusOK {
		summary.Status = "unavailable"
		summary.Error = fmt.Sprintf("GitHub topic search returned HTTP %d", st)
		summary.APIRequests = h.requestCount("github_topic") - startReqs
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}
	var payload struct {
		TotalCount        int  `json:"total_count"`
		IncompleteResults bool `json:"incomplete_results"`
		Items             []struct {
			FullName      string `json:"full_name"`
			DefaultBranch string `json:"default_branch"`
			Stars         int    `json:"stargazers_count"`
			Fork          bool   `json:"fork"`
			Private       bool   `json:"private"`
			Archived      bool   `json:"archived"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		summary.Status = "unavailable"
		summary.Error = "invalid GitHub topic search JSON"
		summary.APIRequests = h.requestCount("github_topic") - startReqs
		summary.DurationMS = time.Since(started).Milliseconds()
		return discoveryProviderResult{Summary: summary}
	}

	summary.Incomplete = payload.IncompleteResults || payload.TotalCount > len(payload.Items)
	lookupPkg := pkg
	if eco == "python" {
		lookupPkg = distributionKey(pkg)
	}
	var consumers []discoveredConsumer
	for _, it := range payload.Items {
		if ctx.Err() != nil {
			break
		}
		if !validRepo(it.FullName) || it.Fork || it.Private || it.Archived {
			continue
		}
		if producerRepo != "" && strings.EqualFold(it.FullName, producerRepo) {
			continue
		}
		summary.Candidates++
		if summary.Inspected >= limit {
			summary.Incomplete = true
			continue
		}
		summary.Inspected++
		sha, err := fetchGitHubBranchHeadSHA(ctx, h, "github_topic", it.FullName, it.DefaultBranch)
		if err != nil {
			summary.inspectionFailed(fmt.Errorf("%s: %w", it.FullName, err))
			continue
		}
		rawCfg, ok, err := fetchGitHubRawFile(ctx, h, "github_topic", it.FullName, sha, downstreamFile)
		if err != nil {
			summary.inspectionFailed(fmt.Errorf("%s: %w", it.FullName, err))
			continue
		}
		if !ok {
			continue
		}
		cfg, err := parseDownstream(rawCfg)
		if err != nil {
			summary.inspectionFailed(fmt.Errorf("%s: %w", it.FullName, err))
			continue
		}
		if cfg.Ecosystem != eco || cfg.Dependencies[lookupPkg] == "" {
			continue
		}
		target := githubInspection{repo: it.FullName, sha: sha, workdirs: []string{cfg.Workdir}, config: rawCfg}
		cs, err := inspectGitHubCandidateRepo(ctx, h, "github_topic", eco, pkg, target)
		if err != nil {
			summary.inspectionFailed(err)
		}
		consumers = append(consumers, cs...)
		summary.Matched += len(cs)
	}

	summary.APIRequests = h.requestCount("github_topic") - startReqs
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}
