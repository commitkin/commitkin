package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type ecosystemArtifactRecord struct {
	Name       string `json:"name"`
	Adapter    string `json:"adapter,omitempty"`
	Repo       string `json:"repo"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	Source     string `json:"source"` // "provider:<name>", "source_build", "local", "release"
	Release    string `json:"release,omitempty"`
	PRNew      string `json:"pr_new,omitempty"`
	Major      int    `json:"major,omitempty"`
	Version    string `json:"version,omitempty"`
	CacheHit   bool   `json:"cache_hit"`
	Digest     string `json:"digest"`
	HostDir    string `json:"host_dir,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

func defaultEcosystemCacheDir(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(abs, 0755); err != nil {
			return "", err
		}
		return abs, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "commitkin", "ecosystem")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

func defaultEcosystemRunsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".commitkin", "ecosystem-runs")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

func repoCloneURL(repo string) string {
	if strings.Contains(repo, "://") || strings.HasPrefix(repo, "git@") || strings.HasPrefix(repo, "/") || dirExists(repo) {
		return repo
	}
	return "https://github.com/" + repo + ".git"
}

// resolveRemoteGitSHA resolves a branch, tag, or commit ref on a remote git repo
// to an immutable 40-hex commit SHA without downloading the full repository.
func resolveRemoteGitSHA(ctx context.Context, repo, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if len(ref) == 40 && isHex(ref) {
		return strings.ToLower(ref), nil
	}
	if ref == "" {
		ref = "HEAD"
	}
	url := repoCloneURL(repo)
	names := []string{ref}
	if !strings.HasPrefix(ref, "refs/") && ref != "HEAD" {
		names = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}
	args := []string{"ls-remote", "--", url}
	for _, name := range names {
		args = append(args, name)
		if strings.HasPrefix(name, "refs/tags/") {
			args = append(args, name+"^{}")
		}
	}
	out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git ls-remote %s %s: %w (%s)", repo, ref, err, strings.TrimSpace(string(out)))
	}
	resolved := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && len(fields[0]) == 40 && isHex(fields[0]) {
			resolved[fields[1]] = strings.ToLower(fields[0])
		}
	}
	found := ""
	for _, name := range names {
		sha := resolved[name]
		if peeled := resolved[name+"^{}"]; peeled != "" {
			sha = peeled
		}
		if sha == "" {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("ambiguous ref %q in %s, specify refs/heads/ or refs/tags/", ref, repo)
		}
		found = sha
	}
	if found != "" {
		return found, nil
	}
	return "", fmt.Errorf("could not resolve ref %q in %s", ref, repo)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// checkoutGitRepo clones or fetches a repository at an exact commit SHA (or ref)
