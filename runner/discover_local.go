package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func expandUserPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return raw
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, raw[2:])
		}
	}
	return raw
}

func isPrunedLocalDir(name string) bool {
	lower := strings.ToLower(name)
	if excludedMigrationPart(lower) {
		return true
	}
	switch lower {
	case ".git", ".hg", ".svn", ".claude", ".cursor", ".windsurf", ".gemini", ".kiro", ".cline", ".roo",
		".pytest_cache", ".mypy_cache", ".ruff_cache", ".tox", ".bundle", ".cache", ".trash",
		"vendor", "tmp", "log", "target", "dist", "build", "coverage", "library", "applications":
		return true
	}
	return false
}

type dirInodeKey struct {
	dev uint64
	ino uint64
}

func statInodeKey(info fs.FileInfo) (dirInodeKey, bool) {
	if st, ok := info.Sys().(*unix.Stat_t); ok && st != nil {
		return dirInodeKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
	}
	return dirInodeKey{}, false
}

type localRepoCandidate struct {
	root       string
	commonDir  string
	isWorktree bool
	isGit      bool
}

func discoverLocalConsumers(ctx context.Context, dirs []string, eco, pkg, producerCommonDir, producerRoot string, limit int) discoveryProviderResult {
	started := time.Now()
	summary := discoverySourceSummary{
		Source: "local",
		Label:  "Local",
		Status: "ok",
	}

	var repos []localRepoCandidate
	visitedInodes := map[dirInodeKey]bool{}
	var consumers []discoveredConsumer
	successful := 0

	for _, rawDir := range dirs {
		if ctx.Err() != nil {
			break
		}
		dir := expandUserPath(rawDir)
		abs, err := filepath.Abs(dir)
		if err != nil {
			summary.inspectionFailed(err)
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			summary.inspectionFailed(fmt.Errorf("local directory unavailable: %s", rawDir))
			continue
		}
		walkErr := filepath.WalkDir(abs, func(cur string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				summary.inspectionFailed(err)
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if cur != abs && isPrunedLocalDir(d.Name()) {
				return filepath.SkipDir
			}
			fi, statErr := d.Info()
			if statErr != nil {
				summary.inspectionFailed(statErr)
				return filepath.SkipDir
			}
			if key, ok := statInodeKey(fi); ok {
				if visitedInodes[key] {
					return filepath.SkipDir
				}
				visitedInodes[key] = true
			}

			gitMarker := filepath.Join(cur, ".git")
			if ginfo, gerr := os.Lstat(gitMarker); gerr == nil {
				isLinked := !ginfo.IsDir()
				common := resolveGitCommonDir(ctx, cur)
				repos = append(repos, localRepoCandidate{
					root:       cur,
					commonDir:  common,
					isWorktree: isLinked,
					isGit:      true,
				})
				// Do not descend into subdirs of a Git repository; git ls-files inspects monorepo apps inside it.
				return filepath.SkipDir
			} else if !errors.Is(gerr, os.ErrNotExist) {
				summary.inspectionFailed(gerr)
				return filepath.SkipDir
			}

			// Non-Git standalone project root detection.
			hasManifest, err := hasDirectEcosystemManifest(cur, eco)
			if err != nil {
				summary.inspectionFailed(err)
				return filepath.SkipDir
			}
			if hasManifest {
				repos = append(repos, localRepoCandidate{root: cur, isGit: false})
				return filepath.SkipDir
			}
			return nil
		})
		if walkErr != nil {
			summary.inspectionFailed(walkErr)
		}
	}

	deduped := deduplicateLocalWorktrees(repos, producerCommonDir, producerRoot)
	summary.Candidates = len(deduped)
	if len(deduped) > limit {
		summary.Incomplete = true
		deduped = deduped[:limit]
	}
	for _, repo := range deduped {
		if ctx.Err() != nil {
			break
		}
		summary.Inspected++
		found, err := inspectLocalRepoConsumer(ctx, repo, eco, pkg)
		if err != nil {
			summary.inspectionFailed(fmt.Errorf("%s: %w", repo.root, err))
		} else {
			successful++
		}
		consumers = append(consumers, found...)
		summary.Matched += len(found)
	}
	if summary.Error != "" && successful == 0 && len(consumers) == 0 {
		summary.Status = "unavailable"
	}
	summary.DurationMS = time.Since(started).Milliseconds()
	return discoveryProviderResult{Summary: summary, Consumers: consumers}
}

func resolveGitCommonDir(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	raw := strings.TrimSpace(string(out))
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(dir, raw)
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(raw)
}

func deduplicateLocalWorktrees(repos []localRepoCandidate, producerCommonDir, producerRoot string) []localRepoCandidate {
	normProducerRoot := ""
	if producerRoot != "" {
		if r, err := filepath.EvalSymlinks(producerRoot); err == nil {
			normProducerRoot = filepath.Clean(r)
		} else {
			normProducerRoot = filepath.Clean(producerRoot)
		}
	}

	byCommon := map[string][]localRepoCandidate{}
	var nonGit []localRepoCandidate
	var order []string

	for _, r := range repos {
		normRoot := filepath.Clean(r.root)
		if resolved, err := filepath.EvalSymlinks(r.root); err == nil {
			normRoot = filepath.Clean(resolved)
		}
		if normProducerRoot != "" && normRoot == normProducerRoot {
			continue
		}
		if producerCommonDir != "" && r.commonDir != "" && r.commonDir == producerCommonDir {
			continue
		}
		if !r.isGit || r.commonDir == "" {
			nonGit = append(nonGit, r)
			continue
		}
		if _, exists := byCommon[r.commonDir]; !exists {
			order = append(order, r.commonDir)
		}
		byCommon[r.commonDir] = append(byCommon[r.commonDir], r)
	}

	var out []localRepoCandidate
	for _, key := range order {
		group := byCommon[key]
		slices.SortFunc(group, func(a, b localRepoCandidate) int {
			if a.isWorktree != b.isWorktree {
				if !a.isWorktree {
					return -1
				}
				return 1
			}
			aHasCfg := fileExists(filepath.Join(a.root, downstreamFile))
			bHasCfg := fileExists(filepath.Join(b.root, downstreamFile))
			if aHasCfg != bHasCfg {
				if aHasCfg {
					return -1
				}
				return 1
			}
			return strings.Compare(a.root, b.root)
		})
		out = append(out, group[0])
	}
	out = append(out, nonGit...)
	return out
}

