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

	"go.yaml.in/yaml/v4"
)

type githubRepoMetaInfo struct {
	FullName      string
	DefaultBranch string
	Stars         int
	Archived      bool
	Fork          bool
	Private       bool
	Disabled      bool
}

type githubInspection struct {
	repo, sha string
	workdirs  []string
	// Topic discovery has already read the opt-in at this exact SHA.
	config []byte
}

type githubTreeSnapshot struct {
	Repo          githubRepoMetaInfo
	Revision      string
	Paths         []string
	Truncated     bool
	InspectionErr error
	Files         tree
}

const maxGitHubMetadataFiles = 24

func (s *githubTreeSnapshot) inspectionError() error {
	if s.InspectionErr != nil {
		return s.InspectionErr
	}
	if s.Truncated {
		return fmt.Errorf("GitHub metadata reads truncated to %d files", maxGitHubMetadataFiles)
	}
	return nil
}

func (s *githubTreeSnapshot) consumer(source string, ev evaluatedConsumer) discoveredConsumer {
	c := ev.consumer(source, s.Repo.FullName, s.Revision)
	c.Stars = s.Repo.Stars
	if err := s.inspectionError(); err != nil {
		c.Gaps = append(c.Gaps, err.Error())
		if s.InspectionErr != nil {
			c.Status = "insufficient"
		}
	}
	return c
}

