package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ansiEscapeRe  = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	clockTimeRe   = regexp.MustCompile(`\b\d{2}:\d{2}:\d{2}(?:\.\d+)?\b`)
	durationNumRe = regexp.MustCompile(`\b\d+(?:\.\d+)?\s*(?:ms|s)\b`)
	percentNumRe  = regexp.MustCompile(`\b\d+%`)
	failLineRe    = regexp.MustCompile(`(?i)\b(FAIL|FAILED|Error:|AssertionError|TypeError|ReferenceError|SyntaxError|Failed Suites|Failed Tests)\b|^\s*[×✖✕]`)
)

type ecosystemRunOptions struct {
	ConfigPath     string
	Source         string // optional owner/repo or local dir overriding cfg.Source
	SourceSHA      string // optional pinned commit SHA for Source repo
	Suites         []string
	All            bool
	BulkOnly       bool
	Repo           string
	Branch         string
	Commit         string
	Tag            string
	Release        string
	Base           string
	Head           string
	Local          bool
	LocalDir       string
	SuiteBranch    string
	PinnedRevs     map[string]string // optional repo -> sha pins
	ExtraOverrides map[string]string // optional pkg -> ref overrides
	RolldownRef    string
	NitroRef       string
	H3Ref          string
	NitroVersion   string
	ProducerMajor  int
	Mode           string // "single" or "differential"
	Verify         bool
	ConfirmRetry   bool // repeat + rollback confirmation in differential mode
	FailedOnly     bool
	ResumeRunID    string
	Jobs           int
	Runtime        string // "docker" or "host"
	CacheDir       string
	Verbose        bool
	NoRegistry     bool // force source build instead of prebuilt artifact providers
	Human          bool
	JSON           bool
}

type ecosystemAttemptSummary struct {
	Side                  string                      `json:"side"` // "candidate", "base", "repeat", "rollback"
	Status                string                      `json:"status"`
	Skipped               bool                        `json:"skipped,omitempty"`
	SkipReason            string                      `json:"skip_reason,omitempty"`
	FailedPhase           string                      `json:"failed_phase,omitempty"`
	Error                 string                      `json:"error,omitempty"`
	ProducerSHA           string                      `json:"producer_sha,omitempty"`
	ProducerDigest        string                      `json:"producer_digest,omitempty"`
	ProducerSource        string                      `json:"producer_source,omitempty"`
	ProducerMajor         int                         `json:"producer_major,omitempty"`
	ProducerVersion       string                      `json:"producer_version,omitempty"`
	PackageManager        string                      `json:"package_manager,omitempty"`
	PackageManagerVersion string                      `json:"package_manager_version,omitempty"`
	NodeVersion           string                      `json:"node_version,omitempty"`
	DownstreamRepo        string                      `json:"downstream_repo,omitempty"`
	ResolvedRevisions     map[string]string           `json:"resolved_revisions,omitempty"`
	OverridesApplied      map[string]string           `json:"overrides_applied,omitempty"`
	CompanionsBuilt       []string                    `json:"companions_built,omitempty"`
	CommandsExecuted      []string                    `json:"commands_executed,omitempty"`
	Phases                []ecosystemPhaseResult      `json:"phases,omitempty"`
	Verification          ecosystemVerificationResult `json:"verification"`
	LockfileVerified      bool                        `json:"lockfile_verified"`
	TimedOut              bool                        `json:"timed_out,omitempty"`
	DurationMS            int64                       `json:"duration_ms"`
	LogPath               string                      `json:"log_path,omitempty"`
}

type ecosystemSuiteResult struct {
	Suite                 string                    `json:"suite"`
	Module                string                    `json:"module,omitempty"`
	Repo                  string                    `json:"repo,omitempty"`
	Revision              string                    `json:"revision,omitempty"`
	ResolvedRevisions     map[string]string         `json:"resolved_revisions,omitempty"`
	Runtime               string                    `json:"runtime"`
	Verdict               string                    `json:"verdict"`
	Skipped               bool                      `json:"skipped,omitempty"`
	SkipReason            string                    `json:"skip_reason,omitempty"`
	ArtifactVerified      bool                      `json:"artifact_verified"`
	CacheHits             int                       `json:"cache_hits"`
	DurationMS            int64                     `json:"duration_ms"`
	Error                 string                    `json:"error,omitempty"`
	ExpectedFailureReason string                    `json:"expected_failure_reason,omitempty"`
	Attempts              []ecosystemAttemptSummary `json:"attempts,omitempty"`
}

type ecosystemRunReport struct {
	Identity      string                   `json:"identity"`
	Version       int                      `json:"version"`
	Command       string                   `json:"command"`
	RunID         string                   `json:"run_id"`
	EcosystemName string                   `json:"ecosystem_name"`
	Adapter       string                   `json:"adapter"`
	ConfigPath    string                   `json:"config_path,omitempty"`
	ConfigSHA256  string                   `json:"config_sha256,omitempty"`
	Mode          string                   `json:"mode"`
	Runtime       string                   `json:"runtime"`
	ProducerRepo  string                   `json:"producer_repo"`
	ProducerMajor int                      `json:"producer_major,omitempty"`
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
	Skipped                     int `json:"skipped"`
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
	stagedDir  string
	sourceRepo string
	sourceSHA  string
	configHash string
	opts       ecosystemRunOptions
	client     *http.Client
	cacheDir   string
	runDir     string
	runner     *ecosystemRuntimeRunner

	mu            sync.Mutex
	producerCache map[string]*ecosystemArtifactRecord
	buildLocks    map[string]*sync.Mutex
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
		runID = fmt.Sprintf("%s-%s-%s", cfg.Name, time.Now().UTC().Format("20060102-150405"), randomName()[10:18])
	}
	if !filepath.IsLocal(runID) || runID == "." || filepath.Base(runID) != runID {
		return nil, "", errors.New("invalid run ID")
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
		cfg:           cfg,
		configPath:    configPath,
		stagedDir:     filepath.Dir(configPath),
		configHash:    configHash,
		opts:          opts,
		client:        client,
		cacheDir:      cacheDir,
		runDir:        runDir,
		runner:        newEcosystemRuntimeRunner(opts.Runtime, cacheDir, opts.Verbose),
		producerCache: map[string]*ecosystemArtifactRecord{},
		buildLocks:    map[string]*sync.Mutex{},
	}, runID, nil
}

