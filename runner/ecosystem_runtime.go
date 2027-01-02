package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed assets/ecosystem/Dockerfile.ubuntu24
var ecosystemDockerfileUbuntu24 []byte

//go:embed assets/ecosystem/command_worker.sh
var ecosystemCommandWorkerSh []byte

//go:embed assets/ecosystem/compat/*
var ecosystemCompatFS embed.FS

type ecosystemWorkerSpec struct {
	Module                 string                  `json:"module,omitempty"`
	BuildsDir              string                  `json:"builds_dir,omitempty"`
	Action                 string                  `json:"action"` // "plan_suite", "build_producer", "run_suite"
	Adapter                string                  `json:"adapter,omitempty"`
	Producer               ecosystemProducerConfig `json:"producer"`
	Suite                  string                  `json:"suite,omitempty"`
	StagedDir              string                  `json:"staged_dir"`
	Workspace              string                  `json:"workspace"`
	ProducerRepo           string                  `json:"producer_repo,omitempty"`
	ProducerBranch         string                  `json:"producer_branch,omitempty"`
	ProducerTag            string                  `json:"producer_tag,omitempty"`
	ProducerCommit         string                  `json:"producer_commit,omitempty"`
	ProducerMajor          int                     `json:"producer_major,omitempty"`
	ProducerVersion        string                  `json:"producer_version,omitempty"`
	ProducerHostDir        string                  `json:"producer_host_dir,omitempty"`
	PrebuiltProducerDir    string                  `json:"prebuilt_producer_dir,omitempty"`
	PrebuiltProducerSource string                  `json:"prebuilt_producer_source,omitempty"`
	Release                string                  `json:"release,omitempty"`
	PRNew                  string                  `json:"pr_new,omitempty"`
	Local                  bool                    `json:"local,omitempty"`
	Verify                 bool                    `json:"verify,omitempty"`
	NoRegistry             bool                    `json:"no_registry,omitempty"`
	RolldownRef            string                  `json:"rolldown_ref,omitempty"`
	NitroRef               string                  `json:"nitro_ref,omitempty"`
	H3Ref                  string                  `json:"h3_ref,omitempty"`
	NitroVersion           string                  `json:"nitro_version,omitempty"`
	ExtraOverrides         map[string]string       `json:"extra_overrides,omitempty"`
	PinnedRevisions        map[string]string       `json:"pinned_revisions,omitempty"`
	Env                    map[string]string       `json:"env,omitempty"`
}