func fetchGitHubRepoMetaInfo(ctx context.Context, h *discoveryHTTPClient, source, repo string) (*githubRepoMetaInfo, error) {
	if !validRepo(repo) {
		return nil, errors.New("invalid repository name")
	}
	u := fmt.Sprintf("%s/repos/%s", strings.TrimRight(h.withDefaults().GitHubBase, "/"), repo)
	headers := map[string]string{"Accept": "application/vnd.github+json"}
	st, _, body, _, err := h.get(ctx, source, u, headers, 512<<10, discoverCacheRepoTTL)
	if err != nil {
		return nil, err
	}
	if st == http.StatusNotFound || st == http.StatusGone {
		return nil, fmt.Errorf("repository %s not found (HTTP %d)", repo, st)
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("GitHub repository metadata returned HTTP %d", st)
	}
	var payload struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Stars         int    `json:"stargazers_count"`
		Archived      bool   `json:"archived"`
		Fork          bool   `json:"fork"`
		Private       bool   `json:"private"`
		Disabled      bool   `json:"disabled"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.FullName == "" {
		payload.FullName = repo
	}
	return &githubRepoMetaInfo{
		FullName:      payload.FullName,
		DefaultBranch: payload.DefaultBranch,
		Stars:         payload.Stars,
		Archived:      payload.Archived,
		Fork:          payload.Fork,
		Private:       payload.Private,
		Disabled:      payload.Disabled,
	}, nil
}

func fetchGitHubBranchHeadSHA(ctx context.Context, h *discoveryHTTPClient, source, repo, branch string) (string, error) {
	if !validRepo(repo) {
		return "", errors.New("invalid repository name")
	}
	ref := "HEAD"
	if strings.TrimSpace(branch) != "" {
		ref = url.PathEscape(branch)
	}
	u := fmt.Sprintf("%s/repos/%s/commits/%s", strings.TrimRight(h.withDefaults().GitHubBase, "/"), repo, ref)
	// Request raw 40-byte SHA to avoid multi-megabyte commit diff payloads (fallback to JSON when servers ignore Accept).
	headers := map[string]string{"Accept": "application/vnd.github.sha"}
	st, _, body, _, err := h.get(ctx, source, u, headers, 512<<10, discoverCacheRepoTTL)
	if err != nil {
		return "", err
	}
	if st != http.StatusOK {
		return "", fmt.Errorf("GitHub commit lookup returned HTTP %d", st)
	}
	raw := strings.TrimSpace(string(body))
	if revisionPattern.MatchString(raw) {
		return raw, nil
	}
	var payload struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || !revisionPattern.MatchString(payload.SHA) {
		return "", errors.New("invalid GitHub HEAD commit SHA")
	}
	return payload.SHA, nil
}

func fetchGitHubTreePaths(ctx context.Context, h *discoveryHTTPClient, source, repo, sha string) ([]string, bool, error) {
	if !validRepo(repo) || !revisionPattern.MatchString(sha) {
		return nil, false, errors.New("invalid repository or commit SHA")
	}
	u := fmt.Sprintf("%s/repos/%s/git/trees/%s?recursive=1", strings.TrimRight(h.withDefaults().GitHubBase, "/"), repo, sha)
	headers := map[string]string{"Accept": "application/vnd.github+json"}
	st, _, body, _, err := h.get(ctx, source, u, headers, discoverAPIBodyLimit, discoverCacheRepoTTL)
	if err != nil {
		return nil, false, err
	}
	if st != http.StatusOK {
		return nil, false, fmt.Errorf("GitHub tree lookup returned HTTP %d", st)
	}
	var payload struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}
	if payload.Tree == nil {
		return nil, false, errors.New("missing GitHub tree listing")
	}
	paths := make([]string, 0, len(payload.Tree))
	for _, entry := range payload.Tree {
		if entry.Type != "blob" || entry.Path == "" || excludedSource(entry.Path) || !safeSource(entry.Path) {
			continue
		}
		paths = append(paths, entry.Path)
	}
	return paths, payload.Truncated, nil
}

func fetchGitHubRawFile(ctx context.Context, h *discoveryHTTPClient, source, repo, sha, filePath string) ([]byte, bool, error) {
	segments := strings.Split(filePath, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	u := fmt.Sprintf("%s/%s/%s/%s", strings.TrimRight(h.withDefaults().GitHubRawBase, "/"), repo, sha, strings.Join(segments, "/"))
	st, _, body, _, err := h.get(ctx, source, u, nil, discoverRawBodyLimit, discoverCacheRepoTTL)
	if err != nil {
		return nil, false, err
	}
	if st == http.StatusNotFound {
		return nil, false, nil
	}
	if st != http.StatusOK {
		return nil, false, fmt.Errorf("raw file %s returned HTTP %d", filePath, st)
	}
	return body, true, nil
}

func shouldFetchMetadataFile(eco, file string, workdirs map[string]bool) bool {
	if file == downstreamFile {
		return true
	}
	if path.Dir(file) == ".github/workflows" {
		lower := strings.ToLower(path.Base(file))
		return !strings.Contains(lower, "commitkin") && (strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml"))
	}
	for wd := range workdirs {
		rel, ok := trimWorkdir(wd, file)
		if !ok {
			continue
		}
		if !strings.Contains(rel, "/") && isManifestForEcosystem(eco, rel) {
			return true
		}
		switch eco {
		case "ruby":
			if rel == ".ruby-version" || rel == "config/database.yml" {
				return true
			}
		case "npm":
			if rel == ".nvmrc" || rel == ".node-version" {
				return true
			}
		case "python":
			if rel == ".python-version" {
				return true
			}
		case "go":
			if rel == "go.sum" {
				return true
			}
		case "rust":
			if rel == "rust-toolchain.toml" || rel == "rust-toolchain" ||
				(strings.HasPrefix(rel, "src/") && strings.HasSuffix(rel, ".rs")) {
				return true
			}
		}
	}
	return false
}

// loadPublicGitHubTree resolves repo metadata, exact HEAD SHA, directory layout,
// and fetches only the small config/manifest/CI files needed for dependency
// verification and setup inference.
func loadPublicGitHubTree(ctx context.Context, h *discoveryHTTPClient, source, eco string, target githubInspection) (*githubTreeSnapshot, error) {
	meta, err := fetchGitHubRepoMetaInfo(ctx, h, source, target.repo)
	if err != nil {
		return nil, err
	}
	canonical, sha := meta.FullName, target.sha
	if sha == "" {
		sha, err = fetchGitHubBranchHeadSHA(ctx, h, source, canonical, meta.DefaultBranch)
		if err != nil {
			return nil, err
		}
	}
	snap := &githubTreeSnapshot{Repo: *meta, Revision: sha, Files: tree{}}
	if source != "check" && (meta.Archived || meta.Disabled || meta.Private) {
		return snap, nil
	}
	paths, truncated, err := fetchGitHubTreePaths(ctx, h, source, canonical, sha)
	if err != nil {
		return nil, err
	}
	workdirs := target.workdirs
	if len(workdirs) == 0 {
		workdirs = discoverAppWorkdirs(eco, paths)
		if len(workdirs) == 0 {
			workdirs = []string{"."}
		}
	}
	wdSet := map[string]bool{}
	for _, wd := range workdirs {
		wdSet[path.Clean(wd)] = true
	}

	snap.Paths = paths
	if truncated {
		snap.InspectionErr = errors.New("GitHub tree listing was truncated")
	}
	var toFetch []string
	for _, p := range paths {
		if shouldFetchMetadataFile(eco, p, wdSet) {
			toFetch = append(toFetch, p)
		} else {
			snap.Files[p] = regularFile(nil)
		}
	}
	// Reserve reads for the maintained config and dependency evidence before
	// considering runtime settings, workflows and inline Rust tests.
	required := func(file string) bool {
		return file == downstreamFile || isManifestForEcosystem(eco, file) || path.Base(file) == "go.sum"
	}
	priority := func(file string) int {
		switch {
		case file == downstreamFile:
			return 0
		case required(file):
			if path.Dir(file) == "." {
				return 1
			}
			return 2
		case path.Dir(file) == ".github/workflows":
			return 4
		case strings.HasSuffix(file, ".rs"):
			return 5
		default:
			return 3
		}
	}
	slices.SortFunc(toFetch, func(a, b string) int {
		if diff := priority(a) - priority(b); diff != 0 {
			return diff
		}
		return strings.Compare(a, b)
	})
	if len(toFetch) > maxGitHubMetadataFiles {
		snap.Truncated = true
		if required(toFetch[maxGitHubMetadataFiles]) {
			snap.InspectionErr = errors.New("dependency manifests exceeded the GitHub metadata inspection limit")
		}
		toFetch = toFetch[:maxGitHubMetadataFiles]
	}
	for _, p := range toFetch {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if p == downstreamFile && target.config != nil {
			snap.Files[p] = regularFile(target.config)
			continue
		}
		data, ok, err := fetchGitHubRawFile(ctx, h, source, canonical, sha, p)
		if err == nil && !ok {
			err = errors.New("listed file returned HTTP 404")
		}
		if err != nil {
			if p == downstreamFile {
				// Its presence still blocks inference even though its contents
				// are unavailable. Never compute a digest for unread data.
				snap.Files[p] = regularFile(nil)
			}
			snap.InspectionErr = errors.Join(snap.InspectionErr, fmt.Errorf("cannot read %s at %s: %w", p, shortRev(sha), err))
			var rl *rateLimitError
			if errors.As(err, &rl) {
				break
			}
			continue
		}
		snap.Files[p] = regularFile(data)
	}
	if target.config != nil {
		if _, ok := snap.Files[downstreamFile]; !ok {
			snap.InspectionErr = errors.New("GitHub tree listing omitted the inspected .commitkin.yml")
			snap.Files[downstreamFile] = regularFile(target.config)
		}
	}
	return snap, nil
}

type evaluatedConsumer struct {
	Workdir       string
	Dependency    dependencyEvidence
	TestFramework string
	Status        string // "configured", "inferred", "unsupported", "insufficient"
	ConfigSource  string // "manifest", "ci", "fallback", "none"
	ConfigSHA256  string
	Config        *downstreamConfig
	Runtime       string
	Services      []string
	AptPackages   []string
	Setup         []string
	TestCommand   string
	Gaps          []string
	Unsupported   string
}

func (ev evaluatedConsumer) consumer(source, repo, revision string) discoveredConsumer {
	return discoveredConsumer{
		Repository: repo, Sources: []string{source}, Workdir: ev.Workdir, Revision: revision,
		Dependency: ev.Dependency, TestFramework: ev.TestFramework,
		Runtime: ev.Runtime, Services: ev.Services, AptPackages: ev.AptPackages,
		Setup: ev.Setup, TestCommand: ev.TestCommand,
		ConfigSource: ev.ConfigSource, ConfigSHA256: ev.ConfigSHA256, Config: ev.Config,
		Status: ev.Status, Gaps: ev.Gaps, Unsupported: ev.Unsupported,
	}
}

func classifyProposalFailure(err error, testFramework string) string {
	if err == nil {
		return "insufficient"
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"unsupported", "not supported", "rspec", "system test", "structure.sql",
		"vitest", "jest", "mocha", "workspaces", "vendor/", "replace", "nightly",
		"mysql2", "trilogy", "lockfile", "node --test only",
	} {
		if strings.Contains(msg, marker) {
			return "unsupported"
		}
	}
	if strings.Contains(msg, "no minitest test files") || testFramework == "None" {
		return "insufficient"
	}
	return "unsupported"
}

func evaluateConsumerTree(eco, pkg string, files tree, workdir string) evaluatedConsumer {
	wd := path.Clean(workdir)
	if eco == "python" {
		pkg = distributionKey(pkg)
	}
	ev := evaluatedConsumer{
		Workdir:       wd,
		Dependency:    inspectConsumerDependency(eco, pkg, files, wd),
		TestFramework: detectTestFramework(eco, files, wd),
		ConfigSource:  "none",
	}

	// Maintained .commitkin.yml always takes priority and is never silently bypassed.
	if manifest, ok := files[downstreamFile]; ok {
		ev.ConfigSource = "manifest"
		if manifest.data == nil {
			ev.Status = "insufficient"
			ev.Gaps = append(ev.Gaps, "invalid .commitkin.yml: empty or unreadable file")
			return ev
		}
		ev.ConfigSHA256 = checksum(manifest.data)
		cfg, err := parseDownstream(manifest.data)
		if err != nil {
			ev.Status = "insufficient"
			ev.Gaps = append(ev.Gaps, err.Error())
			return ev
		}
		if cfg.Workdir != wd {
			ev.Status = "insufficient"
			ev.Gaps = append(ev.Gaps, fmt.Sprintf("maintained .commitkin.yml targets %s instead of %s", cfg.Workdir, wd))
			return ev
		}
		ev.Config = &cfg
		ev.Runtime = cfg.Runtime
		ev.Services = cfg.Services
		ev.AptPackages = cfg.AptPackages
		ev.Setup = cfg.Setup
		ev.TestCommand = cfg.Dependencies[pkg]
		if cfg.Ecosystem != eco || ev.TestCommand == "" {
			ev.Status = "insufficient"
			ev.Gaps = append(ev.Gaps, fmt.Sprintf("maintained .commitkin.yml does not list %s for %s", pkg, eco))
			return ev
		}
		ev.Status = "configured"
		return ev
	}

	if !ev.Dependency.Found {
		ev.Status = "insufficient"
		ev.Gaps = append(ev.Gaps, fmt.Sprintf("dependency %s not verified at inspected revision", pkg))
		return ev
	}

	cfg, source, err := downstreamProposalAt(eco, files, wd, []string{pkg}, nil)
	if err != nil {
		ev.Status = classifyProposalFailure(err, ev.TestFramework)
		ev.ConfigSource = source
		if ev.Status == "unsupported" {
			ev.Unsupported = err.Error()
		}
		ev.Gaps = append(ev.Gaps, err.Error())
		return ev
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		ev.Status = "insufficient"
		ev.Gaps = append(ev.Gaps, err.Error())
		return ev
	}
	parsed, err := parseDownstream(raw)
	if err != nil {
		ev.Status = "unsupported"
		ev.Unsupported = err.Error()
		ev.Gaps = append(ev.Gaps, err.Error())
		return ev
	}
	ev.Config = &parsed
	ev.ConfigSource = source
	ev.ConfigSHA256 = checksum(raw)
	ev.Runtime = parsed.Runtime
	ev.Services = parsed.Services
	ev.AptPackages = parsed.AptPackages
	ev.Setup = parsed.Setup
	ev.TestCommand = parsed.Dependencies[pkg]
	if ev.TestFramework == "None" {
		ev.Status = "insufficient"
		ev.Gaps = append(ev.Gaps, "no test files detected")
		return ev
	}
	for _, name := range requiredConsumerFiles[eco] {
		if len(files[workdirJoin(wd, name)].data) == 0 {
			ev.Status = "unsupported"
			ev.Unsupported = fmt.Sprintf("missing or empty %s required for %s checks", name, eco)
			ev.Gaps = append(ev.Gaps, ev.Unsupported)
			return ev
		}
	}
	ev.Status = "inferred"
	return ev
}

var requiredConsumerFiles = map[string][]string{
	"npm":  {"package.json", "package-lock.json"},
	"go":   {"go.mod", "go.sum"},
	"rust": {"Cargo.toml", "Cargo.lock"},
	"ruby": {"Gemfile", "Gemfile.lock"},
}

func uniqueSortedStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}
