package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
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
	"time"
)

//go:embed assets/downstream.py
var downstreamPython []byte

//go:embed assets/downstream/*
var nativeAdapters embed.FS

func installAdapters(work string) (string, error) {
	dir := filepath.Join(work, "adapter")
	files, err := fs.Sub(nativeAdapters, "assets/downstream")
	if err != nil {
		return "", err
	}
	if err = os.CopyFS(dir, files); err != nil {
		return "", err
	}
	if err = makeContainerReadable(dir); err != nil {
		return "", err
	}
	h := sha256.New()
	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		fmt.Fprintln(h, name, checksum(data))
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

type downstreamRun struct {
	adapter         string
	Reused          []string            `json:"reused,omitempty"`
	Started         time.Time           `json:"started_at"`
	Millis          int64               `json:"elapsed_ms"`
	Stage           string              `json:"stage"`
	Environment     environment         `json:"environment"`
	Prepared        string              `json:"prepared_sha256,omitempty"`
	Release         string              `json:"release,omitempty"`
	ConsumerVersion string              `json:"consumer_version,omitempty"`
	ProducerVersion string              `json:"producer_version,omitempty"`
	Attempts        []downstreamAttempt `json:"attempts"`
}

type downstreamAttempt struct {
	Side         string   `json:"side"`
	Millis       int64    `json:"elapsed_ms"`
	Runtime      string   `json:"runtime,omitempty"`
	Python       string   `json:"python,omitempty"`
	Pip          string   `json:"pip,omitempty"`
	Pytest       string   `json:"pytest,omitempty"`
	Selected     string   `json:"selected_version"`
	ReleaseSHA   string   `json:"release_sha256,omitempty"`
	Version      string   `json:"version"`
	Artifact     string   `json:"artifact,omitempty"`
	Installed    string   `json:"installed"`
	Dependencies string   `json:"dependencies"`
	Loaded       []string `json:"loaded"`
	Code         int      `json:"code"`
	Passed       int      `json:"passed"`
	Failed       int      `json:"failed"`
	Skipped      int      `json:"skipped"`
	Errors       int      `json:"errors"`
	Tests        string   `json:"tests_sha256"`
	Failures     []string `json:"failures,omitempty"`
	Failure      string   `json:"failure,omitempty"`
	Status       string   `json:"status"`
}

func (a downstreamAttempt) status() string {
	switch {
	case a.Errors != 0 || a.Passed < 0 || a.Failed < 0 || a.Skipped < 0:
		return "inconclusive"
	case a.Passed+a.Failed == 0 && a.Skipped > 0:
		return "skipped"
	case a.Passed+a.Failed == 0:
		return "inconclusive"
	case len(a.Loaded) == 0:
		return "unverified_load"
	case a.Code == 0 && a.Passed > 0 && len(a.Failures) == 0 && a.Failed == 0:
		return "pass"
	case a.Code == 1 && a.Failed > 0 && len(a.Failures) == a.Failed:
		return "fail"
	}
	return "inconclusive"
}

func (r downstreamRun) verdict(command string) string {
	if len(r.Attempts) == 0 {
		return "inconclusive"
	}
	base := r.Attempts[0]
	if base.Status != "pass" {
		if base.Status == "fail" && command == "check" {
			return "base_failed"
		}
		return base.Status
	}
	if command == "verify" {
		return "pass"
	}
	for _, a := range r.Attempts[1:] {
		if a.Dependencies != base.Dependencies || a.Tests != base.Tests || a.Selected != base.Selected || a.ReleaseSHA != base.ReleaseSHA || a.Python != base.Python || a.Runtime != base.Runtime {
			return "inconclusive"
		}
	}
	if len(r.Attempts) == 2 && r.Attempts[1].Status == "pass" {
		return "pass"
	}
	if len(r.Attempts) == 4 {
		first, repeat, rollback := r.Attempts[1], r.Attempts[2], r.Attempts[3]
		if first.Artifact == base.Artifact || first.Installed == base.Installed {
			return "inconclusive"
		}
		if first.Status == "fail" && repeat.Status == "fail" && first.Failure != "" && repeat.Failure == first.Failure &&
			first.Artifact == repeat.Artifact && first.Installed == repeat.Installed && rollback.Status == "pass" && base.Artifact == rollback.Artifact && base.Installed == rollback.Installed {
			return "regression"
		}
	}
	return "inconclusive"
}

var resolveDownstreamEnv = checkDownstreamImages

func checkDownstreamImages(ctx context.Context, eco string, c *downstreamConfig, imageOverride string) (environment, error) {
	var env environment
	var r runtime
	ref := downstreamAdapters[eco].image + ":" + c.Runtime + "-bookworm"
	if imageOverride != "" {
		if !imageDigest.MatchString(imageOverride) {
			return env, errors.New("use a local immutable --image sha256:...")
		}
		ref = imageOverride
	}
	var missing []string
	var err error
	if env.Image, env.Platform, err = r.downstreamImage(ctx, ref); err != nil {
		if !errors.Is(err, errImageUnavailable) || strings.HasPrefix(ref, "sha256:") {
			return env, err
		}
		missing = append(missing, ref)
	}
	if svc := downstreamPostgresService(c.Services); svc != "" {
		if env.Postgres, env.PostgresPlatform, err = r.downstreamImage(ctx, svc); err != nil {
			if !errors.Is(err, errImageUnavailable) || strings.HasPrefix(svc, "sha256:") {
				return env, err
			}
			missing = append(missing, svc)
		}
	}
	if svc := downstreamRedisService(c.Services); svc != "" {
		imageRef := svc
		if svc == "valkey:8" {
			imageRef = "valkey/valkey:8"
		}
		if env.Redis, env.RedisPlatform, err = r.downstreamImage(ctx, imageRef); err != nil {
			if !errors.Is(err, errImageUnavailable) || strings.HasPrefix(imageRef, "sha256:") {
				return env, err
			}
			missing = append(missing, imageRef)
		}
	}
	if len(missing) > 0 {
		var pulls []string
		for _, img := range missing {
			pulls = append(pulls, "  docker pull "+img)
		}
		return env, fmt.Errorf("local Docker image not available; review and pull before running:\n%s", strings.Join(pulls, "\n"))
	}
	return env, nil
}

func (r runtime) downstreamImage(ctx context.Context, ref string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd := r.dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", fmt.Errorf("Docker is not installed; install Docker and pull %s locally before running", ref)
		}
		msg := strings.ToLower(stderr.String())
		if strings.Contains(msg, "permission denied") || strings.Contains(msg, "access is denied") {
			return "", "", fmt.Errorf("Docker access denied. Check your permissions for the Docker daemon socket (%s)", strings.TrimSpace(stderr.String()))
		}
		if strings.Contains(msg, "cannot connect to the docker daemon") ||
			strings.Contains(msg, "daemon is not running") ||
			strings.Contains(msg, "dockerdesktoplinuxengine") {
			return "", "", fmt.Errorf("Docker is not running; start Docker before running (%s)", strings.TrimSpace(stderr.String()))
		}
		return "", "", fmt.Errorf("%w: review and pull %s locally before running", errImageUnavailable, ref)
	}
	id := strings.TrimSpace(stdout.String())
	if !imageDigest.MatchString(id) || strings.HasPrefix(ref, "sha256:") && id != ref {
		return "", "", fmt.Errorf("%w: review and pull %s locally before running", errImageUnavailable, ref)
	}
	_, platform := r.localImage(ctx, id, "")
	if !strings.HasPrefix(platform, "linux/") {
		return "", "", errors.New("cannot verify local Linux image platform")
	}
	return id, platform, nil
}