func (e *ecosystemEngine) lockFor(key string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.buildLocks[key]
	if !ok {
		m = &sync.Mutex{}
		e.buildLocks[key] = m
	}
	return m
}

type producerTarget struct {
	Repo     string
	Ref      string
	Tag      string
	Commit   string
	LocalDir string
	Release  string
}

// resolveSource prepares the suite source checkout (pinned external repo or local dir)
// while keeping the suite source revision distinct from producer and downstream revisions.
func (e *ecosystemEngine) resolveSource(ctx context.Context) error {
	var src ecosystemSourceConfig
	if e.cfg.Source != nil {
		src = *e.cfg.Source
	}
	if strings.TrimSpace(e.opts.Source) != "" {
		s := strings.TrimSpace(e.opts.Source)
		if dirExists(s) {
			src = ecosystemSourceConfig{Dir: s}
		} else if validRepo(s) {
			src = ecosystemSourceConfig{Repo: s, SHA: strings.TrimSpace(e.opts.SourceSHA)}
		} else {
			return fmt.Errorf("invalid --source %q: expected owner/repo or existing local directory", s)
		}
	} else if strings.TrimSpace(e.opts.SourceSHA) != "" {
		src.SHA = strings.TrimSpace(e.opts.SourceSHA)
	}

	if src.Dir != "" {
		dir := src.Dir
		if !filepath.IsAbs(dir) && e.configPath != "" {
			dir = filepath.Join(filepath.Dir(e.configPath), dir)
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		if !dirExists(abs) {
			return fmt.Errorf("suite source directory not found: %s", abs)
		}
		e.stagedDir = abs
		e.sourceSHA = gitHeadSHA(ctx, abs)
		e.sourceRepo = inferSourceRepoFromDir(ctx, abs, e.cfg.Name)
	} else if src.Repo != "" {
		sha := src.SHA
		if sha == "" {
			ref := src.Ref
			if ref == "" {
				ref = "HEAD"
			}
			var err error
			sha, err = resolveRemoteGitSHA(ctx, src.Repo, ref)
			if err != nil {
				return fmt.Errorf("resolve suite source %s@%s: %w", src.Repo, ref, err)
			}
		}
		key := artifactCacheKey("source", src.Repo, sha)
		mu := e.lockFor("source:" + key)
		mu.Lock()
		defer mu.Unlock()
		dst := filepath.Join(e.cacheDir, "sources", key)
		readyMarker := filepath.Join(dst, ".commitkin-ready")
		if !fileExists(readyMarker) {
			resolved, err := checkoutGitRepo(ctx, src.Repo, src.Ref, sha, dst, true)
			if err != nil {
				return fmt.Errorf("checkout suite source %s@%s: %w", src.Repo, sha, err)
			}
			sha = resolved
			_ = os.WriteFile(readyMarker, []byte(sha+"\n"), 0644)
		} else if data, err := os.ReadFile(readyMarker); err == nil && strings.TrimSpace(string(data)) != "" {
			sha = strings.TrimSpace(string(data))
		}
		e.stagedDir = dst
		e.sourceRepo = src.Repo
		e.sourceSHA = sha
	}

	if e.stagedDir != "" {
		if err := e.cfg.verifyModuleFilesExist(e.stagedDir); err != nil {
			return err
		}
	}
	return nil
}

func (e *ecosystemEngine) resolveProducerTarget(ctx context.Context, side string, prod ecosystemProducerConfig) (producerTarget, error) {
	repo := e.opts.Repo
	if repo == "" {
		repo = prod.Repo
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
			ref = prod.DefaultBranch
		}
		if ref == "" {
			ref = "main"
		}
		lookup := ref
		if e.opts.Base == "" && !strings.HasPrefix(ref, "refs/") {
			lookup = "refs/heads/" + ref
		}
		sha, err := resolveRemoteGitSHA(ctx, repo, lookup)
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
		ref = prod.DefaultBranch
	}
	if ref == "" {
		ref = "main"
	}
	lookup := ref
	if e.opts.Head == "" && e.opts.Commit == "" {
		if e.opts.Tag != "" {
			lookup = "refs/tags/" + strings.TrimPrefix(ref, "refs/tags/")
		} else {
			lookup = "refs/heads/" + strings.TrimPrefix(ref, "refs/heads/")
		}
	}
	sha, err := resolveRemoteGitSHA(ctx, repo, lookup)
	if err != nil {
		return producerTarget{}, err
	}
	return producerTarget{Repo: repo, Ref: ref, Tag: e.opts.Tag, Commit: sha}, nil
}

