package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type ecosystemRunOptions struct {
	ConfigPath   string
	Suites       []string
	All          bool
	Repo         string
	Branch       string
	Commit       string
	Tag          string
	Release      string
	Base         string
	Head         string
	Local        bool
	LocalDir     string
	SuiteBranch  string
	SuiteRevs    map[string]string // optional pinned consumer SHAs (suite -> sha)
	Mode         string            // "single" or "differential"
	Verify       bool
	ConfirmRetry bool // repeat + rollback confirmation in differential mode
	FailedOnly   bool
	ResumeRunID  string
	Jobs         int
	Runtime      string // "docker" or "host"
	CacheDir     string
	Verbose      bool
	NoRegistry   bool // force source build instead of prebuilt artifact providers
	Human        bool
	JSON         bool
}

type ecosystemAttemptSummary struct {
	Side                  string                      `json:"side"` // "candidate", "base", "repeat", "rollback", "verify_baseline"
	Status                string                      `json:"status"`
	FailedPhase           string                      `json:"failed_phase,omitempty"`
	Error                 string                      `json:"error,omitempty"`
	ProducerSHA           string                      `json:"producer_sha,omitempty"`
	ProducerDigest        string                      `json:"producer_digest,omitempty"`
	ProducerSource        string                      `json:"producer_source,omitempty"`
	PackageManager        string                      `json:"package_manager,omitempty"`
	PackageManagerVersion string                      `json:"package_manager_version,omitempty"`
	NodeVersion           string                      `json:"node_version,omitempty"`
	OverridesApplied      map[string]string           `json:"overrides_applied,omitempty"`
	CompanionsBuilt       []string                    `json:"companions_built,omitempty"`
	Phases                []ecosystemPhaseResult      `json:"phases,omitempty"`
	Verification          ecosystemVerificationResult `json:"verification"`
	LockfileVerified      bool                        `json:"lockfile_verified"`
	TimedOut              bool                        `json:"timed_out,omitempty"`
	DurationMS            int64                       `json:"duration_ms"`
	LogPath               string                      `json:"log_path,omitempty"`
}

type ecosystemSuiteResult struct {
	Suite                 string                    `json:"suite"`
	Repo                  string                    `json:"repo"`
	Branch                string                    `json:"branch"`
	Revision              string                    `json:"revision"`
	Runtime               string                    `json:"runtime"`
	Verdict               string                    `json:"verdict"`
	ArtifactVerified      bool                      `json:"artifact_verified"`
	CacheHits             int                       `json:"cache_hits"`
	DurationMS            int64                     `json:"duration_ms"`
	Error                 string                    `json:"error,omitempty"`
	ExpectedFailureReason string                    `json:"expected_failure_reason,omitempty"`
	Attempts              []ecosystemAttemptSummary `json:"attempts,omitempty"`
}

type ecosystemRunReport struct {
	Version       int                      `json:"version"`
	Command       string                   `json:"command"`
	RunID         string                   `json:"run_id"`
	EcosystemName string                   `json:"ecosystem_name"`
	ConfigPath    string                   `json:"config_path,omitempty"`
	ConfigSHA256  string                   `json:"config_sha256,omitempty"`
	Mode          string                   `json:"mode"`
	Runtime       string                   `json:"runtime"`
	ProducerRepo  string                   `json:"producer_repo"`
	BaseSHA       string                   `json:"base_sha,omitempty"`
	CandidateSHA  string                   `json:"candidate_sha,omitempty"`
	Release       string                   `json:"release,omitempty"`
	StartedAt     string                   `json:"started_at"`
	FinishedAt    string                   `json:"finished_at,omitempty"`
	DurationMS    int64                    `json:"duration_ms"`
	Verdict       string                   `json:"verdict"` // "passed", "failed", "regression", "incomplete"
	Summary       ecosystemRunSummary      `json:"summary"`
	ProducerBuild *ecosystemArtifactRecord `json:"producer_build,omitempty"`
	Suites        []ecosystemSuiteResult   `json:"suites"`
	Error         string                   `json:"error,omitempty"`
}

type ecosystemRunSummary struct {
	Total                       int `json:"total"`
	Passed                      int `json:"passed"`
	ConfirmedRegressions        int `json:"confirmed_regressions"`
	BuildRegressions            int `json:"build_regressions"`
	ExistingDownstreamFailures  int `json:"existing_downstream_failures"`
	FixedDownstreamFailures     int `json:"fixed_downstream_failures"`
	Flaky                       int `json:"flaky"`
	DependencyResolutionFailure int `json:"dependency_resolution_failures"`
	Timeouts                    int `json:"timeouts"`
	InfraFailures               int `json:"infra_failures"`
	Inconclusive                int `json:"inconclusive"`
	Failed                      int `json:"failed"`
	CacheHits                   int `json:"cache_hits"`
}

type ecosystemEngine struct {
	cfg        *ecosystemConfig
	configPath string
	configHash string
	opts       ecosystemRunOptions
	client     *http.Client
	cacheDir   string
	runDir     string
	runner     *ecosystemRuntimeRunner

	mu             sync.Mutex
	producerCache  map[string]*ecosystemArtifactRecord
	companionCache map[string]*ecosystemArtifactRecord
	companionLocks map[string]*sync.Mutex
	consumerSHAs   map[string]string
}

func newEcosystemEngine(cfg *ecosystemConfig, configPath, configHash string, opts ecosystemRunOptions, client *http.Client) (*ecosystemEngine, string, error) {
	cacheDir, err := defaultEcosystemCacheDir(opts.CacheDir)
	if err != nil {
		return nil, "", err
	}
	runsRoot, err := defaultEcosystemRunsDir()
	if err != nil {
		return nil, "", err
	}
	runID := opts.ResumeRunID
	if runID == "" {
		runID = fmt.Sprintf("%s-%s", cfg.Name, time.Now().UTC().Format("20060102-150405"))
	}
	runDir := filepath.Join(runsRoot, runID)
	if err := os.MkdirAll(filepath.Join(runDir, "logs"), 0755); err != nil {
		return nil, "", err
	}
	if opts.Runtime == "" {
		opts.Runtime = "docker"
	}
	if opts.Jobs <= 0 {
		opts.Jobs = 1
	}
	return &ecosystemEngine{
		cfg:            cfg,
		configPath:     configPath,
		configHash:     configHash,
		opts:           opts,
		client:         client,
		cacheDir:       cacheDir,
		runDir:         runDir,
		runner:         newEcosystemRuntimeRunner(opts.Runtime, cacheDir, opts.Verbose),
		producerCache:  map[string]*ecosystemArtifactRecord{},
		companionCache: map[string]*ecosystemArtifactRecord{},
		companionLocks: map[string]*sync.Mutex{},
		consumerSHAs:   map[string]string{},
	}, runID, nil
}

func (e *ecosystemEngine) lockFor(key string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.companionLocks[key]
	if !ok {
		m = &sync.Mutex{}
		e.companionLocks[key] = m
	}
	return m
}

