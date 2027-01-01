package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ecosystemArtifactRecord struct {
	Name       string            `json:"name"`
	Repo       string            `json:"repo"`
	CommitSHA  string            `json:"commit_sha"`
	Source     string            `json:"source"` // "provider:<name>", "source_build", "local", "release"
	CacheHit   bool              `json:"cache_hit"`
	Digest     string            `json:"digest"`
	HostDir    string            `json:"host_dir"`
	Packages   map[string]string `json:"packages"` // pkgName -> relDir inside HostDir
	Versions   map[string]string `json:"versions,omitempty"`
	DurationMS int64             `json:"duration_ms"`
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
	cmd := exec.CommandContext(ctx, "git", "ls-remote", url, ref, "refs/heads/"+ref, "refs/tags/"+ref, "refs/tags/"+ref+"^{}")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git ls-remote %s %s: %w (%s)", repo, ref, err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var peeled, direct, fallback string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 || len(fields[0]) != 40 || !isHex(fields[0]) {
			continue
		}
		sha, rname := strings.ToLower(fields[0]), fields[1]
		switch rname {
		case "refs/tags/" + ref + "^{}":
			peeled = sha
		case "refs/heads/" + ref, "refs/tags/" + ref, ref:
			if direct == "" {
				direct = sha
			}
		default:
			if fallback == "" {
				fallback = sha
			}
		}
	}
	for _, cand := range []string{peeled, direct, fallback} {
		if cand != "" {
			return cand, nil
		}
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

	// Skip network fetch if exact commit SHA already exists locally.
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
				// Some hosts disallow shallow fetch of arbitrary non-tip SHAs; retry unshallow.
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

// tryArtifactProviders attempts to fetch a prebuilt package tarball from
// configured artifact providers (e.g. pkg.svelte.dev or pkg.pr.new).
// Returns (true, providerName, digest, nil) on success, or (false, "", "", nil)
// when the provider does not have a build and caller should fall back to building from source.
func tryArtifactProviders(ctx context.Context, client *http.Client, cfg *ecosystemConfig, commitSHA, producerCheckoutDir string) (bool, string, string, error) {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	noRedirectClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: client.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for _, provider := range cfg.Producer.ArtifactProviders {
		for _, pkg := range cfg.Producer.Packages {
			url := strings.NewReplacer(
				"{repo}", cfg.Producer.Repo,
				"{package}", pkg.Name,
				"{sha}", commitSHA,
			).Replace(provider.URLTemplate)

			tarballURL, ok, err := probeArtifactProviderURL(ctx, noRedirectClient, url, provider)
			if err != nil || !ok {
				continue
			}

			unpackDir := provider.UnpackDir
			if unpackDir == "" {
				unpackDir = pkg.Dir
			}
			destDir := filepath.Join(producerCheckoutDir, filepath.FromSlash(unpackDir))
			digest, err := downloadAndUnpackTarball(ctx, client, tarballURL, destDir)
			if err != nil {
				return false, "", "", fmt.Errorf("unpack artifact from %s: %w", tarballURL, err)
			}
			label := provider.Name
			if label == "" {
				label = provider.Type
			}
			return true, label, digest, nil
		}
	}
	return false, "", "", nil
}

func probeArtifactProviderURL(ctx context.Context, client *http.Client, probeURL string, provider ecosystemArtifactProvider) (string, bool, error) {
	maxAttempts := provider.MaxRetries
	if maxAttempts <= 0 {
		maxAttempts = 4
	}
	defaultWait := provider.DefaultRetryAfterSecond
	if defaultWait <= 0 {
		defaultWait = 15
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, probeURL, nil)
		if err != nil {
			return "", false, err
		}
		req.Header.Set("User-Agent", "commitkin/"+version+" (+https://github.com/commitkin/commitkin)")
		resp, err := client.Do(req)
		if err != nil {
			return "", false, err
		}
		_ = resp.Body.Close()

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			if loc != "" {
				if resolved, err := req.URL.Parse(loc); err == nil {
					loc = resolved.String()
				}
				return loc, true, nil
			}
			return "", false, nil
		}
		if resp.StatusCode == http.StatusOK {
			return probeURL, true, nil
		}
		if resp.StatusCode == http.StatusServiceUnavailable && provider.Retry503 && attempt+1 < maxAttempts {
			waitSec := defaultWait
			if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
				if n, err := strconv.Atoi(ra); err == nil && n > 0 && n <= 120 {
					waitSec = n
				}
			}
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(time.Duration(waitSec) * time.Second):
			}
			continue
		}
		return "", false, nil
	}
	return "", false, nil
}

// downloadAndUnpackTarball downloads a .tgz, computes its SHA-256, and safely
// extracts it with --strip-components=1 into destDir (rejecting traversal/symlinks).
func downloadAndUnpackTarball(ctx context.Context, client *http.Client, tarballURL, destDir string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarballURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "commitkin/"+version+" (+https://github.com/commitkin/commitkin)")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, tarballURL)
	}

	const maxTarballBytes = 128 << 20
	tmpFile, err := os.CreateTemp("", "commitkin-artifact-*.tgz")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmpFile, h), io.LimitReader(resp.Body, maxTarballBytes+1))
	_ = tmpFile.Close()
	if err != nil {
		return "", err
	}
	if n > maxTarballBytes {
		return "", fmt.Errorf("tarball %s exceeds %d bytes", tarballURL, maxTarballBytes)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	if err := extractTarGzStripOne(tmpPath, destDir); err != nil {
		return "", err
	}
	return digest, nil
}

func extractTarGzStripOne(tgzPath, destDir string) error {
	f, err := os.Open(tgzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(destDir, 0755); err != nil {
		return err
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}

	tr := tar.NewReader(gz)
	const maxExtractedBytes = 256 << 20
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.ToSlash(filepath.Clean(hdr.Name))
		clean = strings.TrimPrefix(clean, "./")
		parts := strings.SplitN(clean, "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			continue
		}
		rel := filepath.Clean(parts[1])
		if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("unsafe tarball path %q", hdr.Name)
		}
		target := filepath.Join(absDest, rel)
		if target != absDest && !strings.HasPrefix(target, absDest+string(filepath.Separator)) {
			return fmt.Errorf("tarball entry escapes dest: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0755
			if mode == 0 {
				mode = 0644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			written, copyErr := io.Copy(out, io.LimitReader(tr, maxExtractedBytes-total+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			total += written
			if total > maxExtractedBytes {
				return errors.New("extracted tarball exceeds size limit")
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("disallowed link entry in artifact tarball: %q", hdr.Name)
		}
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
	pkgRoot := filepath.Join(cacheDir, "artifacts", key, "payload")
	if !dirExists(pkgRoot) {
		return nil, false
	}
	rec.HostDir = pkgRoot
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

	payloadDst := filepath.Join(tmpDir, "payload")
	if err := copyTree(payloadSrcDir, payloadDst, true); err != nil {
		return nil, err
	}
	rec.HostDir = filepath.Join(finalDir, "payload")
	rec.CacheHit = false
	metaBytes, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "meta.json"), metaBytes, 0644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		// Another parallel worker may have populated the exact same content-addressed key.
		if existing, ok := readCachedArtifact(cacheDir, key); ok {
			return existing, nil
		}
		return nil, err
	}
	return &rec, nil
}
