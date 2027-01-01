package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type settings struct {
	Build                              *imageBuild
	Image, Postgres, Setup, BuildSetup string
	Prepared                           bool
}

type packageFields struct {
	Ecosystem string `json:"ecosystem"`
	Package   string `json:"package"`
	Manifest  string `json:"manifest"`
}

type inputs struct {
	packageFields
	Framework string   `json:"framework"`
	Lockfile  string   `json:"lockfile"`
	Command   []string `json:"command"`
	Verify    bool     `json:"setup"`
}

type sources struct{ Base, Candidate, Consumer string }

func randomName() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "commitkin-" + hex.EncodeToString(b[:])
}

func docker(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	return runLogged(ctx, cmd)
}

func cleanupDocker(args ...string) {
	var r runtime
	r.cleanupDocker(args...)
}

func (r *runtime) cleanupDocker(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = r.dockerCommand(ctx, args...).Run()
}

var errImageUnavailable = errors.New("container image unavailable")

func resolveImage(ctx context.Context, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \r\n\t") {
		return "", fail("invalid_settings", errors.New("invalid container image"))
	}
	if !strings.HasPrefix(ref, "sha256:") {
		if err := docker(ctx, "pull", ref); err != nil {
			return "", fail("image_unavailable", fmt.Errorf("%w: %s: %v", errImageUnavailable, ref, err))
		}
	}
	id, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", ref).Output()
	if err != nil {
		return "", fail("image_unavailable", fmt.Errorf("%w: %s: %v", errImageUnavailable, ref, err))
	}
	resolved := strings.TrimSpace(string(id))
	if !imageDigest.MatchString(resolved) || strings.HasPrefix(ref, "sha256:") && ref != resolved {
		return "", fail("image_unavailable", errImageUnavailable)
	}
	return resolved, nil
}

type runtime struct {
	retries                                        map[string]string
	expectedFailure                                string
	dockerEnv                                      []string
	goPriorityPackages                             []string
	goBaseline                                     bool
	work, suite, image, dbImage, redisImage, label string
	platform                                       string
	config                                         inputs
	settings                                       settings
}

func compare(ctx context.Context, c inputs, s settings, src sources) (e evidence, err error) {
	return compareWithPatch(ctx, c, s, src, patch{})
}

func compareWithRisk(ctx context.Context, c inputs, s settings, src sources, risk *goStaticRisk) (e evidence, err error) {
	return compareWithOptions(ctx, c, s, src, patch{}, risk)
}

func compareWithPatch(ctx context.Context, c inputs, s settings, src sources, fix patch) (e evidence, err error) {
	return compareWithOptions(ctx, c, s, src, fix, nil)
}