func (r runtime) buildDownstreamAptImage(ctx context.Context, baseImage string, pkgs []string, offline bool) (string, string, error) {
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
	if id, platform, err := r.downstreamImage(ctx, tag); err == nil {
		return id, platform, nil
	}
	if offline {
		return "", "", fmt.Errorf("--offline-setup requires local apt image %s; run once without --offline-setup", tag)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	baseTag := fmt.Sprintf("commitkin-base-%s:local", randomName())
	if out, err := r.dockerCommand(ctx, "image", "tag", baseImage, baseTag).CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("tag base image for apt build: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer r.cleanupDocker("image", "rm", "--no-prune", baseTag)
	dockerfile := fmt.Sprintf(
		"FROM %s\nRUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install --no-install-recommends -y %s && rm -rf /var/lib/apt/lists/*\n",
		baseTag, strings.Join(sorted, " "),
	)
	cmd := r.dockerCommand(ctx, "build", "--pull=false", "-t", tag, "-")
	cmd.Stdin = strings.NewReader(dockerfile)
	var tail logTail
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&tail, progress(ctx)), io.MultiWriter(&tail, progress(ctx))
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("build apt image: %w: %s", err, strings.TrimSpace(string(tail)))
	}
	return r.downstreamImage(ctx, tag)
}

