package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

//go:embed assets/ecosystem/driver.mjs
var ecosystemDriverScript []byte

type ecosystemDriverSpec struct {
	Action           string                                   `json:"action"`
	RepoDir          string                                   `json:"repo_dir"`
	Workdir          string                                   `json:"workdir,omitempty"`
	PackageManager   string                                   `json:"package_manager,omitempty"`
	FrozenInstall    bool                                     `json:"frozen_install,omitempty"`
	InstallCommands  []string                                 `json:"install_commands,omitempty"`
	BeforeInstall    []string                                 `json:"before_install,omitempty"`
	BeforeBuild      []string                                 `json:"before_build,omitempty"`
	BuildCommands    []string                                 `json:"build_commands,omitempty"`
	Build            []string                                 `json:"build,omitempty"`
	BeforeTest       []string                                 `json:"before_test,omitempty"`
	Test             []string                                 `json:"test,omitempty"`
	Verify           bool                                     `json:"verify,omitempty"`
	VerifyCommands   []string                                 `json:"verify_commands,omitempty"`
	Env              map[string]string                        `json:"env,omitempty"`
	ExpectedPackages map[string]ecosystemExpectedPackageProof `json:"expected_packages,omitempty"`
}

type ecosystemExpectedPackageProof struct {
	Mode            string            `json:"mode"` // "local" or "release"
	Version         string            `json:"version,omitempty"`
	Dir             string            `json:"dir,omitempty"`
	Digests         map[string]string `json:"digests,omitempty"`
	StrictAllCopies bool              `json:"strict_all_copies,omitempty"`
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
	ExpectedDigests map[string]string           `json:"expected_digests,omitempty"`
	ResolvedCopies  []ecosystemPackageCopyProof `json:"resolved_copies,omitempty"`
	Verified        bool                        `json:"verified"`
}

type ecosystemVerificationResult struct {
	Checked  bool                                    `json:"checked"`
	Verified bool                                    `json:"verified"`
	Packages map[string]ecosystemPackageVerification `json:"packages,omitempty"`
	Errors   []string                                `json:"errors,omitempty"`
}

type ecosystemDriverResult struct {
	Mode                  string                      `json:"mode"`
	Status                string                      `json:"status"`
	FailedPhase           string                      `json:"failed_phase,omitempty"`
	Error                 string                      `json:"error,omitempty"`
	PackageManager        string                      `json:"package_manager,omitempty"`
	PackageManagerVersion string                      `json:"package_manager_version,omitempty"`
	NodeVersion           string                      `json:"node_version,omitempty"`
	Phases                []ecosystemPhaseResult      `json:"phases,omitempty"`
	Verification          ecosystemVerificationResult `json:"verification"`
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
	WorkHostDir  string // mounted at /work in docker
	ArtifactsDir string // mounted at /artifacts in docker (optional)
	Spec         ecosystemDriverSpec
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

func (r *ecosystemRuntimeRunner) run(ctx context.Context, req ecosystemExecRequest) (ecosystemDriverResult, error) {
	started := time.Now()
	if req.Timeout <= 0 {
		req.Timeout = 30 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	cacheDirs, err := r.ensureSharedCacheDirs()
	if err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}

	ioDir, err := os.MkdirTemp("", "commitkin-eco-io-*")
	if err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}
	defer os.RemoveAll(ioDir)
	_ = os.Chmod(ioDir, 0755)

	inDir := filepath.Join(ioDir, "in")
	outDir := filepath.Join(ioDir, "out")
	if err := os.MkdirAll(inDir, 0755); err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}
	if err := os.MkdirAll(outDir, 0777); err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}
	_ = os.Chmod(outDir, 0777)

	driverHostPath := filepath.Join(inDir, "driver.mjs")
	if err := os.WriteFile(driverHostPath, ecosystemDriverScript, 0644); err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}
	specHostPath := filepath.Join(inDir, "spec.json")
	specBytes, err := json.MarshalIndent(req.Spec, "", "  ")
	if err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}
	if err := os.WriteFile(specHostPath, specBytes, 0644); err != nil {
		return ecosystemDriverResult{Status: "infra_failure", Error: err.Error()}, err
	}

	resultHostPath := filepath.Join(outDir, "result.json")

	var cmd *exec.Cmd
	var containerName string
	if r.mode == "host" {
		cmd = exec.CommandContext(runCtx, "node", driverHostPath, specHostPath, resultHostPath)
		cmd.Env = append(filteredHostEnv(),
			"PNPM_STORE_DIR="+cacheDirs["pnpm"],
			"YARN_CACHE_FOLDER="+cacheDirs["yarn"],
			"NPM_CONFIG_CACHE="+cacheDirs["npm"],
			"COREPACK_HOME="+cacheDirs["corepack"],
			"PLAYWRIGHT_BROWSERS_PATH="+cacheDirs["playwright"],
		)
	} else {
		image, err := r.ensureDockerImage(runCtx, req.NodeMajor)
		if err != nil {
			return ecosystemDriverResult{Status: "infra_failure", Error: err.Error(), DurationMS: time.Since(started).Milliseconds()}, err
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
		// Mount ephemeral per-run workspace, artifacts, I/O, and persistent PM/browser caches.
		args = append(args,
			"-v", req.WorkHostDir+":/work:rw",
			"-v", inDir+":/in:ro",
			"-v", outDir+":/out:rw",
			"-v", cacheDirs["pnpm"]+":/cache/pnpm:rw",
			"-v", cacheDirs["yarn"]+":/cache/yarn:rw",
			"-v", cacheDirs["npm"]+":/cache/npm:rw",
			"-v", cacheDirs["corepack"]+":/cache/corepack:rw",
			"-v", cacheDirs["playwright"]+":/cache/playwright:rw",
		)
		if req.ArtifactsDir != "" {
			args = append(args, "-v", req.ArtifactsDir+":/artifacts:rw")
		}
		args = append(args,
			image,
			"node", "/in/driver.mjs", "/in/spec.json", "/out/result.json",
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
		// Guarantee container cleanup on timeout or user cancellation.
		_ = exec.Command("docker", "rm", "-f", containerName).Run()
	}

	var res ecosystemDriverResult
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
			res.Error = fmt.Sprintf("driver exited without result: %v (%s)", runErr, tailString(logBuf.String(), 2048))
		} else {
			res.Status = "passed"
		}
	}
	return res, nil
}

// filteredHostEnv strips sensitive tokens/secrets before launching untrusted
// host-mode test processes.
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