func compareWithOptions(ctx context.Context, c inputs, s settings, src sources, fix patch, precomputedRisk *goStaticRisk) (e evidence, err error) {
	start := time.Now()
	defer func() { e.Seconds = int(time.Since(start).Round(time.Second).Seconds()) }()
	eco, ok := ecosystems[c.Ecosystem]
	if !ok {
		return e, fail("invalid_inputs", errors.New("unknown package ecosystem"))
	}
	if matched, _ := filepath.Match(eco.manifest, filepath.Base(c.Manifest)); !matched || !slices.Contains(eco.lockfiles, filepath.Base(c.Lockfile)) ||
		(len(eco.frameworks) > 0 && !slices.Contains(eco.frameworks, c.Framework)) {
		return e, fail("invalid_inputs", fmt.Errorf("invalid %s manifest, lockfile or test framework", c.Ecosystem))
	}
	for _, p := range []string{c.Manifest, c.Lockfile} {
		if !filepath.IsLocal(p) {
			return e, fail("invalid_inputs", errors.New("invalid package or lockfile path"))
		}
	}
	if c.Package == "" || len(c.Command) == 0 {
		return e, fail("invalid_inputs", errors.New("missing verified test command or package"))
	}
	work, err := os.MkdirTemp("", "commitkin-run-")
	if err != nil {
		return e, err
	}
	defer os.RemoveAll(work)
	e.Retries = make(map[string]string)
	r := runtime{work: work, label: randomName(), config: c, settings: s, retries: e.Retries}
	if c.Ecosystem == "go" && !c.Verify {
		if precomputedRisk != nil {
			e.StaticRisk = precomputedRisk
		} else if _, match, err := analyzeGoComparison(src.Base, src.Candidate, src.Consumer, c.Package, c.Manifest, c.Lockfile, c.Command); err == nil && match != nil {
			e.StaticRisk = match.Risk
		}
		if e.StaticRisk != nil && len(e.StaticRisk.PrioritizedPackages) > 0 {
			r.goPriorityPackages = e.StaticRisk.PrioritizedPackages
		}
	}
	if r.suite, err = eco.installSuite(work); err != nil {
		return e, err
	}
	if s.Build != nil {
		tag := r.label + ":reviewed"
		if s.Build.reuseID == "" {
			defer r.cleanupDocker("image", "rm", "--no-prune", tag)
		}
		if err = r.buildImage(ctx, src.Consumer, tag); err != nil {
			return e, fail("image_build_failed", err)
		}
		s.Image = r.image
	} else if r.image, err = resolveImage(ctx, s.Image); err != nil {
		return e, err
	}
	if s.Postgres != "" {
		if r.dbImage, err = resolveImage(ctx, s.Postgres); err != nil {
			return e, err
		}
	}
	e.Environment = &environment{Image: r.image, Postgres: r.dbImage}
	e.Environment.Platform, e.Environment.ImageConfig, _ = r.inspectImage(ctx, s.Image, r.image)
	r.platform = e.Environment.Platform
	if b := s.Build; b != nil && b.reuseID != "" {
		if difference := b.recorded.difference(e.Environment); difference != "" {
			return e, fail("image_build_failed", fmt.Errorf("--reuse-image failed verification (%s), no build or preparation attempted", difference))
		}
		b.Reused = true
	}
	if s.Build != nil && e.Environment.Platform != buildPlatform {
		return e, fail("image_build_failed", errors.New("could not verify the built linux/amd64 image"))
	}
	if r.dbImage != "" {
		e.Environment.PostgresPlatform, e.Environment.PostgresConfig, _ = r.inspectImage(ctx, s.Postgres, r.dbImage)
	}
	if !s.Prepared {
		tag := r.label + ":prepared"
		defer r.cleanupDocker("image", "rm", "--no-prune", tag)
		if err = r.prepare(ctx, src.Consumer, tag, e.Environment); err != nil {
			return e, err
		}
	}
	if e.Base, err = r.side(ctx, "base", src.Base, src.Consumer); err != nil {
		return e, err
	}
	if c.Verify {
		e.Candidate = e.Base
		return e, nil
	}
	if e.Base[0].Status == "pass" {
		r.expectedFailure = fix.failure
		if c.Ecosystem == "go" && len(e.Base[0].goBaseline) > 0 {
			if err := os.WriteFile(filepath.Join(r.suite, "baseline.json"), e.Base[0].goBaseline, 0444); err != nil {
				return e, err
			}
			r.goBaseline = true
		}
	}
	e.Candidate, err = r.side(ctx, "candidate", src.Candidate, src.Consumer)
	if err != nil || fix.archive == "" || !reproduced(e, fix.failure) {
		return e, err
	}
	if fix.producer {
		e.Patched, err = r.side(ctx, "patched", fix.archive, src.Consumer)
	} else {
		path := filepath.Join(work, "candidate", eco.artifact)
		e.Patched, err = r.testSide(ctx, "patched", path, e.Candidate[0].Artifact, fix.archive)
	}
	return e, err
}

func (r runtime) eco() ecosystem {
	return ecosystems[r.config.Ecosystem]
}