func writeDownstreamArchive(dir, name, root string, source downstreamSource) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
	if err != nil {
		return err
	}
	defer f.Close()
	writer := tar.NewWriter(f)
	for _, file := range slices.Sorted(maps.Keys(source.files)) {
		src := source.files[file]
		if source.links[file] {
			if err := writer.WriteHeader(&tar.Header{Name: root + "/" + file, Typeflag: tar.TypeSymlink, Linkname: string(src.data)}); err != nil {
				return err
			}
			continue
		}
		mode := int64(0644)
		if src.executable {
			mode = 0755
		}
		if err := writer.WriteHeader(&tar.Header{Name: root + "/" + file, Mode: mode, Size: int64(len(src.data))}); err != nil {
			return err
		}
		if _, err = writer.Write(src.data); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return f.Chmod(0444)
}

type downstreamInput struct {
	Ecosystem string     `json:"ecosystem"`
	Package   string     `json:"package"`
	Runtime   string     `json:"runtime"`
	Workdir   string     `json:"workdir"`
	Setup     [][]string `json:"setup"`
	Tests     []string   `json:"tests"`
	Build     []string   `json:"build"`
	Release   string     `json:"release"`
}

// Only the two preparation stages have network access. Mounted files are
// private scratch copies, and container-produced archives never unpack on the host.
func (r runtime) downstreamStage(ctx context.Context, stage string, input downstreamInput, scm string, mounts map[string]string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	name := randomName()
	var args []string
	if stage == "test" {
		options, cleanup, err := r.testSandbox(ctx, name)
		defer cleanup()
		if err != nil {
			return err
		}
		args = options
	} else {
		network := "none"
		if stage == "prepare" || stage == "backends" {
			network = "bridge"
		}
		args = append(r.sandbox(name, network, "4g"), "--rm")
	}
	defer r.cleanupDocker("rm", "-fv", name)
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	args = append(args, "--read-only", "--cpus=2", "--user=65534:65534", "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=3g",
		"--workdir=/tmp", "--log-driver=none", "-e", "HOME=/tmp", "-e", "CI=true", "-e", "PIP_DISABLE_PIP_VERSION_CHECK=1",
		"-e", "PIP_NO_CACHE_DIR=1", "-e", "COMMITKIN_BUILD_SETUP=", "-e", "COMMITKIN_SETUP=", "-e", "COMMITKIN_INPUT="+string(data))
	interpreter, script := "python", "/downstream.py"
	if input.Ecosystem == "python" {
		args = append(args, "-v", filepath.Join(r.work, "downstream.py")+":/downstream.py:ro")
	} else {
		interpreter, script = "python3", "/adapter/run.py"
		args = append(args, "-v", filepath.Join(r.work, "adapter")+":/adapter:ro")
	}
	// Docker's client can inject configured proxy URLs, including credentials.
	for _, proxy := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "FTP_PROXY", "NO_PROXY"} {
		args = append(args, "-e", proxy+"=", "-e", strings.ToLower(proxy)+"=")
	}
	if scm != "" {
		args = append(args, "-e", "SETUPTOOLS_SCM_PRETEND_VERSION="+scm)
	}
	for path, local := range mounts {
		args = append(args, "-v", filepath.Join(r.work, local)+":/inputs/"+path+":ro")
	}
	args = append(args, "--entrypoint", interpreter, r.image, "-I", script, stage)
	cmd := r.dockerCommand(ctx, args...)
	var tail logTail
	cmd.Stdout, cmd.Stderr = out, io.MultiWriter(&tail, progress(ctx))
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%s: %w: %s", stage, err, strings.TrimSpace(string(tail)))
	}
	return nil
}

