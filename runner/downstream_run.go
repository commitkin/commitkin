package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed assets/downstream.py
var downstreamPython []byte

type downstreamRun struct {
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
	Python       string   `json:"python"`
	Pip          string   `json:"pip"`
	Pytest       string   `json:"pytest"`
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
		if a.Dependencies != base.Dependencies || a.Tests != base.Tests || a.Selected != base.Selected || a.ReleaseSHA != base.ReleaseSHA || a.Python != base.Python {
			return "inconclusive"
		}
	}
	if len(r.Attempts) == 2 && r.Attempts[1].Status == "pass" {
		return "pass"
	}
	if len(r.Attempts) == 4 {
		first, repeat, rollback := r.Attempts[1], r.Attempts[2], r.Attempts[3]
		if first.Status == "fail" && repeat.Status == "fail" && first.Failure != "" && repeat.Failure == first.Failure &&
			first.Artifact == repeat.Artifact && first.Installed == repeat.Installed && rollback.Status == "pass" && base.Artifact == rollback.Artifact && base.Installed == rollback.Installed {
			return "regression"
		}
	}
	return "inconclusive"
}

func (r runtime) pythonImage(ctx context.Context, ref string) (string, string, error) {
	raw, err := r.dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}}", ref).Output()
	id := strings.TrimSpace(string(raw))
	if err != nil || !imageDigest.MatchString(id) || strings.HasPrefix(ref, "sha256:") && id != ref {
		return "", "", fmt.Errorf("review and pull %s locally before running", ref)
	}
	_, platform := r.localImage(ctx, id, "")
	if !strings.HasPrefix(platform, "linux/") {
		return "", "", errors.New("cannot verify local Linux image platform")
	}
	return id, platform, nil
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
	return writer.Close()
}

type downstreamInput struct {
	Package string     `json:"package"`
	Runtime string     `json:"runtime"`
	Workdir string     `json:"workdir"`
	Setup   [][]string `json:"setup"`
	Tests   []string   `json:"tests"`
	Build   []string   `json:"build"`
	Release string     `json:"release"`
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
		"-e", "PIP_NO_CACHE_DIR=1", "-e", "COMMITKIN_BUILD_SETUP=", "-e", "COMMITKIN_INPUT="+string(data),
		"-v", filepath.Join(r.work, "downstream.py")+":/downstream.py:ro")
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
	args = append(args, "--entrypoint", "python", r.image, "-I", "/downstream.py", stage)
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
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (run *downstreamRun) execute(ctx context.Context, o downstreamOptions, t downstreamTarget, p *downstreamProducer) error {
	run.Stage = "image"
	work, err := os.MkdirTemp("", "commitkin-downstream-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	r := runtime{work: work, label: randomName(), config: inputs{packageFields: packageFields{Ecosystem: "python"}}}
	c := t.Config
	ref := "python:" + c.Runtime + "-bookworm"
	if o.image != "" {
		if !imageDigest.MatchString(o.image) {
			return errors.New("use a local immutable --image sha256:...")
		}
		ref = o.image
	}
	env := &run.Environment
	if env.Image, env.Platform, err = r.pythonImage(ctx, ref); err != nil {
		return err
	}
	r.image, r.platform = env.Image, env.Platform
	if len(c.Services) > 0 {
		if env.Postgres, env.PostgresPlatform, err = r.pythonImage(ctx, c.Services[0]); err != nil {
			return err
		}
		r.dbImage = env.Postgres
	}
	if r.suite, err = r.eco().installSuite(work); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(work, "downstream.py"), downstreamPython, 0444); err != nil {
		return err
	}
	if err = writeDownstreamArchive(work, "consumer.tar", "consumer", t.downstreamSource); err != nil {
		return err
	}
	in := downstreamInput{Package: o.pkg, Runtime: c.Runtime, Workdir: c.Workdir, Release: o.release}
	for _, step := range c.Setup {
		args, err := downstreamArgs(step, true)
		if err != nil {
			return err
		}
		in.Setup = append(in.Setup, args)
	}
	if in.Tests, err = downstreamArgs(c.Dependencies[o.pkg], false); err != nil {
		return err
	}
	run.Stage = "prepare"
	mounts := map[string]string{"consumer.tar": "consumer.tar"}
	run.Prepared, err = run.prepare(ctx, r, o, t.Digest, in, o.consumerVersion, mounts, "prepared.tar")
	if err != nil {
		return err
	}
	mounts["prepared.tar"] = "prepared.tar"
	test := func(side, wheel, digest string) error {
		run.Stage = "test"
		if wheel != "" {
			mounts["change.whl"] = wheel
		}
		start := time.Now()
		var out limitedLog
		if err := r.downstreamStage(ctx, "test", in, "", mounts, &out); err != nil {
			return err
		}
		var a downstreamAttempt
		if out.overflow || json.Unmarshal(out.Bytes(), &a) != nil || !digestPattern.MatchString(a.Dependencies) || !digestPattern.MatchString(a.Installed) || !digestPattern.MatchString(a.Tests) || a.Selected == "" ||
			wheel != "" && a.Artifact != digest || run.Release != "" && (a.Selected != run.Release || !digestPattern.MatchString(a.ReleaseSHA)) {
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
	run.Stage = "backends"
	buildInput := func(revision downstreamRevision) downstreamInput {
		return downstreamInput{Package: o.pkg, Runtime: c.Runtime, Build: revision.Build}
	}
	p.Base.Backends, err = run.prepare(ctx, r, o, "", buildInput(p.Base), "", nil, "base-backends.tar")
	if err != nil {
		return err
	}
	// Identical requirements should use the exact same downloads, even without a cache.
	candidateBackends := "base-backends.tar"
	if slices.Equal(p.Base.Build, p.Candidate.Build) {
		p.Candidate.Backends = p.Base.Backends
	} else {
		candidateBackends = "candidate-backends.tar"
		p.Candidate.Backends, err = run.prepare(ctx, r, o, "", buildInput(p.Candidate), "", nil, candidateBackends)
		if err != nil {
			return err
		}
	}
	build := func(side string, revision downstreamRevision, backends string) (string, error) {
		run.Stage = "build_" + side
		if err := writeDownstreamArchive(work, side+".tar", "producer", revision.downstreamSource); err != nil {
			return "", err
		}
		inputs := map[string]string{"producer.tar": side + ".tar", "backends.tar": backends}
		return r.downstreamArtifact(ctx, "build", buildInput(revision), o.producerVersion, inputs, side+".whl")
	}
	base, err := build("base", p.Base, "base-backends.tar")
	if err != nil {
		return err
	}
	if err = test("base", "base.whl", base); err != nil || run.Attempts[0].Status != "pass" {
		return err
	}
	candidate, err := build("candidate", p.Candidate, candidateBackends)
	if err != nil {
		return err
	}
	if err = test("candidate", "candidate.whl", candidate); err != nil || run.Attempts[1].Status != "fail" {
		return err
	}
	if err = test("repeat", "candidate.whl", candidate); err != nil {
		return err
	}
	return test("rollback", "base.whl", base)
}