func (r *runtime) prepare(ctx context.Context, consumer, tag string, env *environment) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	name := r.label + "-prepare"
	defer r.cleanupDocker("rm", "-fv", name)
	// The reviewed consumer can install its dependencies before either producer is mounted.
	// Bind mounts are excluded from the resulting image.
	eco := r.eco()
	args := append(r.sandbox(name, "default", "4g"), "-v", consumer+":/inputs/source.tar:ro",
		"--entrypoint", "sh", r.image, "-ec", `"$1" "$2" prepare "$3" && rm -rf /work`, "prepare", eco.interpreter, eco.script, r.config.Lockfile)
	cmd := r.dockerCommand(ctx, args...)
	if err := runLogged(ctx, cmd); err != nil {
		return fail("prepare_failed", err)
	}
	commit := r.dockerCommand(ctx, "commit", name, tag)
	commit.Stderr = progress(ctx)
	id, err := commit.Output()
	if err != nil {
		return fail("prepare_failed", err)
	}
	image := strings.TrimSpace(string(id))
	if !imageDigest.MatchString(image) {
		return fail("prepare_failed", errors.New("expected an immutable prepared image ID"))
	}
	r.image = image
	if r.settings.Build != nil {
		r.settings.Build.PreparedImage = image
	}
	env.PreparedImage = image
	env.PreparedPlatform, env.PreparedConfig, env.PreparedRuntime = r.inspectImage(ctx, image, image)
	if env.PreparedConfig != "" {
		env.PreparedFiles = r.preparedFiles(ctx, name)
	}
	return nil
}

func (r runtime) sandbox(name, network, memory string) []string {
	args := []string{"run", "--pull=never"}
	if r.platform != "" {
		args = append(args, "--platform="+r.platform)
	}
	if r.settings.Build != nil {
		args = append(args, "--cpus=2")
	}
	args = append(args, "--name", name, "--label", "commitkin.execution="+r.label, "--network", network, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory="+memory)
	if r.suite != "" {
		args = append(args, "-v", r.suite+":"+r.eco().mount+":ro")
	}
	return args
}

func (r runtime) side(ctx context.Context, side, archive, consumer string) ([]attempt, error) {
	dst := filepath.Join(r.work, side)
	if err := os.Mkdir(dst, 0700); err != nil {
		return nil, err
	}
	name := r.label + "-build-" + side
	defer r.cleanupDocker("rm", "-fv", name)
	eco := r.eco()
	args := append(r.sandbox(name, "none", "3g"), "-v", archive+":/inputs/source.tar:ro", "--volume", "/output", "-e", "COMMITKIN_BUILD_SETUP="+r.settings.BuildSetup, "--entrypoint", eco.interpreter, r.image, eco.script, "build", r.config.Manifest, r.config.Package)
	build, cancel := context.WithTimeout(ctx, 10*time.Minute)
	cmd := r.dockerCommand(build, args...)
	err := runLogged(build, cmd)
	cancel()
	if err != nil {
		return nil, fail("build_failed", fmt.Errorf("package build: %w", err))
	}
	// Copy the artifact out of the stopped build container as the runner's host user.
	files := []string{eco.artifact}
	if r.goBaseline {
		files = append(files, "removed.json")
	}
	for _, file := range files {
		path := filepath.Join(dst, file)
		copyArtifact := r.dockerCommand(ctx, "cp", name+":/output/"+file, path)
		copyArtifact.Stderr = progress(ctx)
		if err := copyArtifact.Run(); err != nil {
			return nil, fail("build_failed", err)
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fail("build_failed", errors.New("build did not produce a regular package"))
		}
		if err := os.Chmod(path, 0444); err != nil {
			return nil, err
		}
	}
	path := filepath.Join(dst, eco.artifact)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return nil, err
	}
	return r.testSide(ctx, side, path, hex.EncodeToString(h.Sum(nil)), consumer)
}

func (r runtime) testSide(ctx context.Context, side, path, digest, consumer string) ([]attempt, error) {
	expected := ""
	if side == "candidate" {
		expected = r.expectedFailure
	}
	results, reason, err := runAttempts(ctx, expected, func() (attempt, error) {
		return r.test(ctx, path, digest, consumer)
	})
	if reason != "" && r.retries != nil {
		r.retries[side] = reason
	}
	return results, err
}

// An interrupted attempt has no trustworthy test status. Keep its reason separately.
func runAttempts(ctx context.Context, expected string, run func() (attempt, error)) ([]attempt, string, error) {
	first, err := run()
	var results []attempt
	var reason string
	switch {
	case err == nil:
		results = append(results, first)
		if expected == "" || matchesFailure(first.Failure, expected) {
			return results, "", nil
		}
		reason = "replay_mismatch"
	case errors.Is(err, errMissingResult):
		reason = "missing_result"
	case errorCode(err) == "test_timeout" || errorCode(err) == "database_unavailable" && errors.Is(err, context.DeadlineExceeded):
		reason = errorCode(err)
	default:
		return nil, "", err
	}
	if ctx.Err() != nil {
		return results, "", ctx.Err()
	}
	next, err := run()
	if err == nil {
		results = append(results, next)
	}
	return results, reason, err
}