func (e *ecosystemEngine) resolveConsumerSHA(ctx context.Context, suite resolvedSuite) (string, error) {
	if e.opts.SuiteRevs != nil {
		if pinned := strings.TrimSpace(e.opts.SuiteRevs[suite.Name]); pinned != "" {
			return pinned, nil
		}
	}
	if suite.Revision != "" {
		return suite.Revision, nil
	}
	key := suite.Repo + "@" + suite.Branch
	e.mu.Lock()
	if sha, ok := e.consumerSHAs[key]; ok {
		e.mu.Unlock()
		return sha, nil
	}
	e.mu.Unlock()

	sha, err := resolveRemoteGitSHA(ctx, suite.Repo, suite.Branch)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	e.consumerSHAs[key] = sha
	e.mu.Unlock()
	return sha, nil
}

type producerTarget struct {
	Repo     string
	Ref      string
	Commit   string
	LocalDir string
	Release  string
}

func (e *ecosystemEngine) resolveProducerTarget(ctx context.Context, side string) (producerTarget, error) {
	repo := e.opts.Repo
	if repo == "" {
		repo = e.cfg.Producer.Repo
	}
	if e.opts.Release != "" && side == "candidate" {
		return producerTarget{Repo: repo, Release: e.opts.Release}, nil
	}
	if side == "base" {
		if e.opts.Local {
			dir := e.opts.LocalDir
			if dir == "" {
				var err error
				dir, err = os.Getwd()
				if err != nil {
					return producerTarget{}, err
				}
			}
			baseRef := e.opts.Base
			if baseRef == "" {
				baseRef = "HEAD"
			}
			out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", baseRef+"^{commit}").Output()
			if err != nil {
				return producerTarget{}, fmt.Errorf("resolve local base %q: %w", baseRef, err)
			}
			return producerTarget{Repo: dir, Commit: strings.TrimSpace(string(out))}, nil
		}
		ref := e.opts.Base
		if ref == "" {
			ref = e.cfg.Producer.DefaultBranch
		}
		if ref == "" {
			ref = "main"
		}
		sha, err := resolveRemoteGitSHA(ctx, repo, ref)
		if err != nil {
			return producerTarget{}, err
		}
		return producerTarget{Repo: repo, Ref: ref, Commit: sha}, nil
	}

	// Candidate side
	if e.opts.Local {
		dir := e.opts.LocalDir
		if dir == "" {
			var err error
			dir, err = os.Getwd()
			if err != nil {
				return producerTarget{}, err
			}
		}
		if e.opts.Head != "" {
			out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", e.opts.Head+"^{commit}").Output()
			if err != nil {
				return producerTarget{}, fmt.Errorf("resolve local head %q: %w", e.opts.Head, err)
			}
			return producerTarget{Repo: dir, Commit: strings.TrimSpace(string(out))}, nil
		}
		return producerTarget{Repo: dir, LocalDir: dir}, nil
	}
	ref := e.opts.Head
	if ref == "" {
		ref = e.opts.Commit
	}
	if ref == "" {
		ref = e.opts.Tag
	}
	if ref == "" {
		ref = e.opts.Branch
	}
	if ref == "" {
		ref = e.cfg.Producer.DefaultBranch
	}
	if ref == "" {
		ref = "main"
	}
	sha, err := resolveRemoteGitSHA(ctx, repo, ref)
	if err != nil {
		return producerTarget{}, err
	}
	return producerTarget{Repo: repo, Ref: ref, Commit: sha}, nil
}