type downstreamOutput struct {
	io.Writer
	left int64
}

func (w *downstreamOutput) Write(data []byte) (int, error) {
	w.left -= int64(len(data))
	if w.left < 0 {
		return 0, errors.New("container artifact exceeds size limit")
	}
	return w.Writer.Write(data)
}

func (r runtime) downstreamArtifact(ctx context.Context, stage string, input downstreamInput, scm string, mounts map[string]string, name string) (string, error) {
	f, err := os.OpenFile(filepath.Join(r.work, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0444)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	out := &downstreamOutput{io.MultiWriter(f, hash), 2 << 30}
	err = r.downstreamStage(ctx, stage, input, scm, mounts, out)
	if err == nil {
		err = f.Chmod(0444)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (run *downstreamRun) execute(ctx context.Context, o downstreamOptions, t downstreamTarget, p *downstreamProducer, preflight environment) error {
	run.Stage = "image"
	work, err := os.MkdirTemp("", "commitkin-downstream-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	ecosystem := o.eco
	if ecosystem == "ruby" {
		ecosystem = "rubygems"
	}
	r := runtime{work: work, label: randomName(), config: inputs{packageFields: packageFields{Ecosystem: ecosystem}}}
	c := t.Config
	env := preflight
	if env.Image == "" {
		if env, err = resolveDownstreamEnv(ctx, o.eco, c, o.image); err != nil {
			return err
		}
	}
	run.Environment = env
	r.image, r.platform, r.dbImage, r.redisImage = env.Image, env.Platform, env.Postgres, env.Redis
	if len(c.AptPackages) > 0 && o.image == "" {
		run.Stage = "image"
		id, platform, err := r.buildDownstreamAptImage(ctx, env.Image, c.AptPackages, o.offline)
		if err != nil {
			return err
		}
		env.Image, env.Platform = id, platform
		run.Environment = env
		r.image, r.platform = id, platform
	}
	if o.eco == "python" || o.eco == "rust" || o.eco == "ruby" {
		if r.suite, err = r.eco().installSuite(work); err != nil {
			return err
		}
	}
	if o.eco == "python" {
		script := filepath.Join(work, "downstream.py")
		if err = os.WriteFile(script, downstreamPython, 0444); err == nil {
			err = os.Chmod(script, 0444)
		}
	} else {
		run.adapter, err = installAdapters(work)
	}
	if err != nil {
		return err
	}
	if err = writeDownstreamArchive(work, "consumer.tar", "consumer", t.downstreamSource); err != nil {
		return err
	}
	in := downstreamInput{Ecosystem: o.eco, Package: o.pkg, Runtime: c.Runtime, Workdir: c.Workdir, Release: o.release}
	for _, step := range c.Setup {
		args, err := commandArgs(o.eco, step, true)
		if err != nil {
			return err
		}
		in.Setup = append(in.Setup, args)
	}
	if in.Tests, err = commandArgs(o.eco, c.Dependencies[o.pkg], false); err != nil {
		return err
	}
	run.Stage = "prepare"
	mounts := map[string]string{"consumer.tar": "consumer.tar"}
	run.Prepared, err = run.prepare(ctx, r, o, t.Digest, in, o.consumerVersion, mounts, "prepared.tar")
	if err != nil {
		return err
	}
	mounts["prepared.tar"] = "prepared.tar"
	artifact := "change.tar"
	if o.eco == "python" {
		artifact = "change.whl"
	}
	test := func(side, artifactFile, digest string) error {
		run.Stage = "test"
		if artifactFile != "" {
			mounts[artifact] = artifactFile
		}
		start := time.Now()
		var out limitedLog
		if err := r.downstreamStage(ctx, "test", in, "", mounts, &out); err != nil {
			return err
		}
		var a downstreamAttempt
		if out.overflow || json.Unmarshal(out.Bytes(), &a) != nil || !digestPattern.MatchString(a.Dependencies) || !digestPattern.MatchString(a.Installed) || !digestPattern.MatchString(a.Tests) || a.Selected == "" || a.Version == "" || o.eco != "python" && (a.Runtime == "" || !digestPattern.MatchString(a.ReleaseSHA)) ||
			artifactFile != "" && a.Artifact != digest || run.Release != "" && (a.Selected != run.Release || !digestPattern.MatchString(a.ReleaseSHA)) {
			return errors.New("incomplete test report or unverified upstream")
		}
		a.Side, a.Millis, a.Status = side, time.Since(start).Milliseconds(), a.status()
		if len(a.Failures) > 0 {
			a.Failure = failedAttempt(attempt{}, a.Failures).Failure
		}
		run.Attempts = append(run.Attempts, a)
		return nil
	}
	if p == nil {
		return test("verify", "", "")
	}
	build := func(side string, revision *downstreamRevision) (string, error) {
		run.Stage = "build_" + side
		source := side + ".tar"
		if err := writeDownstreamArchive(work, source, "producer", revision.downstreamSource); err != nil {
			return "", err
		}
		inputs := map[string]string{"producer.tar": source}
		buildInput := downstreamInput{Ecosystem: o.eco, Package: o.pkg, Runtime: c.Runtime, Build: revision.Build}
		if o.eco == "python" || o.eco == "npm" && len(revision.Build) > 0 {
			backend := side + "-backends.tar"
			if side == "candidate" && slices.Equal(p.Base.Build, p.Candidate.Build) {
				backend = "base-backends.tar"
				revision.Backends = p.Base.Backends
			} else {
				var manifests map[string]string
				if o.eco == "npm" {
					subset := downstreamSource{files: tree{}}
					for _, name := range []string{"package.json", "package-lock.json"} {
						subset.files[name] = revision.files[name]
					}
					if err := writeDownstreamArchive(work, side+"-package.tar", "producer", subset); err != nil {
						return "", err
					}
					manifests = map[string]string{"producer.tar": side + "-package.tar"}
				}
				run.Stage = "backends"
				var err error
				revision.Backends, err = run.prepare(ctx, r, o, "", buildInput, "", manifests, backend)
				if err != nil {
					return "", err
				}
			}
			inputs["backends.tar"] = backend
		}
		run.Stage = "build_" + side
		return r.downstreamArtifact(ctx, "build", buildInput, o.producerVersion, inputs, side+".artifact")
	}
	base, err := build("base", &p.Base)
	if err != nil {
		return err
	}
	if err = test("base", "base.artifact", base); err != nil || run.Attempts[0].Status != "pass" {
		return err
	}
	candidate, err := build("candidate", &p.Candidate)
	if err != nil {
		return err
	}
	if err = test("candidate", "candidate.artifact", candidate); err != nil || run.Attempts[1].Status != "fail" {
		return err
	}
	if err = test("repeat", "candidate.artifact", candidate); err != nil || run.Attempts[2].Status != "fail" || run.Attempts[2].Failure != run.Attempts[1].Failure {
		return err
	}
	return test("rollback", "base.artifact", base)
}