type limitedLog struct {
	bytes.Buffer
	overflow bool
}

func (l *limitedLog) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (16 << 20) - l.Len()
	if n > remaining {
		p = p[:remaining]
		l.overflow = true
	}
	_, _ = l.Buffer.Write(p)
	return n, nil
}

func (r runtime) testSandbox(ctx context.Context, name string) ([]string, func(), error) {
	net, password := "none", randomName()
	var cleanups []func()
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	if r.dbImage != "" || r.redisImage != "" {
		net = name + "-net"
		if err := docker(ctx, "network", "create", "--internal", net); err != nil {
			return nil, cleanup, fail("database_unavailable", err)
		}
		cleanups = append(cleanups, func() { cleanupDocker("network", "rm", net) })
	}
	if r.dbImage != "" {
		db := name + "-db"
		cleanups = append(cleanups, func() { cleanupDocker("rm", "-fv", db) })
		if err := docker(ctx, postgresArgs(db, r.label, net, password, r.dbImage)...); err != nil {
			return nil, cleanup, fail("database_unavailable", err)
		}
		ready, stop := context.WithTimeout(ctx, time.Minute)
		err := docker(ready, "exec", db, "sh", "-ec", "until pg_isready -U postgres; do sleep 1; done")
		if ready.Err() != nil {
			err = ready.Err()
		}
		stop()
		if err != nil {
			return nil, cleanup, fail("database_unavailable", err)
		}
	}
	if r.redisImage != "" {
		cache := name + "-redis"
		cleanups = append(cleanups, func() { cleanupDocker("rm", "-fv", cache) })
		if err := docker(ctx, redisArgs(cache, r.label, net, r.redisImage)...); err != nil {
			return nil, cleanup, fail("database_unavailable", err)
		}
		ready, stop := context.WithTimeout(ctx, 30*time.Second)
		err := docker(ready, "exec", cache, "sh", "-ec", "until redis-cli ping >/dev/null 2>&1 || valkey-cli ping >/dev/null 2>&1; do sleep 1; done")
		if ready.Err() != nil {
			err = ready.Err()
		}
		stop()
		if err != nil {
			return nil, cleanup, fail("database_unavailable", err)
		}
	}
	args := append(r.sandbox(name, net, "4g"), "--rm")
	if r.dbImage != "" {
		args = append(args,
			"-e", "DATABASE_URL=postgres://postgres:"+password+"@db/consumer_test",
			"-e", "PGHOST=db",
			"-e", "PGPORT=5432",
			"-e", "PGUSER=postgres",
			"-e", "PGPASSWORD="+password,
		)
	}
	if r.redisImage != "" {
		args = append(args, "-e", "REDIS_URL=redis://redis:6379/0")
	}
	return args, cleanup, nil
}