// into targetDir, leaving a completely clean working tree.
func checkoutGitRepo(ctx context.Context, repo, ref, commitSHA, targetDir string, shallow bool) (string, error) {
	url := repoCloneURL(repo)
	if err := os.MkdirAll(filepath.Dir(targetDir), 0755); err != nil {
		return "", err
	}

	needInit := true
	if dirExists(filepath.Join(targetDir, ".git")) {
		out, err := exec.CommandContext(ctx, "git", "-C", targetDir, "remote", "get-url", "origin").Output()
		if err == nil && strings.TrimSpace(string(out)) == url {
			needInit = false
		} else {
			_ = os.RemoveAll(targetDir)
		}
	} else if dirExists(targetDir) {
		_ = os.RemoveAll(targetDir)
	}

	if needInit {
		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return "", err
		}
		if err := runGitSimple(ctx, targetDir, "init", "-q"); err != nil {
			return "", err
		}
		if err := runGitSimple(ctx, targetDir, "remote", "add", "origin", url); err != nil {
			return "", err
		}
	}

	fetchTarget := commitSHA
	if fetchTarget == "" {
		fetchTarget = ref
	}
	if fetchTarget == "" {
		fetchTarget = "HEAD"
	}

	haveCommit := false
	if len(commitSHA) == 40 && isHex(commitSHA) {
		if err := exec.CommandContext(ctx, "git", "-C", targetDir, "cat-file", "-e", commitSHA+"^{commit}").Run(); err == nil {
			haveCommit = true
		}
	}
	if !haveCommit {
		fetchArgs := []string{"fetch", "--no-tags"}
		if shallow {
			fetchArgs = append(fetchArgs, "--depth=1")
		}
		fetchArgs = append(fetchArgs, "origin", fetchTarget)
		if err := runGitSimple(ctx, targetDir, fetchArgs...); err != nil {
			if shallow {
				if err2 := runGitSimple(ctx, targetDir, "fetch", "--no-tags", "origin", fetchTarget); err2 != nil {
					return "", err
				}
			} else {
				return "", err
			}
		}
	}

	checkoutRef := "FETCH_HEAD"
	if haveCommit {
		checkoutRef = commitSHA
	} else if len(commitSHA) == 40 && isHex(commitSHA) {
		checkoutRef = commitSHA
	}
	if err := runGitSimple(ctx, targetDir, "-c", "advice.detachedHead=false", "checkout", "--force", checkoutRef); err != nil {
		return "", err
	}
	if err := runGitSimple(ctx, targetDir, "clean", "-fdxq"); err != nil {
		return "", err
	}

	headOut, err := exec.CommandContext(ctx, "git", "-C", targetDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("rev-parse HEAD in %s: %w", targetDir, err)
	}
	return strings.TrimSpace(string(headOut)), nil
}

func runGitSimple(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// copyTree copies srcDir into dstDir skipping .git and (optionally) node_modules.
func copyTree(srcDir, dstDir string, skipNodeModules bool) error {
	return filepath.WalkDir(srcDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstDir, 0755)
		}
		base := filepath.Base(p)
		if base == ".git" || (skipNodeModules && base == "node_modules") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dstDir, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0700)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()|0600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
}

func hashDirectoryTree(root string) (string, error) {
	h := sha256.New()
	var paths []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		base := filepath.Base(p)
		if base == ".git" || base == "node_modules" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(paths)
	for _, rel := range paths {
		fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel))
		full := filepath.Join(root, rel)
		info, err := os.Lstat(full)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(full)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "symlink:%s\x00", target)
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func artifactCacheKey(parts ...string) string {
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:24]
}

func readCachedArtifact(cacheDir, key string) (*ecosystemArtifactRecord, bool) {
	metaPath := filepath.Join(cacheDir, "artifacts", key, "meta.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, false
	}
	var rec ecosystemArtifactRecord
	if err := json.Unmarshal(data, &rec); err != nil || rec.Digest == "" {
		return nil, false
	}
	if rec.Release == "" && rec.PRNew == "" {
		pkgRoot := filepath.Join(cacheDir, "artifacts", key, "payload")
		if !dirExists(pkgRoot) {
			return nil, false
		}
		rec.HostDir = pkgRoot
	}
	rec.CacheHit = true
	return &rec, true
}

func writeCachedArtifact(cacheDir, key string, rec ecosystemArtifactRecord, payloadSrcDir string) (*ecosystemArtifactRecord, error) {
	baseDir := filepath.Join(cacheDir, "artifacts")
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		return nil, err
	}
	finalDir := filepath.Join(baseDir, key)
	if existing, ok := readCachedArtifact(cacheDir, key); ok {
		return existing, nil
	}
	tmpDir, err := os.MkdirTemp(baseDir, ".tmp-"+key+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	if payloadSrcDir != "" {
		payloadDst := filepath.Join(tmpDir, "payload")
		if err := copyTree(payloadSrcDir, payloadDst, true); err != nil {
			return nil, err
		}
		rec.HostDir = filepath.Join(finalDir, "payload")
	}
	rec.CacheHit = false
	metaBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "meta.json"), metaBytes, 0644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		if existing, ok := readCachedArtifact(cacheDir, key); ok {
			return existing, nil
		}
		return nil, err
	}
	return &rec, nil
}
