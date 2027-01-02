package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type artifactPackageRecord struct {
	Name             string            `json:"name"`
	Version          string            `json:"version"`
	SourceDir        string            `json:"source_dir"`
	ArtifactFile     string            `json:"artifact_file"`
	ArtifactSHA256   string            `json:"artifact_sha256"`
	IntegritySHA512  string            `json:"integrity_sha512,omitempty"`
	FilesSHA256      string            `json:"files_sha256"`
	NativeExtensions bool              `json:"native_extensions,omitempty"`
	Extensions       []string          `json:"extensions,omitempty"`
	NativeBinaries   map[string]string `json:"native_binaries,omitempty"`
}

type artifactManifest struct {
	Version        int                     `json:"version"`
	Ecosystem      string                  `json:"ecosystem"`
	Revision       string                  `json:"revision"`
	RuntimeABI     string                  `json:"runtime_abi"`
	Toolchain      map[string]string       `json:"toolchain"`
	Packages       []artifactPackageRecord `json:"packages"`
	ManifestSHA256 string                  `json:"manifest_sha256"`
}

type producerBuildRecord struct {
	Side        string            `json:"side"`
	Revision    string            `json:"revision"`
	TreeSHA256  string            `json:"tree_sha256"`
	Image       string            `json:"image"`
	Platform    string            `json:"platform"`
	ElapsedMs   int64             `json:"elapsed_ms"`
	Manifest    *artifactManifest `json:"manifest,omitempty"`
	ArtifactTar string            `json:"-"`
	Failed      bool              `json:"failed,omitempty"`
	FailureKind string            `json:"failure_kind,omitempty"`
	Error       string            `json:"error,omitempty"`
}

type producerBuildStore struct {
	mu      sync.Mutex
	workDir string
	helper  string
	helperH string
	cache   string
	offline bool
	builds  map[string]*producerBuildEntry
}

type producerBuildEntry struct {
	done chan struct{}
	rec  producerBuildRecord
	err  error
}

func newProducerBuildStore(workDir, helperDir, helperHash, cacheDir string, offline bool) *producerBuildStore {
	return &producerBuildStore{
		workDir: workDir,
		helper:  helperDir,
		helperH: helperHash,
		cache:   cacheDir,
		offline: offline,
		builds:  map[string]*producerBuildEntry{},
	}
}

// buildOnce deduplicates producer builds across all suites sharing the same
// (side, revision tree digest, image digest, platform, build commands).
func (s *producerBuildStore) buildOnce(
	ctx context.Context,
	cleaner *dockerCleaner,
	side string,
	source downstreamSource,
	producer *producerPlan,
	imageID, platform string,
) (producerBuildRecord, error) {
	keyData, _ := json.Marshal([]any{side, source.Digest, producer, imageID, platform})
	key := checksum(keyData)

	s.mu.Lock()
	entry, ok := s.builds[key]
	if !ok {
		entry = &producerBuildEntry{done: make(chan struct{})}
		s.builds[key] = entry
		s.mu.Unlock()

		entry.rec, entry.err = s.runProducerBuild(ctx, cleaner, side, key[:12], source, producer, imageID, platform)
		close(entry.done)
		return entry.rec, entry.err
	}
	s.mu.Unlock()
	<-entry.done
	return entry.rec, entry.err
}