func (r runtime) test(ctx context.Context, artifact, digest, consumer string) (result attempt, testErr error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	name := randomName()
	args, cleanup, err := r.testSandbox(ctx, name)
	defer cleanup()
	if err != nil {
		return attempt{}, err
	}
	command, err := json.Marshal(r.config.Command)
	if err != nil {
		return attempt{}, fail("invalid_inputs", err)
	}
	eco := r.eco()
	for _, v := range eco.env {
		args = append(args, "-e", v)
	}
	if r.goBaseline {
		args = append(args, "-v", filepath.Join(filepath.Dir(artifact), "removed.json")+":/inputs/removed.json:ro")
	}
	if len(r.goPriorityPackages) > 0 {
		if encoded, err := json.Marshal(r.goPriorityPackages); err == nil {
			args = append(args, "-e", "COMMITKIN_GO_PRIORITY_PACKAGES="+string(encoded))
		}
	}
	args = append(args, "-e", "COMMITKIN_FRAMEWORK="+r.config.Framework)
	args = append(args, "-v", consumer+":/inputs/source.tar:ro", "-v", artifact+":/inputs/"+eco.artifact+":ro", "-e", "COMMITKIN_COMMAND="+string(command), "-e", "COMMITKIN_SETUP="+r.settings.Setup, "--entrypoint", eco.interpreter, r.image, eco.script, "test", r.config.Lockfile, r.config.Package)
	build := r.settings.Build
	phpCounts := r.config.Ecosystem == "php" && build != nil && build.Revision != ""
	if phpCounts {
		args = append(args, "--counts")
	}
	defer r.cleanupDocker("rm", "-fv", name)
	var log limitedLog
	if progress(ctx) == io.Discard {
		defer func() {
			if testErr != nil && log.Len() > 0 {
				fmt.Fprintln(os.Stderr, strings.TrimSpace(string(log.Bytes()[max(0, log.Len()-2048):])))
			}
		}()
	}
	cmd := r.dockerCommand(ctx, args...)
	out := io.MultiWriter(progress(ctx), &log)
	cmd.Stdout = out
	cmd.Stderr = out
	err = cmd.Run()
	if ctx.Err() != nil {
		return attempt{}, fail("test_timeout", ctx.Err())
	}
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return attempt{}, err
		}
		code = exit.ExitCode()
	}
	if log.overflow {
		return attempt{}, fail("output_limit", errors.New("test output exceeded 16 MiB"))
	}
	if eco.errorMarker != "" && code == 2 {
		var reason string
		if json.Unmarshal([]byte(marker(log.String(), eco.errorMarker)), &reason) == nil && reason != "" {
			stage := "setup_failed"
			if strings.Contains(log.String(), "COMMITKIN_TEST_START\n") {
				stage = "unrecognized_output"
			}
			return attempt{}, fail(stage, errors.New(reason))
		}
	}
	if phpCounts {
		return parseStructuredResult(log.String(), code, digest, true)
	}
	return eco.result(log.String(), code, digest)
}

// postgresArgs runs the per-attempt database with only the privileges its entrypoint needs,
// a random password, and data kept in memory.
func postgresArgs(name, label, network, password, image string) []string {
	// PostgreSQL 14–17 mount a separate volume at /var/lib/postgresql/data.
	// Keep PGDATA on the parent tmpfs regardless of the image's default.
	return []string{"run", "-d", "--name", name, "--label", "commitkin.execution=" + label, "--network", network, "--network-alias", "db",
		"--cap-drop=ALL", "--cap-add=CHOWN", "--cap-add=SETUID", "--cap-add=SETGID", "--cap-add=FOWNER", "--cap-add=DAC_OVERRIDE",
		"--security-opt=no-new-privileges", "--pids-limit=256", "--memory=1g", "--tmpfs", "/var/lib/postgresql",
		"-e", "PGDATA=/var/lib/postgresql/commitkin", "-e", "POSTGRES_PASSWORD=" + password, "-e", "POSTGRES_DB=consumer_test", image}
}

func redisArgs(name, label, network, image string) []string {
	return []string{"run", "-d", "--name", name, "--label", "commitkin.execution=" + label, "--network", network, "--network-alias", "redis",
		"--cap-drop=ALL", "--cap-add=SETUID", "--cap-add=SETGID", "--cap-add=CHOWN", "--cap-add=DAC_OVERRIDE",
		"--security-opt=no-new-privileges", "--pids-limit=128", "--memory=512m", image}
}

// settingKey namespaces a workflow setting by ecosystem, so COMMITKIN_IMAGE becomes COMMITKIN_NPM_IMAGE.
func settingKey(key, ecosystem string) string {
	return strings.Replace(key, "COMMITKIN_", "COMMITKIN_"+strings.ToUpper(ecosystem)+"_", 1)
}

func readSettings(lookup func(string) string, ecosystem string, build *imageBuild) (settings, error) {
	env := func(key string) string { return lookup(settingKey(key, ecosystem)) }
	s := settings{Build: build, Image: env("COMMITKIN_IMAGE"), Postgres: env("COMMITKIN_POSTGRES"), Setup: env("COMMITKIN_SETUP"), BuildSetup: env("COMMITKIN_BUILD_SETUP")}
	raw := env("COMMITKIN_PREPARED")
	if raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return s, errors.New("invalid " + settingKey("COMMITKIN_PREPARED", ecosystem))
		}
		s.Prepared = v
	}
	if s.Image == "" && build == nil {
		return s, errors.New("missing " + settingKey("COMMITKIN_IMAGE", ecosystem))
	}
	return s, nil
}
