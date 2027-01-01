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

//go:embed assets/ecosystem/compat/* assets/ecosystem/compat/adapters/*
var ecosystemCompatFS embed.FS

type ecosystemWorkerSpec struct {
	Action                 string            `json:"action"` // "plan_suite", "build_producer", "run_suite"
	Adapter                string            `json:"adapter"`
	Suite                  string            `json:"suite,omitempty"`
	StagedDir              string            `json:"staged_dir"`
	Workspace              string            `json:"workspace"`
	ProducerRepo           string            `json:"producer_repo,omitempty"`
	ProducerBranch         string            `json:"producer_branch,omitempty"`
	ProducerTag            string            `json:"producer_tag,omitempty"`
	ProducerCommit         string            `json:"producer_commit,omitempty"`
	ProducerMajor          int               `json:"producer_major,omitempty"`
	ProducerVersion        string            `json:"producer_version,omitempty"`
	ProducerHostDir        string            `json:"producer_host_dir,omitempty"`
	PrebuiltProducerDir    string            `json:"prebuilt_producer_dir,omitempty"`
	PrebuiltProducerSource string            `json:"prebuilt_producer_source,omitempty"`
	Release                string            `json:"release,omitempty"`
	PRNew                  string            `json:"pr_new,omitempty"`
	Local                  bool              `json:"local,omitempty"`
	Verify                 bool              `json:"verify,omitempty"`
	NoRegistry             bool              `json:"no_registry,omitempty"`
	RolldownRef            string            `json:"rolldown_ref,omitempty"`
	NitroRef               string            `json:"nitro_ref,omitempty"`
	H3Ref                  string            `json:"h3_ref,omitempty"`
	NitroVersion           string            `json:"nitro_version,omitempty"`
	PinnedRevisions        map[string]string `json:"pinned_revisions,omitempty"`
	Env                    map[string]string `json:"env,omitempty"`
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
	Label        string
	NodeMajor    string
	Timeout      time.Duration
	Memory       string
	ShmSize      string
	PidsLimit    int
	CPUs         float64
	StagedDir    string // producer snapshot directory containing tests/ and builds/ (mounted :ro at /staged)
	WorkHostDir  string // ephemeral workspace directory (mounted :rw at /work)
	ArtifactsDir string // optional prebuilt producer artifact dir (mounted :rw at /artifacts)
	Spec         ecosystemWorkerSpec
	LogWriter    io.Writer
}

func (r *ecosystemRuntimeRunner) ensureSharedCacheDirs() (map[string]string, error) {
	dirs := map[string]string{
		"pnpm":       filepath.Join(r.cacheDir, "pm", "pnpm"),
		"yarn":       filepath.Join(r.cacheDir, "pm", "yarn"),
		"npm":        filepath.Join(r.cacheDir, "pm", "npm"),
		"corepack":   filepath.Join(r.cacheDir, "pm", "corepack"),
		"playwright": filepath.Join(r.cacheDir, "browsers", "playwright"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0777); err != nil {
			return nil, err
		}
	}
	return dirs, nil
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
	if err := extractCompatLayer(compatDir); err != nil {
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
		cmd.Env = append(filteredHostEnv(),
			"COMMITKIN_COMPAT_DIR="+compatDir,
			"COMMITKIN_STAGED_DIR="+req.StagedDir,
			"PNPM_STORE_DIR="+cacheDirs["pnpm"],
			"YARN_CACHE_FOLDER="+cacheDirs["yarn"],
			"NPM_CONFIG_CACHE="+cacheDirs["npm"],
			"COREPACK_HOME="+cacheDirs["corepack"],
			"PLAYWRIGHT_BROWSERS_PATH="+cacheDirs["playwright"],
		)
	} else {
		image, err := r.ensureDockerImage(runCtx, req.NodeMajor)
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
			"-v", cacheDirs["playwright"]+":/cache/playwright:rw",
		)
		if req.StagedDir != "" {
			args = append(args, "-v", req.StagedDir+":/staged:ro")
		}
		if req.ArtifactsDir != "" {
			args = append(args, "-v", req.ArtifactsDir+":/artifacts:rw")
		}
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
	if data, err := os.ReadFile(resultHostPath); err == nil {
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
			res.Status = "passed"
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