func (s *producerBuildStore) runProducerBuild(
	ctx context.Context,
	cleaner *dockerCleaner,
	side, tag string,
	source downstreamSource,
	producer *producerPlan,
	imageID, platform string,
) (producerBuildRecord, error) {
	started := time.Now()
	rec := producerBuildRecord{
		Side:       side,
		Revision:   source.Revision,
		TreeSHA256: source.Digest,
		Image:      imageID,
		Platform:   platform,
	}
	buildDir := filepath.Join(s.workDir, "pbuild-"+side+"-"+tag)
	if err := os.MkdirAll(buildDir, 0755); err != nil {
		return rec, err
	}
	srcTar := filepath.Join(buildDir, "producer.tar")
	if err := writeDownstreamTar(srcTar, "producer", source); err != nil {
		return rec, err
	}

	timeout := time.Duration(producer.TimeoutSec * float64(time.Second))
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	env := producer.Env
	if len(env) == 0 {
		env = nil
	}
	inputPayload := map[string]any{
		"producer_workdir":  producer.Workdir,
		"ecosystem":         producer.Ecosystem,
		"revision":          source.Revision,
		"producer_packages": producer.Packages,
		"producer_build":    producer.Build,
		"env":               env,
	}

	mounts := map[string]string{
		"producer.tar": srcTar,
	}

	// Prepare producer build dependencies (only when lockfiles / build commands need them)
	if needsProducerPrepare(producer.Ecosystem, source.files, producer.Build) {
		prepKey := producerPrepareCacheKey(s.helperH, imageID, platform, source.Digest, inputPayload)
		prepTar := filepath.Join(buildDir, "producer_deps.tar")
		if _, err := runCachedStage(ctx, s.cache, s.offline, prepKey, prepTar, func(dst string) error {
			return runWorkerStageToFile(ctx, cleaner, imageID, platform, s.helper, "producer_prepare", inputPayload, mounts, "bridge", 0, "", timeout, dst)
		}); err != nil {
			rec.ElapsedMs = time.Since(started).Milliseconds()
			rec.Failed = true
			rec.FailureKind = stageFailureKind(err, "prepare_error")
			rec.Error = err.Error()
			return rec, nil
		}
		mounts["producer_deps.tar"] = prepTar
	}

	artifactsTar := filepath.Join(buildDir, "artifacts.tar")
	if err := runWorkerStageToFile(ctx, cleaner, imageID, platform, s.helper, "producer_build", inputPayload, mounts, "none", 0, "", timeout, artifactsTar); err != nil {
		rec.ElapsedMs = time.Since(started).Milliseconds()
		rec.Failed = true
		rec.FailureKind = stageFailureKind(err, "artifact_error")
		rec.Error = err.Error()
		return rec, nil
	}

	manifest, err := readManifestFromArtifactsTar(artifactsTar)
	if err != nil {
		rec.ElapsedMs = time.Since(started).Milliseconds()
		rec.Failed = true
		rec.FailureKind = "manifest_error"
		rec.Error = err.Error()
		return rec, nil
	}
	rec.ElapsedMs = time.Since(started).Milliseconds()
	rec.Manifest = &manifest
	rec.ArtifactTar = artifactsTar
	return rec, nil
}