type ecosystemPhaseResult struct {
	Phase      string `json:"phase"`
	Command    string `json:"command"`
	Workdir    string `json:"workdir,omitempty"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
	OutputTail string `json:"output_tail,omitempty"`
}

type ecosystemPackageCopyProof struct {
	Path       string   `json:"path"`
	Version    string   `json:"version,omitempty"`
	Matched    bool     `json:"matched"`
	Via        string   `json:"via,omitempty"`
	Mismatches []string `json:"mismatches,omitempty"`
}

type ecosystemPackageVerification struct {
	ExpectedMode    string                      `json:"expected_mode"`
	ExpectedVersion string                      `json:"expected_version,omitempty"`
	ExpectedDir     string                      `json:"expected_dir,omitempty"`
	ExpectedURL     string                      `json:"expected_url,omitempty"`
	ExpectedDigests map[string]string           `json:"expected_digests,omitempty"`
	ResolvedCopies  []ecosystemPackageCopyProof `json:"resolved_copies,omitempty"`
	Verified        bool                        `json:"verified"`
}

type ecosystemVerificationResult struct {
	Checked          bool                                    `json:"checked"`
	Verified         bool                                    `json:"verified"`
	LockfileVerified bool                                    `json:"lockfile_verified"`
	Packages         map[string]ecosystemPackageVerification `json:"packages,omitempty"`
	Errors           []string                                `json:"errors,omitempty"`
}

type ecosystemWorkerResult struct {
	Action                string                      `json:"action"`
	Adapter               string                      `json:"adapter"`
	Suite                 string                      `json:"suite,omitempty"`
	Status                string                      `json:"status"`
	Skipped               bool                        `json:"skipped,omitempty"`
	SkipReason            string                      `json:"skip_reason,omitempty"`
	FailedPhase           string                      `json:"failed_phase,omitempty"`
	Error                 string                      `json:"error,omitempty"`
	PackageManager        string                      `json:"package_manager,omitempty"`
	PackageManagerVersion string                      `json:"package_manager_version,omitempty"`
	NodeVersion           string                      `json:"node_version,omitempty"`
	ProducerMajor         int                         `json:"producer_major,omitempty"`
	ProducerVersion       string                      `json:"producer_version,omitempty"`
	ProducerSource        string                      `json:"producer_source,omitempty"`
	ProducerDir           string                      `json:"producer_dir,omitempty"`
	ProducerRelease       string                      `json:"producer_release,omitempty"`
	ProducerPRNew         string                      `json:"producer_pr_new,omitempty"`
	DownstreamRepo        string                      `json:"downstream_repo,omitempty"`
	ResolvedRevisions     map[string]string           `json:"resolved_revisions,omitempty"`
	OverridesApplied      map[string]string           `json:"overrides_applied,omitempty"`
	CompanionsBuilt       []string                    `json:"companions_built,omitempty"`
	CommandsExecuted      []string                    `json:"commands_executed,omitempty"`
	Phases                []ecosystemPhaseResult      `json:"phases,omitempty"`
	Verification          ecosystemVerificationResult `json:"verification"`
	ExpectedFailureReason string                      `json:"expected_failure_reason,omitempty"`
	DisableWorkflow       any                         `json:"disable_workflow,omitempty"`
	TimedOut              bool                        `json:"timed_out,omitempty"`
	DurationMS            int64                       `json:"duration_ms"`
}

type ecosystemRuntimeRunner struct {
	mode      string // "docker" or "host"
	cacheDir  string
	verbose   bool
	mu        sync.Mutex
	builtImgs map[string]string
}

func newEcosystemRuntimeRunner(mode, cacheDir string, verbose bool) *ecosystemRuntimeRunner {
	if mode == "" {
		mode = "docker"
	}
	return &ecosystemRuntimeRunner{
		mode:      mode,
		cacheDir:  cacheDir,
		verbose:   verbose,
		builtImgs: map[string]string{},
	}
}

func ecosystemImageTag(nodeMajor string) string {
	major := strings.Split(strings.TrimSpace(nodeMajor), ".")[0]
	if major == "" {
		major = "26"
	}
	sum := sha256.Sum256(ecosystemDockerfileUbuntu24)
	return fmt.Sprintf("commitkin-ecosystem-u24-node%s:%s", major, hex.EncodeToString(sum[:])[:12])
}

func (r *ecosystemRuntimeRunner) ensureDockerImage(ctx context.Context, nodeMajor string) (string, error) {
	major := strings.Split(strings.TrimSpace(nodeMajor), ".")[0]
	if major == "" {
		major = "26"
	}
	tag := ecosystemImageTag(major)

	r.mu.Lock()
	if cached, ok := r.builtImgs[tag]; ok {
		r.mu.Unlock()
		return cached, nil
	}
	r.mu.Unlock()

	if err := exec.CommandContext(ctx, "docker", "image", "inspect", tag).Run(); err == nil {
		r.mu.Lock()
		r.builtImgs[tag] = tag
		r.mu.Unlock()
		return tag, nil
	}

	buildDir, err := os.MkdirTemp("", "commitkin-eco-img-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(buildDir)

	dfPath := filepath.Join(buildDir, "Dockerfile")
	if err := os.WriteFile(dfPath, ecosystemDockerfileUbuntu24, 0644); err != nil {
		return "", err
	}

	if r.verbose {
		fmt.Fprintf(os.Stderr, "[commitkin] building isolated runtime image %s (Ubuntu 24.04, Node %s)...\n", tag, major)
	}
	cmd := exec.CommandContext(ctx, "docker", "build",
		"--build-arg", "NODE_MAJOR="+major,
		"-t", tag,
		"-f", dfPath,
		buildDir,
	)
	var out bytes.Buffer
	if r.verbose {
		cmd.Stdout = io.MultiWriter(&out, os.Stderr)
		cmd.Stderr = io.MultiWriter(&out, os.Stderr)
	} else {
		cmd.Stdout = &out
		cmd.Stderr = &out
	}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("build ecosystem Docker image %s: %w\n%s", tag, err, tailString(out.String(), 4096))
	}

	r.mu.Lock()
	r.builtImgs[tag] = tag
	r.mu.Unlock()
	return tag, nil
}

type ecosystemExecRequest struct {
	Label          string
	Image          string
	AptPackages    []string
	NodeMajor      string
	CommandMode    bool
	Command        string
	VerifyCommand  string
	BuildCommands  []string
	ProducerDigest string
	SourceRepo     string
	SourceSHA      string
	DownstreamRepo string
	Timeout        time.Duration
	Memory         string
	ShmSize        string
	PidsLimit      int
	CPUs           float64
	StagedDir      string // suite source directory (mounted :ro at /staged)
	WorkHostDir    string // ephemeral workspace directory (mounted :rw at /work)
	ArtifactsDir   string // optional prebuilt producer artifact dir (mounted :rw at /artifacts)
	Spec           ecosystemWorkerSpec
	LogWriter      io.Writer
}

func (r *ecosystemRuntimeRunner) ensureCustomDockerImage(ctx context.Context, imageRef string, aptPackages []string) (string, error) {
	cacheKey := imageRef + "|" + strings.Join(aptPackages, ",")
	r.mu.Lock()
	if cached, ok := r.builtImgs[cacheKey]; ok {
		r.mu.Unlock()
		return cached, nil
	}
	r.mu.Unlock()

	baseID, err := resolveImage(ctx, imageRef)
	if err != nil {
		return "", err
	}
	resolved := baseID
	if len(aptPackages) > 0 {
		var rt runtime
		id, _, err := rt.buildDownstreamAptImage(ctx, baseID, aptPackages, false)
		if err != nil {
			return "", err
		}
		resolved = id
	}
	r.mu.Lock()
	r.builtImgs[cacheKey] = resolved
	r.mu.Unlock()
	return resolved, nil
}

func (r *ecosystemRuntimeRunner) ensureSharedCacheDirs() (map[string]string, error) {
	dirs := map[string]string{
		"pnpm":       filepath.Join(r.cacheDir, "pm", "pnpm"),
		"yarn":       filepath.Join(r.cacheDir, "pm", "yarn"),
		"npm":        filepath.Join(r.cacheDir, "pm", "npm"),
		"corepack":   filepath.Join(r.cacheDir, "pm", "corepack"),
		"bundle":     filepath.Join(r.cacheDir, "pm", "bundle"),
		"playwright": filepath.Join(r.cacheDir, "browsers", "playwright"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, err
		}
		if r.mode == "docker" {
			if err := os.Chmod(d, 0777); err != nil {
				return nil, err
			}
		}
	}
	return dirs, nil
}

func (r *ecosystemRuntimeRunner) hostDependencies(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	packages := []string{"yaml@^2.7.0", "execa@^9.5.2", "@antfu/ni@^24.3.0", "verdaccio@^6.0.5", "pacote@^19.0.0"}
	dir := filepath.Join(r.cacheDir, "compat-"+artifactCacheKey(packages...))
	deps := filepath.Join(dir, "node_modules")
	if fileExists(filepath.Join(dir, "ready")) && dirExists(deps) {
		return deps, nil
	}
	tmp, err := os.MkdirTemp(r.cacheDir, ".compat-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	args := append([]string{"install", "--prefix", tmp, "--omit=dev", "--no-audit", "--no-fund", "--ignore-scripts"}, packages...)
	cmd := exec.CommandContext(ctx, "npm", args...)
	cmd.Dir = tmp
	cmd.Env = filteredHostEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("install host worker dependencies: %w: %s", err, tailString(string(out), 1000))
	}
	if err := os.WriteFile(filepath.Join(tmp, "ready"), nil, 0644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil && !fileExists(filepath.Join(dir, "ready")) {
		return "", err
	}
	return deps, nil
}

func extractCompatLayer(dstDir string) error {
	return fs.WalkDir(ecosystemCompatFS, "assets/ecosystem/compat", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, "assets/ecosystem/compat")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return os.MkdirAll(dstDir, 0755)
		}
		target := filepath.Join(dstDir, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		data, err := ecosystemCompatFS.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}

func (r *ecosystemRuntimeRunner) run(ctx context.Context, req ecosystemExecRequest) (ecosystemWorkerResult, error) {
	started := time.Now()
	if req.Timeout <= 0 {
		req.Timeout = 30 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	cacheDirs, err := r.ensureSharedCacheDirs()
	if err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}

	ioDir, err := os.MkdirTemp("", "commitkin-eco-io-*")
	if err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	defer os.RemoveAll(ioDir)
	_ = os.Chmod(ioDir, 0755)

	compatDir := filepath.Join(ioDir, "compat")
	inDir := filepath.Join(ioDir, "in")
	outDir := filepath.Join(ioDir, "out")
	if err := os.MkdirAll(compatDir, 0755); err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	if err := os.MkdirAll(inDir, 0755); err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	if err := os.MkdirAll(outDir, 0777); err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	_ = os.Chmod(outDir, 0777)

	spec := req.Spec
	if r.mode == "docker" {
		spec.StagedDir = "/staged"
		spec.Workspace = "/work/workspace"
	} else {
		spec.StagedDir = req.StagedDir
		spec.Workspace = filepath.Join(req.WorkHostDir, "workspace")
	}

	if req.CommandMode {
		if err := os.WriteFile(filepath.Join(compatDir, "command_worker.sh"), ecosystemCommandWorkerSh, 0755); err != nil {
			return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
		}
		if len(req.BuildCommands) > 0 {
			buildBody := strings.Join(req.BuildCommands, "\n") + "\n"
			if err := os.WriteFile(filepath.Join(inDir, "build.sh"), []byte(buildBody), 0644); err != nil {
				return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
			}
		}
		if strings.TrimSpace(req.Command) != "" {
			if err := os.WriteFile(filepath.Join(inDir, "suite.sh"), []byte(req.Command+"\n"), 0644); err != nil {
				return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
			}
		}
		if strings.TrimSpace(req.VerifyCommand) != "" {
			if err := os.WriteFile(filepath.Join(inDir, "verify.sh"), []byte(req.VerifyCommand+"\n"), 0644); err != nil {
				return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
			}
		}
	} else {
		if err := extractCompatLayer(compatDir); err != nil {
			return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
		}
	}

	specHostPath := filepath.Join(inDir, "spec.json")
	specBytes, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	if err := os.WriteFile(specHostPath, specBytes, 0644); err != nil {
		return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
	}
	resultHostPath := filepath.Join(outDir, "result.json")

	var cmd *exec.Cmd
	var containerName string
	if r.mode == "host" {
		if req.CommandMode {
			cmd = exec.CommandContext(runCtx, "sh", filepath.Join(compatDir, "command_worker.sh"))
			envList := append(filteredHostEnv(),
				"COMMITKIN_ACTION="+spec.Action,
				"COMMITKIN_SUITE="+spec.Suite,
				"COMMITKIN_WORK_ROOT="+req.WorkHostDir,
				"COMMITKIN_STAGED_DIR="+req.StagedDir,
				"COMMITKIN_ARTIFACTS_DIR="+req.ArtifactsDir,
				"COMMITKIN_IN_DIR="+inDir,
				"COMMITKIN_OUT_DIR="+outDir,
				"COMMITKIN_PRODUCER_REPO="+spec.ProducerRepo,
				"COMMITKIN_PRODUCER_REF="+spec.ProducerBranch,
				"COMMITKIN_PRODUCER_COMMIT="+spec.ProducerCommit,
				"COMMITKIN_PRODUCER_SHA="+spec.ProducerCommit,
				"COMMITKIN_PRODUCER_DIGEST="+req.ProducerDigest,
				"COMMITKIN_PRODUCER_HOST_DIR="+spec.ProducerHostDir,
				"BUNDLE_PATH="+cacheDirs["bundle"],
				"BUNDLE_APP_CONFIG="+filepath.Join(req.WorkHostDir, ".bundle-config"),
				"BUNDLE_USER_HOME="+filepath.Join(req.WorkHostDir, ".bundle-home"),
				"GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=safe.directory",
				"GIT_CONFIG_VALUE_0=*",
			)
			for k, v := range spec.Env {
				envList = append(envList, k+"="+v)
			}
			cmd.Env = envList
		} else {
			deps, err := r.hostDependencies(runCtx)
			if err != nil {
				return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error()}, err
			}
			loaderPath := filepath.Join(compatDir, "loader.mjs")
			runtimePath := filepath.Join(compatDir, "runtime.ts")
			cmd = exec.CommandContext(runCtx, "node",
				"--experimental-strip-types",
				"--disable-warning=ExperimentalWarning",
				"--import", loaderPath,
				runtimePath,
				specHostPath,
				resultHostPath,
			)
			cmd.Env = append(filteredHostEnv(), "COMMITKIN_COMPAT_DEPS="+deps,
				"COMMITKIN_COMPAT_DIR="+compatDir,
				"COMMITKIN_STAGED_DIR="+req.StagedDir,
				"PNPM_STORE_DIR="+cacheDirs["pnpm"],
				"YARN_CACHE_FOLDER="+cacheDirs["yarn"],
				"NPM_CONFIG_CACHE="+cacheDirs["npm"],
				"COREPACK_HOME="+cacheDirs["corepack"],
				"PLAYWRIGHT_BROWSERS_PATH="+cacheDirs["playwright"],
			)
		}
	} else {
		var image string
		if req.Image != "" {
			image, err = r.ensureCustomDockerImage(runCtx, req.Image, req.AptPackages)
		} else {
			image, err = r.ensureDockerImage(runCtx, req.NodeMajor)
		}
		if err != nil {
			return ecosystemWorkerResult{Status: "infra_failure", Error: err.Error(), DurationMS: time.Since(started).Milliseconds()}, err
		}
		containerName = fmt.Sprintf("commitkin-eco-%d-%s", time.Now().UnixNano(), sanitizeDockerName(req.Label))
		args := []string{
			"run", "--rm",
			"--name", containerName,
			"--pull=never",
			"--cap-drop=ALL",
			"--security-opt=no-new-privileges",
		}
		// Running as the host user makes the staged producer writable and leaves
		// caches and build artifacts usable across containers on Linux runners.
		if uid := os.Getuid(); uid > 0 {
			args = append(args, "--user", fmt.Sprintf("%d:%d", uid, os.Getgid()), "-e", "HOME=/work")
		}
		if req.Memory != "" {
			args = append(args, "--memory="+req.Memory)
		}
		if req.ShmSize != "" {
			args = append(args, "--shm-size="+req.ShmSize)
		}
		if req.PidsLimit > 0 {
			args = append(args, "--pids-limit="+strconv.Itoa(req.PidsLimit))
		}
		if req.CPUs > 0 {
			args = append(args, fmt.Sprintf("--cpus=%.2f", req.CPUs))
		}
		args = append(args,
			"-e", "COMMITKIN_COMPAT_DIR=/compat",
			"-e", "COMMITKIN_STAGED_DIR=/staged",
			"-v", req.WorkHostDir+":/work:rw",
			"-v", compatDir+":/compat:ro",
			"-v", inDir+":/in:ro",
			"-v", outDir+":/out:rw",
			"-v", cacheDirs["pnpm"]+":/cache/pnpm:rw",
			"-v", cacheDirs["yarn"]+":/cache/yarn:rw",
			"-v", cacheDirs["npm"]+":/cache/npm:rw",
			"-v", cacheDirs["corepack"]+":/cache/corepack:rw",
			"-v", cacheDirs["bundle"]+":/cache/bundle:rw",
			"-v", cacheDirs["playwright"]+":/cache/playwright:rw",
		)
		if req.StagedDir != "" {
			args = append(args, "-v", req.StagedDir+":/staged:ro")
		}
		if req.ArtifactsDir != "" {
			args = append(args, "-v", req.ArtifactsDir+":/artifacts:rw")
		}
		if req.CommandMode {
			args = append(args,
				"-e", "CI=true",
				"-e", "COMMITKIN_ACTION="+spec.Action,
				"-e", "COMMITKIN_SUITE="+spec.Suite,
				"-e", "COMMITKIN_WORK_ROOT=/work",
				"-e", "COMMITKIN_ARTIFACTS_DIR=/artifacts",
				"-e", "COMMITKIN_IN_DIR=/in",
				"-e", "COMMITKIN_OUT_DIR=/out",
				"-e", "COMMITKIN_PRODUCER_REPO="+spec.ProducerRepo,
				"-e", "COMMITKIN_PRODUCER_REF="+spec.ProducerBranch,
				"-e", "COMMITKIN_PRODUCER_COMMIT="+spec.ProducerCommit,
				"-e", "COMMITKIN_PRODUCER_SHA="+spec.ProducerCommit,
				"-e", "COMMITKIN_PRODUCER_DIGEST="+req.ProducerDigest,
				"-e", "COMMITKIN_PRODUCER_HOST_DIR="+spec.ProducerHostDir,
				"-e", "BUNDLE_PATH=/cache/bundle",
				"-e", "BUNDLE_APP_CONFIG=/work/.bundle-config",
				"-e", "BUNDLE_USER_HOME=/work/.bundle-home",
				"-e", "GIT_CONFIG_COUNT=1",
				"-e", "GIT_CONFIG_KEY_0=safe.directory",
				"-e", "GIT_CONFIG_VALUE_0=*",
			)
			for k, v := range spec.Env {
				args = append(args, "-e", k+"="+v)
			}
			args = append(args, image, "sh", "/compat/command_worker.sh")
		} else {
			args = append(args,
				image,
				"node",
				"--experimental-strip-types",
				"--disable-warning=ExperimentalWarning",
				"--import", "/compat/loader.mjs",
				"/compat/runtime.ts",
				"/in/spec.json",
				"/out/result.json",
			)
		}
		cmd = exec.CommandContext(runCtx, "docker", args...)
	}

	var logBuf bytes.Buffer
	writers := []io.Writer{&logBuf}
	if req.LogWriter != nil {
		writers = append(writers, req.LogWriter)
	}
	if r.verbose {
		writers = append(writers, os.Stderr)
	}
	mw := io.MultiWriter(writers...)
	cmd.Stdout = mw
	cmd.Stderr = mw

	runErr := cmd.Run()
	if containerName != "" && runCtx.Err() != nil {
		_ = exec.Command("docker", "rm", "-f", containerName).Run()
	}

	var res ecosystemWorkerResult
	if req.CommandMode {
		res = assembleCommandWorkerResult(req, outDir, logBuf.String(), runErr, time.Since(started).Milliseconds())
	} else if data, err := os.ReadFile(resultHostPath); err == nil {
		_ = json.Unmarshal(data, &res)
	}
	res.DurationMS = time.Since(started).Milliseconds()

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.Status = "timeout"
		res.Error = fmt.Sprintf("exceeded %s timeout", req.Timeout)
		return res, nil
	}
	if runCtx.Err() != nil {
		res.Status = "infra_failure"
		res.Error = runCtx.Err().Error()
		return res, runCtx.Err()
	}
	if res.Status == "" {
		if runErr != nil {
			res.Status = "infra_failure"
			res.Error = fmt.Sprintf("worker exited without result: %v (%s)", runErr, tailString(logBuf.String(), 2048))
		} else {
			res.Status = "infra_failure"
			res.Error = "worker exited without a valid result"
		}
	}
	return res, nil
}

func filteredHostEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "KEY") ||
			strings.Contains(upper, "PASSWORD") ||
			strings.Contains(upper, "WEBHOOK") ||
			strings.Contains(upper, "CREDENTIAL") ||
			strings.Contains(upper, "COOKIE") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func sanitizeDockerName(s string) string {
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 32; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "suite"
	}
	return b.String()
}

func tailString(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[len(s)-maxBytes:]
}

type commandVerifyPayload struct {
	Verified          bool                                    `json:"verified"`
	DownstreamRepo    string                                  `json:"downstream_repo,omitempty"`
	ResolvedRevisions map[string]string                       `json:"resolved_revisions,omitempty"`
	Packages          map[string]ecosystemPackageVerification `json:"packages,omitempty"`
	Errors            []string                                `json:"errors,omitempty"`
}

func readExitCodeFile(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false
	}
	return n, true
}

func normalizeCommandRepoKey(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimPrefix(s, "git@github.com:")
	s = strings.TrimSuffix(s, ".git")
	return strings.ToLower(strings.Trim(s, "/"))
}

func assembleCommandWorkerResult(req ecosystemExecRequest, outDir, rawLog string, runErr error, durationMS int64) ecosystemWorkerResult {
	res := ecosystemWorkerResult{
		Action:            req.Spec.Action,
		Adapter:           req.Spec.Adapter,
		Suite:             req.Spec.Suite,
		DurationMS:        durationMS,
		ResolvedRevisions: map[string]string{},
	}
	tail := tailString(rawLog, 8192)
	if req.Spec.Action == "build_producer" {
		res.ProducerSource = "source_build"
		if prodDir, err := os.ReadFile(filepath.Join(outDir, "producer_dir")); err == nil {
			res.ProducerDir = strings.TrimSpace(string(prodDir))
		}
		exitCode, hasExit := readExitCodeFile(filepath.Join(outDir, "build_exit"))
		cmdStr := strings.Join(req.BuildCommands, " && ")
		if cmdStr != "" {
			res.CommandsExecuted = append(res.CommandsExecuted, cmdStr)
		}
		if hasExit && exitCode == 0 && runErr == nil {
			res.Status = "passed"
			res.Phases = []ecosystemPhaseResult{{Phase: "producer_build", Command: cmdStr, ExitCode: 0, DurationMS: durationMS}}
		} else {
			res.Status = "build_failure"
			res.FailedPhase = "producer_build"
			res.Error = fmt.Sprintf("producer build failed (exit %d)", exitCode)
			if runErr != nil && !hasExit {
				res.Status = "infra_failure"
				res.Error = runErr.Error()
			}
			res.Phases = []ecosystemPhaseResult{{Phase: "producer_build", Command: cmdStr, ExitCode: exitCode, DurationMS: durationMS, OutputTail: tail, Error: res.Error}}
		}
		return res
	}

	// Action: run_suite
	res.CommandsExecuted = append(res.CommandsExecuted, strings.TrimSpace(req.Command))
	res.DownstreamRepo = req.DownstreamRepo
	if req.SourceRepo != "" && req.SourceSHA != "" {
		res.ResolvedRevisions[strings.ToLower(req.SourceRepo)] = req.SourceSHA
	}
	if revBytes, err := os.ReadFile(filepath.Join(outDir, "revisions.txt")); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(revBytes)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.Split(line, "\t")
			if len(parts) != 3 {
				continue
			}
			repoDir, urlStr, sha := parts[0], parts[1], strings.TrimSpace(parts[2])
			if strings.Contains(repoDir, "/producer") {
				continue
			}
			key := normalizeCommandRepoKey(urlStr)
			if key != "" && sha != "" {
				res.ResolvedRevisions[key] = sha
				if res.DownstreamRepo == "" && !strings.EqualFold(key, req.SourceRepo) {
					res.DownstreamRepo = key
				}
			}
		}
	}
	if res.DownstreamRepo == "" && req.SourceRepo != "" {
		res.DownstreamRepo = req.SourceRepo
	}

	suiteExit, hasSuiteExit := readExitCodeFile(filepath.Join(outDir, "suite_exit"))
	verifyExit, hasVerifyExit := readExitCodeFile(filepath.Join(outDir, "verify_exit"))

	if vBytes, err := os.ReadFile(filepath.Join(outDir, "verify.json")); err == nil {
		var vp commandVerifyPayload
		if json.Unmarshal(vBytes, &vp) == nil {
			res.Verification = ecosystemVerificationResult{
				Checked:  true,
				Verified: vp.Verified && (!hasVerifyExit || verifyExit == 0),
				Packages: vp.Packages,
				Errors:   vp.Errors,
			}
			if vp.DownstreamRepo != "" {
				res.DownstreamRepo = vp.DownstreamRepo
			}
			for k, v := range vp.ResolvedRevisions {
				res.ResolvedRevisions[strings.ToLower(k)] = v
			}
		}
	} else if req.VerifyCommand != "" {
		res.Verification = ecosystemVerificationResult{
			Checked:  true,
			Verified: false,
			Errors:   []string{"verify_command did not produce verification proof JSON"},
		}
	}

	phase := ecosystemPhaseResult{
		Phase:      "test",
		Command:    strings.TrimSpace(req.Command),
		ExitCode:   suiteExit,
		DurationMS: durationMS,
	}
	if suiteExit != 0 {
		phase.OutputTail = tail
		phase.Error = fmt.Sprintf("command exited with status %d", suiteExit)
	}
	res.Phases = []ecosystemPhaseResult{phase}

	switch {
	case !hasSuiteExit:
		res.Status = "infra_failure"
		res.FailedPhase = "test"
		if runErr != nil {
			res.Error = fmt.Sprintf("command worker failed: %v", runErr)
		} else {
			res.Error = "command worker exited without status"
		}
	case req.VerifyCommand != "" && (!res.Verification.Checked || !res.Verification.Verified || (hasVerifyExit && verifyExit != 0)):
		res.Status = "dependency_resolution_failure"
		res.FailedPhase = "verify_overrides"
		if len(res.Verification.Errors) > 0 {
			res.Error = strings.Join(res.Verification.Errors, "; ")
		} else {
			res.Error = fmt.Sprintf("candidate substitution verification failed (exit %d)", verifyExit)
		}
	case suiteExit == 0:
		res.Status = "passed"
	default:
		res.Status = "test_failure"
		res.FailedPhase = "test"
		res.Error = phase.Error
	}
	return res
}