// prepareProducerArtifact builds the producer once inside an isolated container
// and caches the resulting artifact (or remote preview URL) content-addressed by
// producer identity, runtime image, and build inputs.
func (e *ecosystemEngine) prepareProducerArtifact(ctx context.Context, target producerTarget, prod ecosystemProducerConfig, image string, aptPackages []string, runtimeVer string) (*ecosystemArtifactRecord, error) {
	started := time.Now()
	if target.Release != "" {
		return &ecosystemArtifactRecord{
			Name:       e.cfg.Name,
			Adapter:    e.cfg.Adapter,
			Repo:       target.Repo,
			Source:     "release",
			Release:    target.Release,
			Version:    target.Release,
			Digest:     "release:" + target.Release,
			DurationMS: time.Since(started).Milliseconds(),
		}, nil
	}

	buildRuntime := runtimeVer
	if buildRuntime == "" {
		buildRuntime = e.cfg.Defaults.Runtime
	}
	if buildRuntime == "" {
		buildRuntime = "26"
	}

	var identity string
	var commitSHA string
	if target.LocalDir != "" {
		treeHash, err := hashDirectoryTree(target.LocalDir)
		if err != nil {
			return nil, fmt.Errorf("hash local producer tree: %w", err)
		}
		identity = "local:" + treeHash
		if target.Commit != "" {
			commitSHA = target.Commit
			identity += ":" + commitSHA
		} else if out, err := exec.CommandContext(ctx, "git", "-C", target.LocalDir, "rev-parse", "HEAD").Output(); err == nil {
			commitSHA = strings.TrimSpace(string(out)) + "-dirty"
		} else {
			commitSHA = identity
		}
	} else {
		identity = "git:" + target.Commit
		commitSHA = target.Commit
	}

	prodJSON, _ := json.Marshal(prod)
	extraJSON, _ := json.Marshal(e.opts.ExtraOverrides)
	cacheKey := artifactCacheKey(
		"producer-v3",
		e.cfg.Adapter,
		prod.Repo,
		string(prodJSON),
		target.Repo,
		identity,
		image,
		strings.Join(aptPackages, ","),
		buildRuntime,
		e.opts.RolldownRef,
		string(extraJSON),
		fmt.Sprintf("verify=%v", e.opts.Verify),
		fmt.Sprintf("noreg=%v", e.opts.NoRegistry),
	)

	mu := e.lockFor("producer:" + cacheKey)
	mu.Lock()
	defer mu.Unlock()

	e.mu.Lock()
	record, ok := e.producerCache[cacheKey]
	e.mu.Unlock()
	if ok {
		copied := *record
		copied.CacheHit = true
		return &copied, nil
	}
	if cached, ok := readCachedArtifact(e.cacheDir, cacheKey); ok {
		e.mu.Lock()
		e.producerCache[cacheKey] = cached
		e.mu.Unlock()
		return cached, nil
	}

	workDir, err := os.MkdirTemp("", "commitkin-eco-producer-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	_ = os.Chmod(workDir, 0777)

	producerRepo := target.Repo
	isLocal := target.LocalDir != ""
	var producerHostDir string

	// If target.Repo is a local git directory (e.g. local base commit or --local),
	// stage the checked-out commit or working tree inside workDir so Docker sees it.
	if isLocal {
		dst := filepath.Join(workDir, "workspace", "local-producer")
		if err := copyTree(target.LocalDir, dst, true); err != nil {
			return nil, fmt.Errorf("snapshot local producer: %w", err)
		}
		// Initialize a lightweight git repo in the staged snapshot so producer
		// build scripts that invoke `git grep` or `git rev-parse` (e.g. vuejs/core) work.
		_ = runGitSimple(ctx, dst, "init", "-q")
		_ = runGitSimple(ctx, dst, "add", "-A")
		_ = runGitSimple(ctx, dst, "-c", "user.name=commitkin", "-c", "user.email=commitkin@local", "commit", "-q", "--no-gpg-sign", "-m", "local-snapshot")
		if e.opts.Runtime == "docker" {
			producerHostDir = "/work/workspace/local-producer"
		} else {
			producerHostDir = dst
		}
		producerRepo = prod.Repo
	} else if dirExists(target.Repo) {
		dst := filepath.Join(workDir, "workspace", "local-producer")
		if _, err := checkoutGitRepo(ctx, target.Repo, target.Ref, target.Commit, dst, false); err != nil {
			return nil, fmt.Errorf("checkout local producer commit %s: %w", target.Commit, err)
		}
		isLocal = true
		if e.opts.Runtime == "docker" {
			producerHostDir = "/work/workspace/local-producer"
		} else {
			producerHostDir = dst
		}
		producerRepo = prod.Repo
	}

	buildEnv := make(map[string]string, len(e.cfg.Defaults.Env)+len(prod.BuildEnv))
	maps.Copy(buildEnv, e.cfg.Defaults.Env)
	maps.Copy(buildEnv, prod.BuildEnv)

	spec := ecosystemWorkerSpec{
		Action:          "build_producer",
		Adapter:         e.cfg.Adapter,
		Producer:        prod,
		ProducerRepo:    producerRepo,
		ProducerBranch:  target.Ref,
		ProducerTag:     target.Tag,
		ProducerCommit:  target.Commit,
		ProducerMajor:   e.opts.ProducerMajor,
		ProducerHostDir: producerHostDir,
		Local:           isLocal,
		Verify:          e.opts.Verify,
		NoRegistry:      e.opts.NoRegistry,
		RolldownRef:     e.opts.RolldownRef,
		NitroRef:        e.opts.NitroRef,
		H3Ref:           e.opts.H3Ref,
		NitroVersion:    e.opts.NitroVersion,
		ExtraOverrides:  e.opts.ExtraOverrides,
		Env:             buildEnv,
	}

	labelBase := sanitizeDockerName(prod.Repo)
	logPath := filepath.Join(e.runDir, "logs", fmt.Sprintf("producer-%s-%s.log", labelBase, shortSHA(commitSHA)))
	logFile, _ := os.Create(logPath)
	if logFile != nil {
		defer logFile.Close()
	}

	commandMode := prod.Ecosystem != "npm" || image != ""
	res, err := e.runner.run(ctx, ecosystemExecRequest{
		Label:         "producer-" + labelBase,
		Image:         image,
		AptPackages:   aptPackages,
		NodeMajor:     buildRuntime,
		CommandMode:   commandMode,
		BuildCommands: prod.BuildCommands,
		Timeout:       30 * time.Minute,
		Memory:        e.cfg.Defaults.Memory,
		ShmSize:       e.cfg.Defaults.ShmSize,
		PidsLimit:     e.cfg.Defaults.PidsLimit,
		CPUs:          e.cfg.Defaults.CPUs,
		StagedDir:     e.stagedDir,
		WorkHostDir:   workDir,
		Spec:          spec,
		LogWriter:     logFile,
	})
	if err != nil {
		return nil, fmt.Errorf("producer build execution error: %w", err)
	}
	if res.Status != "passed" {
		return nil, &producerPreparationError{res}
	}

	rec := ecosystemArtifactRecord{
		Name:       e.cfg.Name,
		Adapter:    e.cfg.Adapter,
		Repo:       target.Repo,
		CommitSHA:  commitSHA,
		Source:     res.ProducerSource,
		Release:    res.ProducerRelease,
		PRNew:      res.ProducerPRNew,
		Major:      res.ProducerMajor,
		Version:    res.ProducerVersion,
		DurationMS: time.Since(started).Milliseconds(),
	}

	var payloadSrcDir string
	if rec.Release != "" || rec.PRNew != "" {
		rec.Digest = artifactCacheKey(rec.Source, rec.Release, rec.PRNew, commitSHA)
	} else {
		hostBuiltDir := res.ProducerDir
		if e.opts.Runtime == "docker" && strings.HasPrefix(hostBuiltDir, "/work/") {
			hostBuiltDir = filepath.Join(workDir, filepath.FromSlash(strings.TrimPrefix(hostBuiltDir, "/work/")))
		}
		if hostBuiltDir == "" || !dirExists(hostBuiltDir) {
			return nil, fmt.Errorf("producer build succeeded but output dir %q not found", res.ProducerDir)
		}
		digest, err := hashDirectoryTree(hostBuiltDir)
		if err != nil {
			return nil, fmt.Errorf("hash built producer dir: %w", err)
		}
		rec.Digest = digest
		payloadSrcDir = hostBuiltDir
	}

	cached, err := writeCachedArtifact(e.cacheDir, cacheKey, rec, payloadSrcDir)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.producerCache[cacheKey] = cached
	e.mu.Unlock()
	return cached, nil
}

func (e *ecosystemEngine) executeSuiteAttempt(
	ctx context.Context,
	suite resolvedSuite,
	side string,
	producer *ecosystemArtifactRecord,
	pinnedRevs map[string]string,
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
		att.ProducerMajor = producer.Major
		att.ProducerVersion = producer.Version
	}

	logPath := filepath.Join(e.runDir, "logs", fmt.Sprintf("%s-%s.log", strings.ReplaceAll(suite.Name, "/", "__"), side))
	logFile, err := os.Create(logPath)
	if err != nil {
		att.Status = "infra_failure"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	defer logFile.Close()
	att.LogPath = logPath

	workDir, err := os.MkdirTemp("", "commitkin-eco-suite-"+sanitizeDockerName(suite.Name)+"-*")
	if err != nil {
		att.Status = "infra_failure"
		att.Error = err.Error()
		att.DurationMS = time.Since(started).Milliseconds()
		return att, cacheHits
	}
	defer os.RemoveAll(workDir)
	_ = os.Chmod(workDir, 0777)

	var artifactsHostDir string
	var prebuiltProducerDir string
	if producer != nil && producer.HostDir != "" {
		artifactsHostDir = filepath.Join(workDir, "artifacts")
		dstProd := filepath.Join(artifactsHostDir, "producer")
		if err := copyTree(producer.HostDir, dstProd, true); err != nil {
			att.Status = "infra_failure"
			att.Error = fmt.Sprintf("stage cached producer artifact: %v", err)
			att.DurationMS = time.Since(started).Milliseconds()
			return att, cacheHits
		}
		_ = os.Chmod(artifactsHostDir, 0777)
		if e.opts.Runtime == "docker" {
			prebuiltProducerDir = "/artifacts/producer"
		} else {
			prebuiltProducerDir = dstProd
		}
	}

	env := make(map[string]string, len(suite.Env)+2)
	maps.Copy(env, suite.Env)
	if e.opts.SuiteBranch != "" {
		env["SUITE_BRANCH"] = e.opts.SuiteBranch
	}

	mergedPins := make(map[string]string)
	maps.Copy(mergedPins, e.opts.PinnedRevs)
	maps.Copy(mergedPins, pinnedRevs)

	release := ""
	prNew := ""
	prodCommit := ""
	prodMajor := e.opts.ProducerMajor
	prodVersion := ""
	prodSource := ""
	if producer != nil {
		if producer.Release != "" {
			release = producer.Release
		}
		prNew = producer.PRNew
		prodCommit = producer.CommitSHA
		if producer.Major > 0 {
			prodMajor = producer.Major
		}
		prodVersion = producer.Version
		prodSource = producer.Source
	}

	spec := ecosystemWorkerSpec{
		Action:                 "run_suite",
		Adapter:                e.cfg.Adapter,
		Producer:               suite.Producer,
		Suite:                  suite.Name,
		Module:                 suite.Module,
		BuildsDir:              e.cfg.BuildsDir,
		ProducerRepo:           suite.Producer.Repo,
		ProducerBranch:         e.opts.Branch,
		ProducerTag:            e.opts.Tag,
		ProducerCommit:         prodCommit,
		ProducerMajor:          prodMajor,
		ProducerVersion:        prodVersion,
		PrebuiltProducerDir:    prebuiltProducerDir,
		PrebuiltProducerSource: prodSource,
		Release:                release,
		PRNew:                  prNew,
		Verify:                 e.opts.Verify,
		NoRegistry:             e.opts.NoRegistry,
		RolldownRef:            e.opts.RolldownRef,
		NitroRef:               e.opts.NitroRef,
		H3Ref:                  e.opts.H3Ref,
		NitroVersion:           e.opts.NitroVersion,
		ExtraOverrides:         e.opts.ExtraOverrides,
		PinnedRevisions:        mergedPins,
		Env:                    env,
	}

	prodDigest := ""
	if producer != nil {
		prodDigest = producer.Digest
	}
	res, err := e.runner.run(ctx, ecosystemExecRequest{
		Label:          suite.Name + "-" + side,
		Image:          suite.Image,
		AptPackages:    suite.AptPackages,
		NodeMajor:      suite.Runtime,
		CommandMode:    suite.Command != "",
		Command:        suite.Command,
		VerifyCommand:  suite.VerifyCommand,
		ProducerDigest: prodDigest,
		SourceRepo:     e.sourceRepo,
		SourceSHA:      e.sourceSHA,
		DownstreamRepo: suite.Repo,
		Timeout:        time.Duration(suite.TimeoutMinutes) * time.Minute,
		Memory:         suite.Memory,
		ShmSize:        suite.ShmSize,
		PidsLimit:      suite.PidsLimit,
		CPUs:           suite.CPUs,
		StagedDir:      e.stagedDir,
		WorkHostDir:    workDir,
		ArtifactsDir:   artifactsHostDir,
		LogWriter:      logFile,
		Spec:           spec,
	})

	att.Status = res.Status
	att.Skipped = res.Skipped
	att.SkipReason = res.SkipReason
	att.FailedPhase = res.FailedPhase
	att.Error = res.Error
	att.PackageManager = res.PackageManager
	att.PackageManagerVersion = res.PackageManagerVersion
	att.NodeVersion = res.NodeVersion
	if res.ProducerMajor > 0 {
		att.ProducerMajor = res.ProducerMajor
	}
	if res.ProducerVersion != "" {
		att.ProducerVersion = res.ProducerVersion
	}
	if res.ProducerSource != "" {
		att.ProducerSource = res.ProducerSource
	}
	att.DownstreamRepo = res.DownstreamRepo
	att.ResolvedRevisions = res.ResolvedRevisions
	att.OverridesApplied = res.OverridesApplied
	att.CompanionsBuilt = res.CompanionsBuilt
	att.CommandsExecuted = res.CommandsExecuted
	att.Phases = res.Phases
	att.Verification = res.Verification
	att.LockfileVerified = res.Verification.LockfileVerified
	att.TimedOut = res.TimedOut
	att.DurationMS = time.Since(started).Milliseconds()
	if err != nil && att.Error == "" {
		att.Error = err.Error()
	}

	// Missing verification evidence can never be classified as passed (skipped suites don't run).
	if att.Status == "passed" && !verifiedAttempt(att) {
		att.Status = "dependency_resolution_failure"
		att.FailedPhase = "verify_overrides"
		att.Error = "candidate dependency substitution was not verified"
	}

	return att, cacheHits
}

func primaryRevision(att ecosystemAttemptSummary) string {
	if att.DownstreamRepo != "" && att.ResolvedRevisions != nil {
		if sha := att.ResolvedRevisions[strings.ToLower(att.DownstreamRepo)]; sha != "" {
			return sha
		}
	}
	for _, sha := range att.ResolvedRevisions {
		if sha != "" {
			return sha
		}
	}
	return ""
}

type producerPreparationError struct{ ecosystemWorkerResult }

func (p *producerPreparationError) Error() string {
	return fmt.Sprintf("producer preparation failed (%s): %s", p.FailedPhase, p.ecosystemWorkerResult.Error)
}

func (p *producerPreparationError) verdict() string {
	switch p.Status {
	case "timeout", "dependency_resolution_failure":
		return p.Status
	case "build_failure":
		return "build_failure"
	}
	if p.FailedPhase == "producer_build" {
		for _, phase := range p.Phases {
			if phase.ExitCode != 0 && phase.Phase == "producer_build" {
				return "build_failure"
			}
		}
	}
	return "infra_failure"
}

func (e *ecosystemEngine) runSuite(ctx context.Context, suite resolvedSuite, baseTarget, candTarget producerTarget, mode string) ecosystemSuiteResult {
	started := time.Now()
	sr := ecosystemSuiteResult{
		Suite:                 suite.Name,
		Module:                suite.Module,
		Runtime:               suite.Runtime,
		ExpectedFailureReason: suite.ExpectedFailureReason,
	}

	if suite.Producer.Repo != "" && suite.Producer.Repo != e.cfg.Producer.Repo {
		var rerr error
		candTarget, rerr = e.resolveProducerTarget(ctx, "candidate", suite.Producer)
		if rerr != nil {
			sr.Verdict = "infra_failure"
			sr.Error = fmt.Sprintf("resolve candidate producer %s: %v", suite.Producer.Repo, rerr)
			sr.DurationMS = time.Since(started).Milliseconds()
			return sr
		}
		if mode == "differential" {
			baseTarget, rerr = e.resolveProducerTarget(ctx, "base", suite.Producer)
			if rerr != nil {
				sr.Verdict = "infra_failure"
				sr.Error = fmt.Sprintf("resolve base producer %s: %v", suite.Producer.Repo, rerr)
				sr.DurationMS = time.Since(started).Milliseconds()
				return sr
			}
		}
	}

	candProducer, err := e.prepareProducerArtifact(ctx, candTarget, suite.Producer, suite.Image, suite.AptPackages, suite.Runtime)
	if err != nil {
		sr.Verdict = "infra_failure"
		var failure *producerPreparationError
		if errors.As(err, &failure) {
			sr.Verdict = failure.verdict()
			sr.Attempts = []ecosystemAttemptSummary{{Side: "candidate", ProducerSHA: candTarget.Commit, Status: sr.Verdict, FailedPhase: failure.FailedPhase, Error: failure.Error(), Phases: failure.Phases}}
		}
		sr.Error = err.Error()
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	if mode == "single" {
		att, hits := e.executeSuiteAttempt(ctx, suite, "candidate", candProducer, nil)
		sr.Attempts = append(sr.Attempts, att)
		sr.CacheHits += hits
		sr.Repo = att.DownstreamRepo
		sr.Revision = primaryRevision(att)
		sr.ResolvedRevisions = att.ResolvedRevisions
		sr.Skipped = att.Skipped
		sr.SkipReason = att.SkipReason
		sr.ArtifactVerified = verifiedAttempt(att)
		sr.Verdict = classifySingleStatus(att)
		sr.Error = att.Error
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	// Differential mode: base vs candidate on the exact same pinned downstream & companion revisions.
	baseProducer, err := e.prepareProducerArtifact(ctx, baseTarget, suite.Producer, suite.Image, suite.AptPackages, suite.Runtime)
	if err != nil {
		sr.Verdict = "infra_failure"
		sr.Error = fmt.Sprintf("prepare base producer: %v", err)
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	baseAtt, hits := e.executeSuiteAttempt(ctx, suite, "base", baseProducer, nil)
	sr.Attempts = append(sr.Attempts, baseAtt)
	sr.CacheHits += hits
	sr.Repo = baseAtt.DownstreamRepo
	sr.Revision = primaryRevision(baseAtt)
	sr.ResolvedRevisions = baseAtt.ResolvedRevisions

	if baseAtt.Status == "skipped" {
		sr.Verdict = "skipped"
		sr.Skipped = true
		sr.SkipReason = baseAtt.SkipReason
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	// Pin exact revisions observed during base run so candidate cannot drift.
	pinnedFromBase := maps.Clone(baseAtt.ResolvedRevisions)
	candAtt, hits := e.executeSuiteAttempt(ctx, suite, "candidate", candProducer, pinnedFromBase)
	sr.Attempts = append(sr.Attempts, candAtt)
	sr.CacheHits += hits
	if sr.Repo == "" {
		sr.Repo = candAtt.DownstreamRepo
	}
	if sr.Revision == "" {
		sr.Revision = primaryRevision(candAtt)
	}
	sr.ArtifactVerified = verifiedAttempt(baseAtt) && verifiedAttempt(candAtt)

	if candAtt.Status == "skipped" {
		sr.Verdict = "skipped"
		sr.Skipped = true
		sr.SkipReason = candAtt.SkipReason
		sr.DurationMS = time.Since(started).Milliseconds()
		return sr
	}

	if baseAtt.Status == "passed" && (candAtt.Status == "test_failure" || candAtt.Status == "build_failure") && e.opts.ConfirmRetry {
		repeatAtt, hits := e.executeSuiteAttempt(ctx, suite, "repeat", candProducer, pinnedFromBase)
		sr.Attempts = append(sr.Attempts, repeatAtt)
		sr.CacheHits += hits
		if repeatAtt.Status == "passed" && comparableAttempt(candAtt, repeatAtt) {
			sr.Verdict = "flaky"
			sr.Error = "candidate failed once then passed on repeat"
			sr.DurationMS = time.Since(started).Milliseconds()
			return sr
		}
		rollbackAtt, hits := e.executeSuiteAttempt(ctx, suite, "rollback", baseProducer, pinnedFromBase)
		sr.Attempts = append(sr.Attempts, rollbackAtt)
		sr.CacheHits += hits
	}

	sr.Verdict, sr.Error = classifyDifferential(baseAtt, candAtt, sr.Attempts[2:]...)
	sr.DurationMS = time.Since(started).Milliseconds()
	return sr
}

func classifySingleStatus(att ecosystemAttemptSummary) string {
	switch att.Status {
	case "passed":
		return "passed"
	case "skipped":
		return "skipped"
	case "timeout":
		return "timeout"
	case "dependency_resolution_failure":
		return "dependency_resolution_failure"
	case "build_failure", "test_failure", "infra_failure":
		return att.Status
	default:
		return "inconclusive"
	}
}

func verifiedAttempt(a ecosystemAttemptSummary) bool {
	return a.Verification.Checked && a.Verification.Verified && a.ProducerDigest != "" &&
		len(a.ResolvedRevisions) > 0 && !a.TimedOut
}

func comparableAttempt(original, repeat ecosystemAttemptSummary) bool {
	return verifiedAttempt(original) && verifiedAttempt(repeat) && original.ProducerSHA == repeat.ProducerSHA &&
		original.ProducerDigest == repeat.ProducerDigest && original.DownstreamRepo == repeat.DownstreamRepo &&
		maps.Equal(original.ResolvedRevisions, repeat.ResolvedRevisions)
}

func normalizeFailureOutput(raw, workdir string) string {
	s := raw
	if workdir != "" {
		s = strings.ReplaceAll(s, workdir, "<workdir>")
	}
	s = ansiEscapeRe.ReplaceAllString(s, "")
	s = clockTimeRe.ReplaceAllString(s, "<time>")
	s = durationNumRe.ReplaceAllString(s, "<dur>")
	s = percentNumRe.ReplaceAllString(s, "<pct>")

	lines := strings.Split(s, "\n")
	var sigLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "Duration ") || strings.HasPrefix(trimmed, "Start at ") {
			continue
		}
		if failLineRe.MatchString(trimmed) {
			sigLines = append(sigLines, trimmed)
		}
	}
	if len(sigLines) > 0 {
		slices.Sort(sigLines)
		sigLines = slices.Compact(sigLines)
		return strings.Join(sigLines, "\n")
	}
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func failureSignature(a ecosystemAttemptSummary) string {
	for _, phase := range slices.Backward(a.Phases) {
		if phase.ExitCode != 0 && phase.Phase == a.FailedPhase && strings.TrimSpace(phase.OutputTail) != "" {
			norm := normalizeFailureOutput(phase.OutputTail, phase.Workdir)
			return artifactCacheKey(a.Status, a.FailedPhase, phase.Command, fmt.Sprint(phase.ExitCode), norm)
		}
	}
	return ""
}

func classifyDifferential(base, cand ecosystemAttemptSummary, confirmation ...ecosystemAttemptSummary) (string, string) {
	for _, att := range []ecosystemAttemptSummary{cand, base} {
		switch att.Status {
		case "skipped":
			return "skipped", att.SkipReason
		case "timeout":
			return "timeout", att.Error
		case "dependency_resolution_failure":
			return "dependency_resolution_failure", att.Error
		case "infra_failure":
			return "infra_failure", att.Error
		}
	}

	if !verifiedAttempt(base) || !verifiedAttempt(cand) || !maps.Equal(base.ResolvedRevisions, cand.ResolvedRevisions) || base.DownstreamRepo != cand.DownstreamRepo {
		return "inconclusive", "missing substitution evidence or different downstream revisions"
	}
	basePassed := base.Status == "passed"
	candPassed := cand.Status == "passed"

	switch {
	case basePassed && candPassed:
		return "passed", ""
	case basePassed && (cand.Status == "test_failure" || cand.Status == "build_failure"):
		if len(confirmation) != 2 || !comparableAttempt(cand, confirmation[0]) || !comparableAttempt(base, confirmation[1]) ||
			confirmation[0].Status != cand.Status || failureSignature(cand) == "" || failureSignature(cand) != failureSignature(confirmation[0]) ||
			confirmation[1].Status != "passed" {
			return "inconclusive", "repeat and rollback did not confirm the same failure"
		}
		if cand.Status == "build_failure" {
			return "build_regression", cand.Error
		}
		return "confirmed_regression", cand.Error
	case !basePassed && candPassed:
		return "fixed_downstream_failure", ""
	case !basePassed && !candPassed:
		return "existing_downstream_failure", cand.Error
	default:
		return "inconclusive", cand.Error
	}
}

func (e *ecosystemEngine) runIdentity(mode string, base, cand producerTarget) (string, error) {
	staged, err := hashDirectoryTree(e.stagedDir)
	if err != nil {
		return "", err
	}
	local := ""
	if cand.LocalDir != "" {
		local, err = hashDirectoryTree(cand.LocalDir)
		if err != nil {
			return "", err
		}
	}
	opts := e.opts
	opts.ResumeRunID, opts.FailedOnly, opts.Jobs, opts.Verbose, opts.JSON, opts.Human, opts.CacheDir = "", false, 0, false, false, false, ""
	opts.Mode = mode
	opts.Suites = slices.Sorted(slices.Values(opts.Suites))
	data, err := json.Marshal([]any{e.cfg, e.configHash, staged, local, base, cand, opts})
	if err != nil {
		return "", err
	}
	return sha256Hex(data), nil
}

func (e *ecosystemEngine) executeRun(ctx context.Context) (ecosystemRunReport, error) {
	started := time.Now().UTC()

	if err := e.resolveSource(ctx); err != nil {
		return ecosystemRunReport{}, err
	}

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
		e.opts.ConfirmRetry = true
	}

	candTarget, err := e.resolveProducerTarget(ctx, "candidate", e.cfg.Producer)
	if err != nil {
		return ecosystemRunReport{}, err
	}
	var baseTarget producerTarget
	if mode == "differential" {
		baseTarget, err = e.resolveProducerTarget(ctx, "base", e.cfg.Producer)
		if err != nil {
			return ecosystemRunReport{}, err
		}
	}

	identity, err := e.runIdentity(mode, baseTarget, candTarget)
	if err != nil {
		return ecosystemRunReport{}, err
	}
	priorResults := map[string]ecosystemSuiteResult{}
	if e.opts.ResumeRunID != "" || e.opts.FailedOnly {
		prev, err := readEcosystemRunReport(filepath.Dir(e.runDir), e.opts.ResumeRunID)
		if err != nil {
			return ecosystemRunReport{}, err
		}
		if (e.opts.ResumeRunID != "" && prev.RunID != e.opts.ResumeRunID) || prev.Identity != identity || prev.ConfigSHA256 != e.configHash || prev.Adapter != e.cfg.Adapter ||
			prev.EcosystemName != e.cfg.Name || prev.Mode != mode || prev.BaseSHA != baseTarget.Commit ||
			(candTarget.LocalDir == "" && prev.CandidateSHA != candTarget.Commit) {
			return ecosystemRunReport{}, errors.New("previous run does not match this producer, configuration, or suite snapshot")
		}
		for _, sr := range prev.Suites {
			priorResults[sr.Suite] = sr
		}
	}

	requested := e.opts.Suites
	if e.opts.All {
		requested = nil
	}
	selectedNames, err := e.cfg.selectSuites(requested, e.opts.BulkOnly)
	if err != nil {
		return ecosystemRunReport{}, err
	}

	var toRun []resolvedSuite
	var carried []ecosystemSuiteResult
	for _, name := range selectedNames {
		if prev, ok := priorResults[name]; ok {
			if prev.Module != e.cfg.suiteModulePath(name) {
				return ecosystemRunReport{}, fmt.Errorf("suite %s module changed", name)
			}
			if (prev.Verdict == "passed" && prev.ArtifactVerified) || prev.Verdict == "skipped" {
				carried = append(carried, prev)
				continue
			}
		}
		rs, err := e.cfg.resolveSuite(name)
		if err != nil {
			return ecosystemRunReport{}, err
		}
		toRun = append(toRun, rs)
	}

	report := ecosystemRunReport{
		Version:       1,
		Identity:      identity,
		Suites:        carried,
		Verdict:       "incomplete",
		Command:       "ecosystem run",
		RunID:         filepath.Base(e.runDir),
		EcosystemName: e.cfg.Name,
		Adapter:       e.cfg.Adapter,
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

	if err := saveEcosystemRunReport(e.runDir, report); err != nil {
		return report, err
	}
	if len(toRun) > 0 {
		allSameProducer := true
		for _, s := range toRun {
			if s.Producer.Repo != e.cfg.Producer.Repo || s.Image != toRun[0].Image || s.Runtime != toRun[0].Runtime {
				allSameProducer = false
				break
			}
		}
		if allSameProducer {
			if prodRec, err := e.prepareProducerArtifact(ctx, candTarget, toRun[0].Producer, toRun[0].Image, toRun[0].AptPackages, toRun[0].Runtime); err == nil {
				report.ProducerBuild = prodRec
				report.ProducerMajor = prodRec.Major
				if report.CandidateSHA == "" {
					report.CandidateSHA = prodRec.CommitSHA
				}
			}
		}
	}

	jobs := min(max(e.opts.Jobs, 1), max(len(toRun), 1))
	workCh := make(chan resolvedSuite, len(toRun))
	results := make(chan ecosystemSuiteResult, len(toRun))
	for _, suite := range toRun {
		workCh <- suite
	}
	close(workCh)
	for range jobs {
		go func() {
			for suite := range workCh {
				if ctx.Err() != nil {
					results <- ecosystemSuiteResult{Suite: suite.Name, Module: suite.Module, Runtime: suite.Runtime, Verdict: "infra_failure", Error: ctx.Err().Error()}
				} else {
					results <- e.runSuite(ctx, suite, baseTarget, candTarget, mode)
				}
			}
		}()
	}
	var checkpointErr error
	for range toRun {
		report.Suites = append(report.Suites, <-results)
		if err := saveEcosystemRunReport(e.runDir, report); err != nil {
			checkpointErr = err
		}
	}
	if checkpointErr != nil {
		return report, fmt.Errorf("checkpoint ecosystem run: %w", checkpointErr)
	}
	allSuites := report.Suites
	slices.SortFunc(allSuites, func(a, b ecosystemSuiteResult) int {
		return strings.Compare(a.Suite, b.Suite)
	})
	report.Suites = allSuites
	report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	report.DurationMS = time.Since(started).Milliseconds()
	report.summarize()

	return report, saveEcosystemRunReport(e.runDir, report)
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
		case "skipped":
			s.Skipped++
		case "test_failure", "build_failure":
			s.Failed++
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
	case s.Failed > 0:
		r.Verdict = "failed"
	case s.Total == s.Skipped:
		r.Verdict = "skipped"
	default:
		r.Verdict = "passed"
	}
}

func (r ecosystemRunReport) exitCode() int {
	if r.Error != "" {
		return 2
	}
	switch r.Verdict {
	case "passed", "skipped":
		return 0
	case "regression", "failed":
		return 1
	default:
		return 2
	}
}

func writeEcosystemCheckpoint(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func saveEcosystemRunReport(runDir string, report ecosystemRunReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := writeEcosystemCheckpoint(filepath.Join(runDir, "run.json"), append(data, '\n')); err != nil {
		return err
	}
	runsRoot := filepath.Dir(runDir)
	return writeEcosystemCheckpoint(filepath.Join(runsRoot, "latest"), []byte(report.RunID+"\n"))
}

func loadEcosystemRunReport(runID string) (ecosystemRunReport, error) {
	runsRoot, err := defaultEcosystemRunsDir()
	if err != nil {
		return ecosystemRunReport{}, err
	}
	return readEcosystemRunReport(runsRoot, runID)
}

func readEcosystemRunReport(runsRoot, runID string) (ecosystemRunReport, error) {
	if strings.TrimSpace(runID) == "" {
		latest, err := os.ReadFile(filepath.Join(runsRoot, "latest"))
		if err != nil {
			return ecosystemRunReport{}, errors.New("no previous ecosystem run found")
		}
		runID = strings.TrimSpace(string(latest))
	}
	if !filepath.IsLocal(runID) || runID == "." || filepath.Base(runID) != runID {
		return ecosystemRunReport{}, errors.New("invalid run ID")
	}
	data, err := os.ReadFile(filepath.Join(runsRoot, runID, "run.json"))
	if err != nil {
		return ecosystemRunReport{}, fmt.Errorf("load ecosystem run %q: %w", runID, err)
	}
	var report ecosystemRunReport
	if err := json.Unmarshal(data, &report); err != nil {
		return ecosystemRunReport{}, err
	}
	return report, nil
}