func needsProducerPrepare(eco string, files tree, buildCmds commandList) bool {
	if eco == "npm" {
		var pkg struct {
			PackageManager       string            `json:"packageManager"`
			Scripts              map[string]string `json:"scripts"`
			Dependencies         map[string]string `json:"dependencies"`
			DevDependencies      map[string]string `json:"devDependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
		}
		_ = json.Unmarshal(files["package.json"].data, &pkg)
		if strings.HasPrefix(pkg.PackageManager, "pnpm@") || strings.HasPrefix(pkg.PackageManager, "yarn@") {
			return true
		}
		if _, ok := files["pnpm-workspace.yaml"]; ok {
			return true
		}
		if _, ok := files["package-lock.json"]; ok {
			return true
		}
		if _, ok := files["pnpm-lock.yaml"]; ok {
			return true
		}
		if _, ok := files["yarn.lock"]; ok {
			return true
		}
		hasBuild := len(buildCmds) > 0 || strings.TrimSpace(pkg.Scripts["build"]) != ""
		hasDeps := len(pkg.Dependencies) > 0 || len(pkg.DevDependencies) > 0 || len(pkg.OptionalDependencies) > 0
		if !hasBuild || !hasDeps {
			for name, f := range files {
				if name == "package.json" || !strings.HasSuffix(name, "/package.json") || strings.Contains(name, "node_modules/") {
					continue
				}
				var sub struct {
					Scripts              map[string]string `json:"scripts"`
					Dependencies         map[string]string `json:"dependencies"`
					DevDependencies      map[string]string `json:"devDependencies"`
					OptionalDependencies map[string]string `json:"optionalDependencies"`
				}
				if json.Unmarshal(f.data, &sub) != nil {
					continue
				}
				if strings.TrimSpace(sub.Scripts["build"]) != "" {
					hasBuild = true
				}
				if len(sub.Dependencies) > 0 || len(sub.DevDependencies) > 0 || len(sub.OptionalDependencies) > 0 {
					hasDeps = true
				}
			}
		}
		if hasBuild && hasDeps {
			return true
		}
	}
	if eco == "ruby" && len(buildCmds) > 0 {
		if _, ok := files["Gemfile"]; ok {
			return true
		}
	}
	return false
}

func producerPrepareCacheKey(helperHash, imageID, platform, digest string, inputs map[string]any) string {
	raw, _ := json.Marshal([]any{"producer_prepare", helperHash, imageID, platform, digest, inputs})
	return checksum(raw)
}

func resolveEnvironment(ctx context.Context, image string, packages []string, o checkOptions) (string, string, error) {
	id, platform, err := resolveOrPullImage(ctx, image, o.pullImages, o.offline)
	if err != nil || len(packages) == 0 {
		return id, platform, err
	}
	return buildLayeredAptImage(ctx, id, packages, o.offline)
}

func readManifestFromArtifactsTar(tarPath string) (artifactManifest, error) {
	var m artifactManifest
	f, err := os.Open(tarPath)
	if err != nil {
		return m, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return m, err
		}
		if hdr.Name == "artifacts/artifact_manifest.json" || hdr.Name == "./artifacts/artifact_manifest.json" {
			data, err := io.ReadAll(io.LimitReader(tr, 4<<20))
			if err != nil {
				return m, err
			}
			if err := json.Unmarshal(data, &m); err != nil {
				return m, fmt.Errorf("invalid artifact_manifest.json: %w", err)
			}
			if m.Version != 1 || len(m.Packages) == 0 || !digestPattern.MatchString(m.ManifestSHA256) {
				return m, errors.New("incomplete artifact_manifest.json")
			}
			return m, nil
		}
	}
	return m, errors.New("producer build did not emit artifacts/artifact_manifest.json")
}

func installDownstreamHelpers(work string) (string, string, error) {
	dir := filepath.Join(work, "downstream-helpers")
	files, err := fs.Sub(downstreamAssets, "assets/downstream")
	if err != nil {
		return "", "", err
	}
	if err := os.CopyFS(dir, files); err != nil {
		return "", "", err
	}
	if err := makeContainerReadable(dir); err != nil {
		return "", "", err
	}
	h := sha256.New()
	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, werr error) error {
		if werr != nil || entry.IsDir() {
			return werr
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		fmt.Fprintln(h, name, checksum(data))
		return nil
	})
	return dir, fmt.Sprintf("%x", h.Sum(nil)), err
}

func writeDownstreamTar(dstPath, root string, source downstreamSource) error {
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0444)
	if err != nil {
		return err
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for _, file := range slices.Sorted(maps.Keys(source.files)) {
		src := source.files[file]
		if source.links[file] {
			if err := tw.WriteHeader(&tar.Header{Name: root + "/" + file, Typeflag: tar.TypeSymlink, Linkname: string(src.data)}); err != nil {
				return err
			}
			continue
		}
		mode := int64(0644)
		if src.executable {
			mode = 0755
		}
		if err := tw.WriteHeader(&tar.Header{Name: root + "/" + file, Mode: mode, Size: int64(len(src.data))}); err != nil {
			return err
		}
		if _, err := tw.Write(src.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return f.Chmod(0444)
}

func resolveOrPullImage(ctx context.Context, ref string, pullMissing, offline bool) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n") {
		return "", "", fmt.Errorf("invalid Docker image reference %q", ref)
	}
	if ref == "valkey:8" {
		ref = "valkey/valkey:8"
	}
	id, platform, err := inspectLocalLinuxImage(ctx, ref)
	if err == nil {
		return id, platform, nil
	}
	if !errors.Is(err, errImageUnavailable) || strings.HasPrefix(ref, "sha256:") || !pullMissing || offline {
		return "", "", err
	}
	pullCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(pullCtx, "docker", "pull", ref)
	var tail logTail
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&tail, progress(ctx)), io.MultiWriter(&tail, progress(ctx))
	if perr := cmd.Run(); perr != nil {
		return "", "", fmt.Errorf("docker pull %s failed: %w: %s", ref, perr, strings.TrimSpace(string(tail)))
	}
	return inspectLocalLinuxImage(ctx, ref)
}

func inspectLocalLinuxImage(ctx context.Context, ref string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}\t{{.Os}}/{{.Architecture}}", ref)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", fmt.Errorf("Docker is not installed; install Docker before running")
		}
		msg := strings.ToLower(stderr.String())
		if strings.Contains(msg, "permission denied") || strings.Contains(msg, "access is denied") {
			return "", "", fmt.Errorf("Docker access denied: %s", strings.TrimSpace(stderr.String()))
		}
		if strings.Contains(msg, "cannot connect to the docker daemon") || strings.Contains(msg, "daemon is not running") {
			return "", "", fmt.Errorf("Docker daemon is not running: %s", strings.TrimSpace(stderr.String()))
		}
		return "", "", fmt.Errorf("%w: %s (pull locally or pass --pull-images)", errImageUnavailable, ref)
	}
	id, plat, ok := strings.Cut(strings.TrimSpace(stdout.String()), "\t")
	if !ok || !imageDigest.MatchString(id) || (strings.HasPrefix(ref, "sha256:") && id != ref) {
		return "", "", fmt.Errorf("%w: %s", errImageUnavailable, ref)
	}
	if !strings.HasPrefix(plat, "linux/") {
		return "", "", fmt.Errorf("image %s has non-Linux platform %q", ref, plat)
	}
	return id, plat, nil
}

func buildLayeredAptImage(ctx context.Context, baseImage string, pkgs []string, offline bool) (string, string, error) {
	sorted := slices.Clone(pkgs)
	slices.Sort(sorted)
	h := sha256.New()
	fmt.Fprintln(h, baseImage)
	for _, pkg := range sorted {
		if !recipeAptPkgRe.MatchString(pkg) {
			return "", "", fmt.Errorf("invalid apt package %q", pkg)
		}
		fmt.Fprintln(h, pkg)
	}
	tag := fmt.Sprintf("commitkin-apt:%x", h.Sum(nil)[:8])
	if id, platform, err := inspectLocalLinuxImage(ctx, tag); err == nil {
		return id, platform, nil
	}
	if offline {
		return "", "", fmt.Errorf("--offline-setup requires prebuilt apt image %s", tag)
	}
	buildCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	baseTag := fmt.Sprintf("commitkin-base-%s:local", randomName())
	if out, err := exec.CommandContext(buildCtx, "docker", "image", "tag", baseImage, baseTag).CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("tag base image for apt layer: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer cleanupDocker("image", "rm", "--no-prune", baseTag)

	dockerfile := fmt.Sprintf(
		"FROM %s\nRUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install --no-install-recommends -y %s && rm -rf /var/lib/apt/lists/*\n",
		baseTag, strings.Join(sorted, " "),
	)
	cmd := exec.CommandContext(buildCtx, "docker", "build", "--pull=false", "-t", tag, "-")
	cmd.Stdin = strings.NewReader(dockerfile)
	var tail logTail
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&tail, progress(ctx)), io.MultiWriter(&tail, progress(ctx))
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("build apt image: %w: %s", err, strings.TrimSpace(string(tail)))
	}
	return inspectLocalLinuxImage(ctx, tag)
}