// prepareProducerArtifact builds or fetches the upstream producer packages once
// and caches them in the content-addressed artifact store.
func (e *ecosystemEngine) prepareProducerArtifact(ctx context.Context, target producerTarget, nodeMajor string) (*ecosystemArtifactRecord, error) {
	started := time.Now()
	if target.Release != "" {
		pkgs := map[string]string{}
		vers := map[string]string{}
		for _, p := range e.cfg.Producer.Packages {
			pkgs[p.Name] = ""
			vers[p.Name] = target.Release
		}
		return &ecosystemArtifactRecord{
			Name:       e.cfg.Name,
			Repo:       target.Repo,
			Source:     "release",
			Digest:     "release:" + target.Release,
			Packages:   pkgs,
			Versions:   vers,
			DurationMS: time.Since(started).Milliseconds(),
		}, nil
	}

	buildNode := nodeMajor
	if buildNode == "" {
		buildNode = e.cfg.Defaults.Runtime
	}
	if buildNode == "" {
		buildNode = "26"
	}

	var identity string
	if target.LocalDir != "" {
		treeHash, err := hashDirectoryTree(target.LocalDir)
		if err != nil {
			return nil, fmt.Errorf("hash local producer tree: %w", err)
		}
		identity = "local:" + treeHash
	} else {
		identity = "git:" + target.Commit
	}

	buildSpecBytes, _ := json.Marshal(e.cfg.Producer.Build)
	cacheKey := artifactCacheKey("producer", e.cfg.Name, target.Repo, identity, buildNode, string(buildSpecBytes), fmt.Sprintf("verify=%v", e.opts.Verify), fmt.Sprintf("noreg=%v", e.opts.NoRegistry))

	mu := e.lockFor("producer:" + cacheKey)
	mu.Lock()
	defer mu.Unlock()

	if rec, ok := e.producerCache[cacheKey]; ok {
		copied := *rec
		copied.CacheHit = true
		return &copied, nil
	}
	if cached, ok := readCachedArtifact(e.cacheDir, cacheKey); ok {
		e.producerCache[cacheKey] = cached
		return cached, nil
	}

	workDir, err := os.MkdirTemp("", "commitkin-eco-producer-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	_ = os.Chmod(workDir, 0777)

	repoDir := filepath.Join(workDir, "repo")
	var commitSHA string
	if target.LocalDir != "" {
		if err := copyTree(target.LocalDir, repoDir, true); err != nil {
			return nil, fmt.Errorf("snapshot local producer: %w", err)
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", target.LocalDir, "rev-parse", "HEAD").Output(); err == nil {
			commitSHA = strings.TrimSpace(string(out)) + "-dirty"
		} else {
			commitSHA = identity
		}
	} else {
		commitSHA, err = checkoutGitRepo(ctx, target.Repo, target.Ref, target.Commit, repoDir, true)
		if err != nil {
			return nil, fmt.Errorf("checkout producer %s: %w", target.Repo, err)
		}
	}

	if e.cfg.Producer.ExpectedRootName != "" {
		pkg, _, err := readJSONObjectFile(filepath.Join(repoDir, "package.json"))
		if err != nil {
			return nil, fmt.Errorf("read producer package.json: %w", err)
		}
		gotName, _ := pkg["name"].(string)
		if gotName != e.cfg.Producer.ExpectedRootName {
			return nil, fmt.Errorf("expected producer package.json name %q, got %q", e.cfg.Producer.ExpectedRootName, gotName)
		}
	}

	sourceKind := "source_build"
	var tarballDigest string
	usedProvider := false

	if target.LocalDir == "" && !e.opts.Verify && !e.opts.NoRegistry && len(e.cfg.Producer.ArtifactProviders) > 0 {
		ok, provName, digest, err := tryArtifactProviders(ctx, e.client, e.cfg, commitSHA, repoDir)
		if err != nil {
			if e.opts.Verbose {
				fmt.Fprintf(os.Stderr, "[commitkin] artifact provider failed (%v), falling back to source build\n", err)
			}
		} else if ok {
			usedProvider = true
			sourceKind = "provider:" + provName
			tarballDigest = digest
		}
	}

	if !usedProvider {
		containerRepoDir := repoDir
		if e.opts.Runtime == "docker" {
			containerRepoDir = "/work/repo"
		}
		env := make(map[string]string)
		maps.Copy(env, e.cfg.Defaults.Env)
		maps.Copy(env, e.cfg.Producer.Build.Env)

		installCmds := e.cfg.Producer.Build.Install
		if len(installCmds) == 0 {
			installCmds = []string{"pnpm install --frozen-lockfile"}
		}
		buildCmds := e.cfg.Producer.Build.Commands
		if len(buildCmds) == 0 {
			buildCmds = []string{"pnpm run build"}
		}

		res, err := e.runner.run(ctx, ecosystemExecRequest{
			Label:       "producer-" + e.cfg.Name,
			NodeMajor:   buildNode,
			Timeout:     20 * time.Minute,
			Memory:      e.cfg.Defaults.Memory,
			ShmSize:     e.cfg.Defaults.ShmSize,
			PidsLimit:   e.cfg.Defaults.PidsLimit,
			CPUs:        e.cfg.Defaults.CPUs,
			WorkHostDir: workDir,
			Spec: ecosystemDriverSpec{
				Action:          "build_producer",
				RepoDir:         containerRepoDir,
				Workdir:         e.cfg.Producer.Build.Workdir,
				PackageManager:  e.cfg.Producer.Build.PackageManager,
				InstallCommands: installCmds,
				BuildCommands:   buildCmds,
				Verify:          e.opts.Verify,
				VerifyCommands:  e.cfg.Producer.Build.VerifyCommands,
				Env:             env,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("producer build execution error: %w", err)
		}
		if res.Status != "passed" {
			return nil, fmt.Errorf("producer build failed (%s): %s", res.FailedPhase, res.Error)
		}
	}

	// Stage only the exported package directories into the immutable artifact cache.
	stageDir := filepath.Join(workDir, "staged-packages")
	pkgs := map[string]string{}
	vers := map[string]string{}
	digestHasher := sha256.New()
	if tarballDigest != "" {
		digestHasher.Write([]byte(tarballDigest))
	}
	for _, p := range e.cfg.Producer.Packages {
		srcPkgDir := filepath.Join(repoDir, filepath.FromSlash(p.Dir))
		if !fileExists(filepath.Join(srcPkgDir, "package.json")) {
			return nil, fmt.Errorf("producer package %q missing package.json at %s", p.Name, p.Dir)
		}
		relOut := p.Dir
		if relOut == "" || relOut == "." {
			relOut = sanitizeDockerName(p.Name)
		}
		dstPkgDir := filepath.Join(stageDir, filepath.FromSlash(relOut))
		if err := copyTree(srcPkgDir, dstPkgDir, true); err != nil {
			return nil, fmt.Errorf("stage producer package %s: %w", p.Name, err)
		}
		pkgHash, err := hashDirectoryTree(dstPkgDir)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(digestHasher, "%s=%s\n", p.Name, pkgHash)
		if pkgObj, _, err := readJSONObjectFile(filepath.Join(dstPkgDir, "package.json")); err == nil {
			if v, ok := pkgObj["version"].(string); ok {
				vers[p.Name] = v
			}
		}
		pkgs[p.Name] = filepath.ToSlash(relOut)
	}

	rec := ecosystemArtifactRecord{
		Name:       e.cfg.Name,
		Repo:       target.Repo,
		CommitSHA:  commitSHA,
		Source:     sourceKind,
		Digest:     hex.EncodeToString(digestHasher.Sum(nil)),
		Packages:   pkgs,
		Versions:   vers,
		DurationMS: time.Since(started).Milliseconds(),
	}
	cached, err := writeCachedArtifact(e.cacheDir, cacheKey, rec, stageDir)
	if err != nil {
		return nil, err
	}
	e.producerCache[cacheKey] = cached
	return cached, nil
}

// ensureCompanionArtifact builds a companion repository (e.g. vite-plugin-svelte,
// sveltekit, language-tools, rollup-plugin-svelte) against the candidate producer
// artifact + any required upstream companions, caching the result for reuse.
func (e *ecosystemEngine) ensureCompanionArtifact(ctx context.Context, companionID string, producer *ecosystemArtifactRecord, nodeMajor string) (*ecosystemArtifactRecord, error) {
	comp, ok := e.cfg.Companions[companionID]
	if !ok {
		return nil, fmt.Errorf("unknown companion %q", companionID)
	}
	buildNode := comp.Runtime
	if buildNode == "" {
		buildNode = nodeMajor
	}
	if buildNode == "" {
		buildNode = e.cfg.Defaults.Runtime
	}
	if buildNode == "" {
		buildNode = "26"
	}

	branch := comp.Branch
	if branch == "" {
		branch = "main"
	}
	compSHA := comp.Revision
	if compSHA == "" {
		var err error
		compSHA, err = resolveRemoteGitSHA(ctx, comp.Repo, branch)
		if err != nil {
			return nil, fmt.Errorf("resolve companion %s (%s@%s): %w", companionID, comp.Repo, branch, err)
		}
	}

	// Build any upstream companions explicitly required by this companion first.
	pkgOwner := e.cfg.companionPackageIndex()
	upstreamCompanions := map[string]*ecosystemArtifactRecord{}
	var upstreamDigests []string
	var depIDs []string
	for pkg, val := range comp.Overrides {
		if val.IsTrue() {
			if owner, exists := pkgOwner[pkg]; exists && owner != companionID {
				depIDs = append(depIDs, owner)
			}
		}
	}
	slices.Sort(depIDs)
	depIDs = slices.Compact(depIDs)
	for _, depID := range depIDs {
		depRec, err := e.ensureCompanionArtifact(ctx, depID, producer, buildNode)
		if err != nil {
			return nil, err
		}
		upstreamCompanions[depID] = depRec
		upstreamDigests = append(upstreamDigests, depID+"="+depRec.Digest)
	}

	compSpecBytes, _ := json.Marshal(comp)
	cacheKey := artifactCacheKey(append([]string{"companion", companionID, compSHA, producer.Digest, buildNode, string(compSpecBytes)}, upstreamDigests...)...)

	mu := e.lockFor("companion:" + cacheKey)
	mu.Lock()
	defer mu.Unlock()

	if rec, ok := e.companionCache[cacheKey]; ok {
		copied := *rec
		copied.CacheHit = true
		return &copied, nil
	}
	if cached, ok := readCachedArtifact(e.cacheDir, cacheKey); ok {
		e.companionCache[cacheKey] = cached
		return cached, nil
	}

	started := time.Now()
	workDir, err := os.MkdirTemp("", "commitkin-eco-comp-"+sanitizeDockerName(companionID)+"-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	_ = os.Chmod(workDir, 0777)

	repoDir := filepath.Join(workDir, "repo")
	if _, err := checkoutGitRepo(ctx, comp.Repo, branch, compSHA, repoDir, true); err != nil {
		return nil, fmt.Errorf("checkout companion %s: %w", companionID, err)
	}

	artifactsDir := filepath.Join(workDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0777); err != nil {
		return nil, err
	}
	_ = os.Chmod(artifactsDir, 0777)

	overrideHostPaths := map[string]string{}
	overrideRuntimePaths := map[string]string{}
	overrideSpecs := map[string]string{}

	stageRecord := func(prefix string, rec *ecosystemArtifactRecord, onlyWanted map[string]bool) error {
		if rec.Source == "release" {
			for pkgName, ver := range rec.Versions {
				if onlyWanted != nil && !onlyWanted[pkgName] {
					continue
				}
				overrideSpecs[pkgName] = ver
			}
			return nil
		}
		dstRoot := filepath.Join(artifactsDir, prefix)
		if err := copyTree(rec.HostDir, dstRoot, true); err != nil {
			return err
		}
		for pkgName, rel := range rec.Packages {
			if onlyWanted != nil && !onlyWanted[pkgName] {
				continue
			}
			hostPkg := filepath.Join(dstRoot, filepath.FromSlash(rel))
			runtimePkg := hostPkg
			if e.opts.Runtime == "docker" {
				runtimePkg = filepath.ToSlash(filepath.Join("/artifacts", prefix, filepath.FromSlash(rel)))
			}
			overrideHostPaths[pkgName] = hostPkg
			overrideRuntimePaths[pkgName] = runtimePkg
			overrideSpecs[pkgName] = "file:" + runtimePkg
		}
		return nil
	}

	if err := stageRecord("producer", producer, nil); err != nil {
		return nil, err
	}
	for _, depID := range depIDs {
		depRec := upstreamCompanions[depID]
		wanted := map[string]bool{}
		for pkgName := range depRec.Packages {
			if val, exists := comp.Overrides[pkgName]; exists && val.IsTrue() {
				wanted[pkgName] = true
			}
		}
		if err := stageRecord("comp-"+depID, depRec, wanted); err != nil {
			return nil, err
		}
		// Expand workspace:* siblings inside staged companion repo.
		dstRoot := filepath.Join(artifactsDir, "comp-"+depID)
		if err := expandWorkspaceSiblingOverrides(overrideHostPaths, dstRoot, depRec.Packages); err != nil {
			return nil, err
		}
		for pkgName, rel := range depRec.Packages {
			if _, ok := overrideHostPaths[pkgName]; ok {
				if _, hasRt := overrideRuntimePaths[pkgName]; !hasRt {
					hostPkg := filepath.Join(dstRoot, filepath.FromSlash(rel))
					rtPkg := hostPkg
					if e.opts.Runtime == "docker" {
						rtPkg = filepath.ToSlash(filepath.Join("/artifacts", "comp-"+depID, filepath.FromSlash(rel)))
					}
					overrideRuntimePaths[pkgName] = rtPkg
					overrideSpecs[pkgName] = "file:" + rtPkg
				}
			}
		}
	}
	// Apply explicit string overrides and drop explicit false overrides.
	for pkgName, val := range comp.Overrides {
		if val.IsFalse() {
			delete(overrideSpecs, pkgName)
			delete(overrideHostPaths, pkgName)
			delete(overrideRuntimePaths, pkgName)
		} else if val.String != "" {
			overrideSpecs[pkgName] = val.String
		}
	}

	if err := patchLinkedPackageWorkspaceDeps(overrideHostPaths, overrideRuntimePaths); err != nil {
		return nil, err
	}

	pm, pmVerHint := detectRepoPackageManager(repoDir, "")
	if pmVerHint == "" && pm == "pnpm" {
		pmVerHint = e.probeContainerPMVersion(ctx, buildNode, workDir, pm)
	}
	if err := applyJSOverrides(jsOverrideOptions{
		RepoDir:        repoDir,
		PackageManager: pm,
		PMVersion:      pmVerHint,
		Overrides:      overrideSpecs,
		YarnPreapprove: e.cfg.Producer.PackageManager.YarnPreapprove,
	}); err != nil {
		return nil, fmt.Errorf("apply overrides for companion %s: %w", companionID, err)
	}

	containerRepoDir := repoDir
	if e.opts.Runtime == "docker" {
		containerRepoDir = "/work/repo"
	}
	env := make(map[string]string)
	maps.Copy(env, e.cfg.Defaults.Env)
	maps.Copy(env, comp.Env)

	res, err := e.runner.run(ctx, ecosystemExecRequest{
		Label:        "comp-" + companionID,
		NodeMajor:    buildNode,
		Timeout:      20 * time.Minute,
		Memory:       e.cfg.Defaults.Memory,
		ShmSize:      e.cfg.Defaults.ShmSize,
		PidsLimit:    e.cfg.Defaults.PidsLimit,
		CPUs:         e.cfg.Defaults.CPUs,
		WorkHostDir:  workDir,
		ArtifactsDir: artifactsDir,
		Spec: ecosystemDriverSpec{
			Action:         "companion",
			RepoDir:        containerRepoDir,
			PackageManager: pm,
			BeforeInstall:  comp.BeforeInstall,
			BeforeBuild:    comp.BeforeBuild,
			Build:          comp.Build,
			Env:            env,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("companion %s build error: %w", companionID, err)
	}
	if res.Status != "passed" {
		return nil, fmt.Errorf("companion %s build failed (%s): %s", companionID, res.FailedPhase, res.Error)
	}

	stageDir := filepath.Join(workDir, "staged-companion")
	pkgs := map[string]string{}
	vers := map[string]string{}
	digestHasher := sha256.New()
	pkgNames := make([]string, 0, len(comp.Packages))
	for k := range comp.Packages {
		pkgNames = append(pkgNames, k)
	}
	slices.Sort(pkgNames)
	for _, pkgName := range pkgNames {
		rel := comp.Packages[pkgName]
		srcPkgDir := filepath.Join(repoDir, filepath.FromSlash(rel))
		if !fileExists(filepath.Join(srcPkgDir, "package.json")) {
			continue
		}
		relOut := rel
		if relOut == "" || relOut == "." {
			relOut = sanitizeDockerName(pkgName)
		}
		dstPkgDir := filepath.Join(stageDir, filepath.FromSlash(relOut))
		if err := copyTree(srcPkgDir, dstPkgDir, true); err != nil {
			return nil, fmt.Errorf("stage companion %s/%s: %w", companionID, pkgName, err)
		}
		h, err := hashDirectoryTree(dstPkgDir)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(digestHasher, "%s=%s\n", pkgName, h)
		if pkgObj, _, err := readJSONObjectFile(filepath.Join(dstPkgDir, "package.json")); err == nil {
			if v, ok := pkgObj["version"].(string); ok {
				vers[pkgName] = v
			}
		}
		pkgs[pkgName] = filepath.ToSlash(relOut)
	}

	rec := ecosystemArtifactRecord{
		Name:       companionID,
		Repo:       comp.Repo,
		CommitSHA:  compSHA,
		Source:     "source_build",
		Digest:     hex.EncodeToString(digestHasher.Sum(nil)),
		Packages:   pkgs,
		Versions:   vers,
		DurationMS: time.Since(started).Milliseconds(),
	}
	cached, err := writeCachedArtifact(e.cacheDir, cacheKey, rec, stageDir)
	if err != nil {
		return nil, err
	}
	e.companionCache[cacheKey] = cached
	return cached, nil
}

func (e *ecosystemEngine) probeContainerPMVersion(ctx context.Context, nodeMajor, workHostDir, pm string) string {
	containerRepoDir := filepath.Join(workHostDir, "repo")
	if e.opts.Runtime == "docker" {
		containerRepoDir = "/work/repo"
	}
	res, err := e.runner.run(ctx, ecosystemExecRequest{
		Label:       "pm-probe",
		NodeMajor:   nodeMajor,
		Timeout:     2 * time.Minute,
		Memory:      "2g",
		WorkHostDir: workHostDir,
		Spec: ecosystemDriverSpec{
			Action:         "pm_version",
			RepoDir:        containerRepoDir,
			PackageManager: pm,
			Env:            e.cfg.Defaults.Env,
		},
	})
	if err == nil && res.PackageManagerVersion != "" {
		return res.PackageManagerVersion
	}
	return ""
}

func (e *ecosystemEngine) executeSuiteAttempt(
	ctx context.Context,
	suite resolvedSuite,
	consumerSHA string,
	side string,
	producer *ecosystemArtifactRecord,
) (ecosystemAttemptSummary, int) {
	started := time.Now()
	cacheHits := 0
	if producer != nil && producer.CacheHit {
		cacheHits++
	}
	att := ecosystemAttemptSummary{
		Side: side,
	}
	if producer != nil {
		att.ProducerSHA = producer.CommitSHA
		att.ProducerDigest = producer.Digest
		att.ProducerSource = producer.Source
	}

	logPath := filepath.Join(e.runDir, "logs", fmt.Sprintf("%s-%s.log", suite.Name, side))
	logFile, err := os.Create(logPath)
	if err != nil {
		att.Status = "infra_failure"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	defer logFile.Close()
	att.LogPath = logPath

	// Always place the suite checkout in a fresh temp dir outside any ancestor tsconfig.json
	// (critical for TypeScript 6 / sveltia-cms).
	workDir, err := os.MkdirTemp("", "commitkin-eco-suite-"+sanitizeDockerName(suite.Name)+"-*")
	if err != nil {
		att.Status = "infra_failure"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	defer os.RemoveAll(workDir)
	_ = os.Chmod(workDir, 0777)

	repoDir := filepath.Join(workDir, "repo")
	if _, err := checkoutGitRepo(ctx, suite.Repo, suite.Branch, consumerSHA, repoDir, true); err != nil {
		att.Status = "infra_failure"
		att.FailedPhase = "checkout"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}

	containerRepoDir := repoDir
	if e.opts.Runtime == "docker" {
		containerRepoDir = "/work/repo"
	}

	pm, pmVerHint := detectRepoPackageManager(repoDir, suite.PackageManager)
	if pmVerHint == "" && pm == "pnpm" {
		pmVerHint = e.probeContainerPMVersion(ctx, suite.Runtime, workDir, pm)
	}
	att.PackageManager = pm

	// Optional baseline verification before applying overrides (--verify).
	if side == "verify_baseline" {
		res, err := e.runner.run(ctx, ecosystemExecRequest{
			Label:       suite.Name + "-verify",
			NodeMajor:   suite.Runtime,
			Timeout:     time.Duration(suite.TimeoutMinutes) * time.Minute,
			Memory:      suite.Memory,
			ShmSize:     suite.ShmSize,
			PidsLimit:   suite.PidsLimit,
			CPUs:        suite.CPUs,
			WorkHostDir: workDir,
			LogWriter:   logFile,
			Spec: ecosystemDriverSpec{
				Action:         "suite",
				RepoDir:        containerRepoDir,
				Workdir:        suite.Workdir,
				PackageManager: pm,
				FrozenInstall:  true,
				BeforeInstall:  suite.BeforeInstall,
				BeforeBuild:    suite.BeforeBuild,
				Build:          suite.Build,
				BeforeTest:     suite.BeforeTest,
				Test:           suite.Test,
				Env:            suite.Env,
			},
		})
		att.Status = res.Status
		att.FailedPhase = res.FailedPhase
		att.Error = res.Error
		att.PackageManagerVersion = res.PackageManagerVersion
		att.NodeVersion = res.NodeVersion
		att.Phases = res.Phases
		att.TimedOut = res.TimedOut
		att.DurationMS = time.Since(started).Milliseconds()
		if err != nil && att.Error == "" {
			att.Error = err.Error()
		}
		return att, cacheHits
	}

	// Determine which companions this suite requires (explicit true OR auto from root deps).
	rootDeps, err := readRootManifestDepNames(repoDir)
	if err != nil {
		att.Status = "infra_failure"
		att.FailedPhase = "read_manifest"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}

	needsCompanionPkg := func(pkgName string) bool {
		if val, explicit := suite.Overrides[pkgName]; explicit {
			return val.IsTrue()
		}
		return rootDeps[pkgName]
	}

	companionOrder, _ := e.cfg.companionBuildOrder()
	var neededCompanions []string
	if producer.Source != "release" {
		for _, compID := range companionOrder {
			comp := e.cfg.Companions[compID]
			for pkgName := range comp.Packages {
				if needsCompanionPkg(pkgName) {
					neededCompanions = append(neededCompanions, compID)
					break
				}
			}
		}
	}

	artifactsDir := filepath.Join(workDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0777); err != nil {
		att.Status = "infra_failure"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	_ = os.Chmod(artifactsDir, 0777)

	overrideHostPaths := map[string]string{}
	overrideRuntimePaths := map[string]string{}
	overrideSpecs := map[string]string{}
	expectedProofs := map[string]ecosystemExpectedPackageProof{}
	primaryProducerPkgs := map[string]bool{}
	for _, p := range e.cfg.Producer.Packages {
		primaryProducerPkgs[p.Name] = true
	}

	// Stage producer packages.
	if producer.Source == "release" {
		for pkgName, ver := range producer.Versions {
			overrideSpecs[pkgName] = ver
			expectedProofs[pkgName] = ecosystemExpectedPackageProof{
				Mode:            "release",
				Version:         ver,
				StrictAllCopies: true,
			}
		}
	} else {
		dstRoot := filepath.Join(artifactsDir, "producer")
		if err := copyTree(producer.HostDir, dstRoot, true); err != nil {
			att.Status = "infra_failure"
			att.Error = fmt.Sprintf("stage producer artifacts: %v", err)
			att.DurationMS = time.Since(started).Milliseconds()
			return att, cacheHits
		}
		for pkgName, rel := range producer.Packages {
			hostPkg := filepath.Join(dstRoot, filepath.FromSlash(rel))
			rtPkg := hostPkg
			if e.opts.Runtime == "docker" {
				rtPkg = filepath.ToSlash(filepath.Join("/artifacts", "producer", filepath.FromSlash(rel)))
			}
			overrideHostPaths[pkgName] = hostPkg
			overrideRuntimePaths[pkgName] = rtPkg
			overrideSpecs[pkgName] = "file:" + rtPkg
			digests, ver, err := computePackageVerificationDigests(hostPkg)
			if err != nil {
				att.Status = "infra_failure"
				att.Error = fmt.Sprintf("hash producer package %s: %v", pkgName, err)
				att.DurationMS = time.Since(started).Milliseconds()
				return att, cacheHits
			}
			expectedProofs[pkgName] = ecosystemExpectedPackageProof{
				Mode:            "local",
				Version:         ver,
				Dir:             rtPkg,
				Digests:         digests,
				StrictAllCopies: primaryProducerPkgs[pkgName],
			}
		}
	}

	// Build & stage needed companions (in topological order, reusing cached builds).
	for _, compID := range neededCompanions {
		compRec, err := e.ensureCompanionArtifact(ctx, compID, producer, suite.Runtime)
		if err != nil {
			att.Status = "build_failure"
			att.FailedPhase = "companion:" + compID
			att.Error = err.Error()
			att.DurationMS = time.Since(started).Milliseconds()
			return att, cacheHits
		}
		if compRec.CacheHit {
			cacheHits++
		}
		att.CompanionsBuilt = append(att.CompanionsBuilt, compID)

		dstRoot := filepath.Join(artifactsDir, "comp-"+compID)
		if err := copyTree(compRec.HostDir, dstRoot, true); err != nil {
			att.Status = "infra_failure"
			att.Error = fmt.Sprintf("stage companion %s: %v", compID, err)
			att.DurationMS = time.Since(started).Milliseconds()
			return att, cacheHits
		}

		for pkgName, rel := range compRec.Packages {
			if !needsCompanionPkg(pkgName) {
				continue
			}
			hostPkg := filepath.Join(dstRoot, filepath.FromSlash(rel))
			rtPkg := hostPkg
			if e.opts.Runtime == "docker" {
				rtPkg = filepath.ToSlash(filepath.Join("/artifacts", "comp-"+compID, filepath.FromSlash(rel)))
			}
			overrideHostPaths[pkgName] = hostPkg
			overrideRuntimePaths[pkgName] = rtPkg
			overrideSpecs[pkgName] = "file:" + rtPkg
		}

		// Expand workspace:* sibling dependencies within this companion repo.
		if err := expandWorkspaceSiblingOverrides(overrideHostPaths, dstRoot, compRec.Packages); err != nil {
			att.Status = "infra_failure"
			att.Error = fmt.Sprintf("expand workspace siblings for %s: %v", compID, err)
			att.DurationMS = time.Since(started).Milliseconds()
			return att, cacheHits
		}
		for pkgName, rel := range compRec.Packages {
			if hostPkg, ok := overrideHostPaths[pkgName]; ok {
				if _, hasRt := overrideRuntimePaths[pkgName]; !hasRt {
					rtPkg := hostPkg
					if e.opts.Runtime == "docker" {
						rtPkg = filepath.ToSlash(filepath.Join("/artifacts", "comp-"+compID, filepath.FromSlash(rel)))
					}
					overrideRuntimePaths[pkgName] = rtPkg
					overrideSpecs[pkgName] = "file:" + rtPkg
				}
			}
		}
	}

	// Apply explicit string overrides and drop explicit false overrides.
	for pkgName, val := range suite.Overrides {
		if val.IsFalse() {
			delete(overrideSpecs, pkgName)
			delete(overrideHostPaths, pkgName)
			delete(overrideRuntimePaths, pkgName)
			delete(expectedProofs, pkgName)
		} else if val.String != "" {
			overrideSpecs[pkgName] = val.String
			delete(overrideHostPaths, pkgName)
			delete(overrideRuntimePaths, pkgName)
			expectedProofs[pkgName] = ecosystemExpectedPackageProof{
				Mode:    "release",
				Version: val.String,
			}
		}
	}

	// Rewrite workspace:* in staged companion packages to file:<runtimePath> BEFORE hashing.
	if err := patchLinkedPackageWorkspaceDeps(overrideHostPaths, overrideRuntimePaths); err != nil {
		att.Status = "infra_failure"
		att.Error = fmt.Sprintf("patch companion workspace deps: %v", err)
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}

	// Compute verification digests for staged companion packages too.
	for pkgName, hostPkg := range overrideHostPaths {
		if _, exists := expectedProofs[pkgName]; exists {
			continue
		}
		if digests, ver, err := computePackageVerificationDigests(hostPkg); err == nil {
			expectedProofs[pkgName] = ecosystemExpectedPackageProof{
				Mode:    "local",
				Version: ver,
				Dir:     overrideRuntimePaths[pkgName],
				Digests: digests,
			}
		}
	}

	// Snapshot pre-run digest of staged producer packages to detect tampering.
	preArtifactDigests := map[string]string{}
	for pkgName, hostPkg := range overrideHostPaths {
		if primaryProducerPkgs[pkgName] {
			if h, err := hashDirectoryTree(hostPkg); err == nil {
				preArtifactDigests[pkgName] = h
			}
		}
	}

	if err := applyJSOverrides(jsOverrideOptions{
		RepoDir:        repoDir,
		PackageManager: pm,
		PMVersion:      pmVerHint,
		Overrides:      overrideSpecs,
		YarnPreapprove: e.cfg.Producer.PackageManager.YarnPreapprove,
	}); err != nil {
		att.Status = "dependency_resolution_failure"
		att.FailedPhase = "apply_overrides"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	att.OverridesApplied = overrideSpecs

	res, err := e.runner.run(ctx, ecosystemExecRequest{
		Label:        suite.Name + "-" + side,
		NodeMajor:    suite.Runtime,
		Timeout:      time.Duration(suite.TimeoutMinutes) * time.Minute,
		Memory:       suite.Memory,
		ShmSize:      suite.ShmSize,
		PidsLimit:    suite.PidsLimit,
		CPUs:         suite.CPUs,
		WorkHostDir:  workDir,
		ArtifactsDir: artifactsDir,
		LogWriter:    logFile,
		Spec: ecosystemDriverSpec{
			Action:           "suite",
			RepoDir:          containerRepoDir,
			Workdir:          suite.Workdir,
			PackageManager:   pm,
			BeforeInstall:    suite.BeforeInstall,
			BeforeBuild:      suite.BeforeBuild,
			Build:            suite.Build,
			BeforeTest:       suite.BeforeTest,
			Test:             suite.Test,
			Env:              suite.Env,
			ExpectedPackages: expectedProofs,
		},
	})
	att.Status = res.Status
	att.FailedPhase = res.FailedPhase
	att.Error = res.Error
	att.PackageManagerVersion = res.PackageManagerVersion
	att.NodeVersion = res.NodeVersion
	att.Phases = res.Phases
	att.Verification = res.Verification
	att.TimedOut = res.TimedOut
	att.DurationMS = time.Since(started).Milliseconds()
	if err != nil && att.Error == "" {
		att.Error = err.Error()
	}

	// Host-side pnpm-lock.yaml multi-document override verification whenever install completed.
	installSucceeded := att.Status == "passed" || att.FailedPhase == "before_build" || att.FailedPhase == "build" || att.FailedPhase == "before_test" || att.FailedPhase == "test"
	if pm == "pnpm" && installSucceeded {
		if lockErr := assertPnpmLockfileOverrides(repoDir, overrideSpecs); lockErr != nil {
			att.LockfileVerified = false
			att.Status = "dependency_resolution_failure"
			att.FailedPhase = "verify_lockfile"
			att.Error = lockErr.Error()
		} else {
			att.LockfileVerified = true
		}
	} else if installSucceeded {
		att.LockfileVerified = att.Verification.Verified
	}

	// Verify untrusted container did not tamper with staged producer artifacts.
	if att.Status == "passed" {
		for pkgName, wantHash := range preArtifactDigests {
			gotHash, err := hashDirectoryTree(overrideHostPaths[pkgName])
			if err != nil || gotHash != wantHash {
				att.Status = "dependency_resolution_failure"
				att.FailedPhase = "artifact_integrity"
				att.Error = fmt.Sprintf("staged artifact for %s was modified during test run", pkgName)
				break
			}
		}
	}

	// Missing verification evidence can never be classified as passed.
	if att.Status == "passed" && (!att.Verification.Checked || !att.Verification.Verified) {
		att.Status = "dependency_resolution_failure"
		att.FailedPhase = "verify_overrides"
		att.Error = "candidate dependency substitution was not verified"
	}

	return att, cacheHits
}

func (e *ecosystemEngine) runSuite(ctx context.Context, suite resolvedSuite, baseTarget, candTarget producerTarget, mode string) ecosystemSuiteResult {
	started := time.Now()
	sr := ecosystemSuiteResult{
		Suite:                 suite.Name,
		Repo:                  suite.Repo,
		Branch:                suite.Branch,
		Runtime:               suite.Runtime,
		ExpectedFailureReason: suite.ExpectedFailureReason,
	}

	consumerSHA, err := e.resolveConsumerSHA(ctx, suite)
	if err != nil {
		sr.Verdict = "infra_failure"
		sr.Error = fmt.Sprintf("resolve consumer revision: %v", err)
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}
	sr.Revision = consumerSHA

	candProducer, err := e.prepareProducerArtifact(ctx, candTarget, suite.Runtime)
	if err != nil {
		sr.Verdict = "build_regression"
		sr.Error = err.Error()
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	if mode == "single" {
		if e.opts.Verify {
			vAtt, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "verify_baseline", nil)
			sr.Attempts = append(sr.Attempts, vAtt)
			sr.CacheHits += hits
			if vAtt.Status != "passed" {
				sr.Verdict = classifySingleStatus(vAtt)
				if vAtt.Status == "test_failure" || vAtt.Status == "build_failure" {
					sr.Verdict = "existing_downstream_failure"
				}
				sr.Error = vAtt.Error
				sr.DurationMS = time.Since(started).Milliseconds()
				return sr
			}
		}

		att, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "candidate", candProducer)
		sr.Attempts = append(sr.Attempts, att)
		sr.CacheHits += hits
		sr.ArtifactVerified = att.Verification.Verified && att.LockfileVerified
		sr.Verdict = classifySingleStatus(att)
		sr.Error = att.Error
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	// Differential mode: base vs candidate on the exact same pinned consumer revision.
	baseProducer, err := e.prepareProducerArtifact(ctx, baseTarget, suite.Runtime)
	if err != nil {
		sr.Verdict = "infra_failure"
		sr.Error = fmt.Sprintf("prepare base producer: %v", err)
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	baseAtt, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "base", baseProducer)
	sr.Attempts = append(sr.Attempts, baseAtt)
	sr.CacheHits += hits

	candAtt, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "candidate", candProducer)
	sr.Attempts = append(sr.Attempts, candAtt)
	sr.CacheHits += hits

	sr.ArtifactVerified = baseAtt.Verification.Verified && candAtt.Verification.Verified && baseAtt.LockfileVerified && candAtt.LockfileVerified

	// Confirm regressions via repeat + rollback when enabled (default in differential mode).
	if baseAtt.Status == "passed" && (candAtt.Status == "test_failure" || candAtt.Status == "build_failure") && e.opts.ConfirmRetry {
		repeatAtt, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "repeat", candProducer)
		sr.Attempts = append(sr.Attempts, repeatAtt)
		sr.CacheHits += hits
		if repeatAtt.Status == "passed" {
			sr.Verdict = "flaky"
			sr.Error = "candidate failed once then passed on repeat"
			sr.DurationMS = time.Since(started).Milliseconds()
			return sr
		}
		rollbackAtt, hits := e.executeSuiteAttempt(ctx, suite, consumerSHA, "rollback", baseProducer)
		sr.Attempts = append(sr.Attempts, rollbackAtt)
		sr.CacheHits += hits
		if rollbackAtt.Status != "passed" {
			sr.Verdict = "flaky"
			sr.Error = "base passed initially but failed on rollback verification"
			sr.DurationMS = time.Since(started).Milliseconds()
			return sr
		}
	}

	sr.Verdict, sr.Error = classifyDifferential(baseAtt, candAtt)
	sr.DurationMS = time.Since(started).Milliseconds()
	return sr
}

func classifySingleStatus(att ecosystemAttemptSummary) string {
	switch att.Status {
	case "passed":
		return "passed"
	case "timeout":
		return "timeout"
	case "dependency_resolution_failure":
		return "dependency_resolution_failure"
	case "build_failure":
		return "build_regression"
	case "infra_failure":
		return "infra_failure"
	case "test_failure":
		return "confirmed_regression"
	default:
		return "inconclusive"
	}
}

func classifyDifferential(base, cand ecosystemAttemptSummary) (string, string) {
	// Explicit infrastructure, timeout, or dependency resolution errors always surface honestly.
	for _, att := range []ecosystemAttemptSummary{cand, base} {
		switch att.Status {
		case "timeout":
			return "timeout", att.Error
		case "dependency_resolution_failure":
			return "dependency_resolution_failure", att.Error
		case "infra_failure":
			return "infra_failure", att.Error
		}
	}

	basePassed := base.Status == "passed"
	candPassed := cand.Status == "passed"

	switch {
	case basePassed && candPassed:
		return "passed", ""
	case basePassed && cand.Status == "build_failure":
		return "build_regression", cand.Error
	case basePassed && cand.Status == "test_failure":
		return "confirmed_regression", cand.Error
	case !basePassed && candPassed:
		return "fixed_downstream_failure", ""
	case !basePassed && !candPassed:
		return "existing_downstream_failure", cand.Error
	default:
		return "inconclusive", cand.Error
	}
}

func (e *ecosystemEngine) executeRun(ctx context.Context) (ecosystemRunReport, error) {
	started := time.Now().UTC()

	mode := e.opts.Mode
	if mode == "" {
		if e.opts.Base != "" || e.opts.Head != "" || e.opts.Local {
			mode = "differential"
		} else if e.cfg.Defaults.Mode != "" {
			mode = e.cfg.Defaults.Mode
		} else {
			mode = "single"
		}
	}
	if mode == "differential" && !e.opts.ConfirmRetry {
		// Default to confirmation retries in differential mode unless explicitly disabled.
		e.opts.ConfirmRetry = true
	}

	// Load prior results when resuming or re-running failed suites.
	priorResults := map[string]ecosystemSuiteResult{}
	if e.opts.ResumeRunID != "" || e.opts.FailedOnly {
		if prev, err := loadEcosystemRunReport(e.opts.ResumeRunID); err == nil {
			for _, sr := range prev.Suites {
				priorResults[sr.Suite] = sr
			}
		}
	}

	requested := e.opts.Suites
	if e.opts.All {
		requested = nil
	}
	selectedNames, err := e.cfg.selectSuites(requested)
	if err != nil {
		return ecosystemRunReport{}, err
	}

	var toRun []resolvedSuite
	var carried []ecosystemSuiteResult
	for _, name := range selectedNames {
		if prev, ok := priorResults[name]; ok {
			if e.opts.FailedOnly && prev.Verdict == "passed" {
				carried = append(carried, prev)
				continue
			}
			if e.opts.ResumeRunID != "" && !e.opts.FailedOnly && prev.Verdict == "passed" {
				carried = append(carried, prev)
				continue
			}
		}
		rs, err := e.cfg.resolveSuite(name, e.opts.SuiteBranch)
		if err != nil {
			return ecosystemRunReport{}, err
		}
		toRun = append(toRun, rs)
	}

	candTarget, err := e.resolveProducerTarget(ctx, "candidate")
	if err != nil {
		return ecosystemRunReport{}, err
	}
	var baseTarget producerTarget
	if mode == "differential" {
		baseTarget, err = e.resolveProducerTarget(ctx, "base")
		if err != nil {
			return ecosystemRunReport{}, err
		}
	}

	report := ecosystemRunReport{
		Version:       1,
		Command:       "ecosystem run",
		RunID:         filepath.Base(e.runDir),
		EcosystemName: e.cfg.Name,
		ConfigPath:    e.configPath,
		ConfigSHA256:  e.configHash,
		Mode:          mode,
		Runtime:       e.opts.Runtime,
		ProducerRepo:  candTarget.Repo,
		BaseSHA:       baseTarget.Commit,
		CandidateSHA:  candTarget.Commit,
		Release:       candTarget.Release,
		StartedAt:     started.Format(time.RFC3339),
	}

	// Build candidate producer once upfront for the default Node major so parallel workers reuse it.
	if len(toRun) > 0 {
		if prodRec, err := e.prepareProducerArtifact(ctx, candTarget, e.cfg.Defaults.Runtime); err == nil {
			report.ProducerBuild = prodRec
			if report.CandidateSHA == "" {
				report.CandidateSHA = prodRec.CommitSHA
			}
		}
	}

	results := make([]ecosystemSuiteResult, len(toRun))
	jobs := min(max(e.opts.Jobs, 1), max(len(toRun), 1))
	workCh := make(chan int, len(toRun))
	for i := range toRun {
		workCh <- i
	}
	close(workCh)

	var wg sync.WaitGroup
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range workCh {
				if ctx.Err() != nil {
					results[idx] = ecosystemSuiteResult{
						Suite:   toRun[idx].Name,
						Repo:    toRun[idx].Repo,
						Branch:  toRun[idx].Branch,
						Runtime: toRun[idx].Runtime,
						Verdict: "infra_failure",
						Error:   ctx.Err().Error(),
					}
					continue
				}
				results[idx] = e.runSuite(ctx, toRun[idx], baseTarget, candTarget, mode)
			}
		}()
	}
	wg.Wait()

	allSuites := append(carried, results...)
	slices.SortFunc(allSuites, func(a, b ecosystemSuiteResult) int {
		return strings.Compare(a.Suite, b.Suite)
	})
	report.Suites = allSuites
	report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	report.DurationMS = time.Since(started).Milliseconds()
	report.summarize()

	_ = saveEcosystemRunReport(e.runDir, report)
	return report, nil
}

func (r *ecosystemRunReport) summarize() {
	var s ecosystemRunSummary
	s.Total = len(r.Suites)
	hasRegression := false
	hasIncomplete := false
	for _, sr := range r.Suites {
		s.CacheHits += sr.CacheHits
		switch sr.Verdict {
		case "passed":
			s.Passed++
		case "confirmed_regression":
			s.ConfirmedRegressions++
			s.Failed++
			hasRegression = true
		case "build_regression":
			s.BuildRegressions++
			s.Failed++
			hasRegression = true
		case "existing_downstream_failure":
			s.ExistingDownstreamFailures++
			s.Failed++
		case "fixed_downstream_failure":
			s.FixedDownstreamFailures++
			s.Passed++
		case "flaky":
			s.Flaky++
			hasIncomplete = true
		case "dependency_resolution_failure":
			s.DependencyResolutionFailure++
			s.Failed++
			hasIncomplete = true
		case "timeout":
			s.Timeouts++
			s.Failed++
			hasIncomplete = true
		case "infra_failure":
			s.InfraFailures++
			s.Failed++
			hasIncomplete = true
		default:
			s.Inconclusive++
			hasIncomplete = true
		}
	}
	r.Summary = s
	switch {
	case hasRegression:
		r.Verdict = "regression"
	case hasIncomplete:
		r.Verdict = "incomplete"
	case s.ExistingDownstreamFailures > 0:
		r.Verdict = "failed"
	default:
		r.Verdict = "passed"
	}
}

func (r ecosystemRunReport) exitCode() int {
	if r.Error != "" {
		return 2
	}
	switch r.Verdict {
	case "passed":
		return 0
	case "regression", "failed":
		return 1
	default:
		return 2
	}
}

func saveEcosystemRunReport(runDir string, report ecosystemRunReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), append(data, '\n'), 0644); err != nil {
		return err
	}
	runsRoot := filepath.Dir(runDir)
	_ = os.WriteFile(filepath.Join(runsRoot, "latest"), []byte(report.RunID+"\n"), 0644)
	return nil
}

func loadEcosystemRunReport(runID string) (ecosystemRunReport, error) {
	runsRoot, err := defaultEcosystemRunsDir()
	if err != nil {
		return ecosystemRunReport{}, err
	}
	if strings.TrimSpace(runID) == "" {
		latest, err := os.ReadFile(filepath.Join(runsRoot, "latest"))
		if err != nil {
			return ecosystemRunReport{}, errors.New("no previous ecosystem run found")
		}
		runID = strings.TrimSpace(string(latest))
	}
	if strings.ContainsAny(runID, `/\`) || runID == "." || runID == ".." {
		return ecosystemRunReport{}, fmt.Errorf("invalid run id %q", runID)
	}
	data, err := os.ReadFile(filepath.Join(runsRoot, runID, "run.json"))
	if err != nil {
		return ecosystemRunReport{}, fmt.Errorf("load run %q: %w", runID, err)
	}
	var report ecosystemRunReport
	if err := json.Unmarshal(data, &report); err != nil {
		return ecosystemRunReport{}, err
	}
	return report, nil
}