func hasDirectEcosystemManifest(dir, eco string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir() && isManifestForEcosystem(eco, e.Name()) {
			return true, nil
		}
	}
	return false, nil
}

func listLocalRepoPaths(ctx context.Context, repo localRepoCandidate) ([]string, bool, error) {
	var out []string
	if repo.isGit {
		// The type tag identifies untracked files without refreshing the
		// index. Even a read-only git status can execute checkout filters.
		var listing limitedLog
		cmd := gitCommand(ctx, repo.root, nil, "-c", "core.fsmonitor=false", "ls-files", "-t", "-z", "--cached", "--others", "--exclude-standard")
		cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
		cmd.Stdout = &listing
		if err := cmd.Run(); err != nil || listing.overflow {
			return nil, false, errors.New("cannot list Git files")
		}
		dirty := false
		for entry := range strings.SplitSeq(listing.String(), "\x00") {
			tag, file, ok := strings.Cut(entry, " ")
			if !ok || !safeSource(file) {
				continue
			}
			if tag == "M" {
				return nil, false, errors.New("resolve Git index conflicts first")
			}
			dirty = dirty || tag == "?"
			out = append(out, file)
		}
		return out, dirty, nil
	}
	err := filepath.WalkDir(repo.root, func(cur string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if cur != repo.root && isPrunedLocalDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repo.root, cur)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if safeSource(rel) {
			out = append(out, rel)
		}
		return nil
	})
	return out, false, err
}

func readLocalMetadata(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, discoverRawBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > discoverRawBodyLimit {
		return nil, fmt.Errorf("%s exceeds the discovery size limit", name)
	}
	return data, nil
}

func inspectLocalRepoConsumer(ctx context.Context, repo localRepoCandidate, eco, pkg string) ([]discoveredConsumer, error) {
	paths, dirty, err := listLocalRepoPaths(ctx, repo)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(repo.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	// Read dependency inputs first. Only load CI and runtime metadata for
	// matching applications, and only use files present in the working tree.
	files := tree{}
	var structure []string
	var inspectionErr error
	read := func(name string) {
		data, err := readLocalMetadata(root, name)
		if err != nil && inspectionErr == nil {
			inspectionErr = err
		}
		files[name] = regularFile(data)
	}
	for _, file := range paths {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info, err := root.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			dirty = true
			continue
		}
		if err != nil {
			return nil, err
		}
		manifest := file == downstreamFile || (isManifestForEcosystem(eco, file) && !isIgnoredManifestPath(file))
		if !info.Mode().IsRegular() {
			if manifest {
				files[file] = regularFile(nil)
				inspectionErr = fmt.Errorf("cannot inspect non-regular file %s", file)
			}
			continue
		}
		if manifest {
			read(file)
		} else {
			structure = append(structure, file)
		}
	}
	matching := map[string]bool{}
	workdirs := discoverAppWorkdirs(eco, sortedTreeKeys(files))
	for _, wd := range workdirs {
		if inspectConsumerDependency(eco, pkg, files, wd).Found {
			matching[wd] = true
		}
	}
	if manifest, ok := files[downstreamFile]; ok && len(matching) == 0 {
		// Keep explicit opt-ins for manifests the static parser cannot
		// resolve, without manufacturing an unrelated workdir.
		cfg, err := parseDownstream(manifest.data)
		if err == nil && cfg.Ecosystem == eco && cfg.Dependencies[pkg] != "" && slices.Contains(workdirs, cfg.Workdir) {
			matching[cfg.Workdir] = true
		}
	}
	if len(matching) == 0 {
		return nil, inspectionErr
	}
	for _, file := range structure {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if shouldFetchMetadataFile(eco, file, matching) {
			read(file)
		} else {
			files[file] = regularFile(nil)
		}
	}

	var repoName, revision string
	if repo.isGit {
		if raw, err := git(ctx, repo.root, nil, "config", "--get", "remote.origin.url"); err == nil {
			repoName, _, _ = remoteName(strings.TrimSpace(string(raw)))
		}
		if raw, err := git(ctx, repo.root, nil, "rev-parse", "--verify", "HEAD"); err == nil {
			revision = strings.TrimSpace(string(raw))
		}
	}

	var out []discoveredConsumer
	for _, wd := range slices.Sorted(maps.Keys(matching)) {
		ev := evaluateConsumerTree(eco, pkg, files, wd)
		c := ev.consumer("local", repoName, revision)
		c.LocalPath = repo.root
		c.Dirty = dirty
		c.DirtyUnknown = repo.isGit && !dirty
		if !repo.isGit {
			c.Status = "insufficient"
			c.Gaps = append(c.Gaps, "local directory is not a Git repository")
		} else if revision == "" {
			c.Status = "insufficient"
			c.Gaps = append(c.Gaps, "expected a committed checkout")
		}
		if inspectionErr != nil {
			c.Status = "insufficient"
			c.Gaps = append(c.Gaps, inspectionErr.Error())
		}
		out = append(out, c)
	}
	return out, inspectionErr
}
