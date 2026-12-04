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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type settings struct {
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
	Gem       string   `json:"gem"`
	Gemspec   string   `json:"gemspec"`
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
	return "ck-" + hex.EncodeToString(b[:])
}

func docker(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func cleanupDocker(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", args...).Run()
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
	return strings.TrimSpace(string(id)), nil
}

type runtime struct {
	work, suite, image, dbImage, label string
	config                             inputs
	settings                           settings
}

func usesPackageAdapter(ecosystem string) bool {
	return slices.Contains([]string{"npm", "python", "go", "rust", "php"}, ecosystem)
}

func compare(ctx context.Context, c inputs, s settings, src sources) (e evidence, err error) {
	start := time.Now()
	defer func() { e.Seconds = int(time.Since(start).Round(time.Second).Seconds()) }()
	if c.Ecosystem != "" && c.Ecosystem != "rubygems" && !usesPackageAdapter(c.Ecosystem) {
		return e, fail("invalid_inputs", errors.New("unknown package ecosystem"))
	}
	if c.Ecosystem == "npm" {
		if filepath.Base(c.Manifest) != "package.json" || filepath.Base(c.Lockfile) != "package-lock.json" ||
			(c.Framework != "node" && c.Framework != "jest" && c.Framework != "vitest") {
			return e, fail("invalid_inputs", errors.New("invalid npm manifest, lockfile or test framework"))
		}
	} else if c.Ecosystem == "python" {
		lock := filepath.Base(c.Lockfile)
		if filepath.Base(c.Manifest) != "pyproject.toml" || (lock != "uv.lock" && lock != "requirements.txt") || (c.Framework != "pytest" && c.Framework != "unittest") {
			return e, fail("invalid_inputs", errors.New("invalid Python manifest, dependency file or test framework"))
		}
	} else if c.Ecosystem == "php" {
		if filepath.Base(c.Manifest) != "composer.json" || filepath.Base(c.Lockfile) != "composer.lock" {
			return e, fail("invalid_inputs", errors.New("PHP packages require composer.json and composer.lock"))
		}
	} else if c.Ecosystem == "rust" {
		if filepath.Base(c.Manifest) != "Cargo.toml" || filepath.Base(c.Lockfile) != "Cargo.lock" {
			return e, fail("invalid_inputs", errors.New("Rust crates require Cargo.toml and Cargo.lock"))
		}
	} else if c.Ecosystem == "go" {
		if filepath.Base(c.Manifest) != "go.mod" || filepath.Base(c.Lockfile) != "go.mod" {
			return e, fail("invalid_inputs", errors.New("Go modules require a go.mod path"))
		}
	} else if c.Manifest == "" {
		c.Manifest, c.Package = c.Gemspec, c.Gem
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
	r := runtime{work: work, suite: filepath.Join(work, "suite.rb"), label: randomName(), config: c, settings: s}
	script := RubySuite
	if c.Ecosystem == "npm" {
		script = NpmSuite
		r.suite = filepath.Join(work, "suite.mjs")
	} else if c.Ecosystem == "python" {
		script = PythonSuite
		r.suite = filepath.Join(work, "suite.py")
	} else if c.Ecosystem == "php" {
		script = ComposerSuite
		r.suite = filepath.Join(work, "composer_suite.php")
	} else if c.Ecosystem == "rust" {
		script = RustSuite
		r.suite = filepath.Join(work, "cargo_suite.py")
	}
	if c.Ecosystem == "go" {
		r.suite = filepath.Join(work, "gosuite")
		files, err := fs.Sub(goSuite, "assets/gosuite")
		if err != nil {
			return e, err
		}
		if err := os.CopyFS(r.suite, files); err != nil {
			return e, err
		}
		for _, file := range []string{"go.mod", "go.sum"} {
			data, err := goSuite.ReadFile(file)
			if err != nil {
				return e, err
			}
			if err := os.WriteFile(filepath.Join(r.suite, file), data, 0600); err != nil {
				return e, err
			}
		}
	} else if err = os.WriteFile(r.suite, script, 0600); err != nil {
		return e, err
	}
	if r.image, err = resolveImage(ctx, s.Image); err != nil {
		return e, err
	}
	if s.Postgres != "" {
		if r.dbImage, err = resolveImage(ctx, s.Postgres); err != nil {
			return e, err
		}
	}
	if !s.Prepared {
		tag := r.label + ":prepared"
		defer cleanupDocker("image", "rm", "--no-prune", tag)
		if err = r.prepare(ctx, src.Consumer, tag); err != nil {
			return e, err
		}
		r.image = tag
	}
	if e.Base, err = r.side(ctx, "base", src.Base, src.Consumer); err != nil {
		return e, err
	}
	if c.Verify {
		e.Candidate = e.Base
		return e, nil
	}
	e.Candidate, err = r.side(ctx, "candidate", src.Candidate, src.Consumer)
	return e, err
}

func (r runtime) toolchain() (interpreter, script, artifact string) {
	if r.config.Ecosystem == "npm" {
		return "node", "/suite.mjs", "change.tgz"
	}
	if r.config.Ecosystem == "python" {
		return "python", "/suite.py", "change.whl"
	}
	if r.config.Ecosystem == "go" {
		return "sh", "/suite/run.sh", "change.zip"
	}
	if r.config.Ecosystem == "php" {
		return "php", "/composer_suite.php", "change.zip"
	}
	if r.config.Ecosystem == "rust" {
		return "python3", "/cargo_suite.py", "change.crate"
	}
	return "ruby", "/suite.rb", "change.gem"
}

func (r runtime) suiteVolume(script string) string {
	if r.config.Ecosystem == "go" {
		script = filepath.Dir(script)
	}
	return r.suite + ":" + script + ":ro"
}

func (r runtime) prepare(ctx context.Context, consumer, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	name := r.label + "-prepare"
	defer cleanupDocker("rm", "-fv", name)
	// The reviewed consumer can install its dependencies before either producer is mounted.
	// Bind mounts are excluded from the resulting image.
	interpreter, script, _ := r.toolchain()
	args := []string{"run", "--name", name, "--label", "commitkin.execution=" + r.label,
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory=4g",
		"-v", r.suiteVolume(script), "-v", consumer + ":/inputs/source.tar:ro",
		"--entrypoint", "sh", r.image, "-ec", `"$1" "$2" prepare "$3" && rm -rf /work`, "prepare", interpreter, script, r.config.Lockfile}
	if err := docker(ctx, args...); err != nil {
		return fail("prepare_failed", err)
	}
	return fail("prepare_failed", docker(ctx, "commit", name, tag))
}

func (r runtime) sandbox(name, network, memory string) []string {
	_, script, _ := r.toolchain()
	return []string{"run", "--rm", "--name", name, "--label", "commitkin.execution=" + r.label, "--network", network, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory=" + memory, "-v", r.suiteVolume(script)}
}

func (r runtime) side(ctx context.Context, side, archive, consumer string) ([]attempt, error) {
	dst := filepath.Join(r.work, side)
	if err := os.Mkdir(dst, 0700); err != nil {
		return nil, err
	}
	name := r.label + "-build-" + side
	defer cleanupDocker("rm", "-fv", name)
	interpreter, script, artifact := r.toolchain()
	args := append(r.sandbox(name, "none", "3g"), "-v", archive+":/inputs/source.tar:ro", "-v", dst+":/output", "-e", "CK_BUILD_SETUP="+r.settings.BuildSetup, "--entrypoint", interpreter, r.image, script, "build", r.config.Manifest, r.config.Package)
	build, cancel := context.WithTimeout(ctx, 10*time.Minute)
	err := docker(build, args...)
	cancel()
	if err != nil {
		return nil, fail("build_failed", fmt.Errorf("package build: %w", err))
	}
	path := filepath.Join(dst, artifact)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fail("build_failed", errors.New("build did not produce a regular package"))
	}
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
	var results []attempt
	for range 2 {
		a, err := r.test(ctx, path, hex.EncodeToString(h.Sum(nil)), consumer)
		if err != nil {
			return nil, err
		}
		results = append(results, a)
		if a.Status == "pass" {
			break
		}
	}
	return results, nil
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

func (r runtime) test(ctx context.Context, artifact, digest, consumer string) (attempt, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	name := randomName()
	net := "none"
	password := randomName()
	if r.dbImage != "" {
		net = name + "-net"
		db := name + "-db"
		defer cleanupDocker("network", "rm", net)
		if err := docker(ctx, "network", "create", "--internal", net); err != nil {
			return attempt{}, fail("database_unavailable", err)
		}
		defer cleanupDocker("rm", "-fv", db)
		if err := docker(ctx, postgresArgs(db, r.label, net, password, r.dbImage)...); err != nil {
			return attempt{}, fail("database_unavailable", err)
		}
		ready, stop := context.WithTimeout(ctx, time.Minute)
		err := docker(ready, "exec", db, "sh", "-ec", "until pg_isready -U postgres; do sleep 1; done")
		stop()
		if err != nil {
			return attempt{}, fail("database_unavailable", err)
		}
	}
	args := r.sandbox(name, net, "4g")
	if net != "none" {
		args = append(args, "-e", "DATABASE_URL=postgres://postgres:"+password+"@db/consumer_test")
	}
	command, err := json.Marshal(r.config.Command)
	if err != nil {
		return attempt{}, fail("invalid_inputs", err)
	}
	interpreter, script, filename := r.toolchain()
	if usesPackageAdapter(r.config.Ecosystem) {
		args = append(args, "-e", "CI=true", "-e", "CK_FRAMEWORK="+r.config.Framework)
	} else {
		args = append(args, "-e", "RAILS_ENV=test")
	}
	args = append(args, "-v", consumer+":/inputs/source.tar:ro", "-v", artifact+":/inputs/"+filename+":ro", "-e", "CK_COMMAND="+string(command), "-e", "CK_SETUP="+r.settings.Setup, "--entrypoint", interpreter, r.image, script, "test", r.config.Lockfile, r.config.Package)
	defer cleanupDocker("rm", "-fv", name)
	var log limitedLog
	cmd := exec.CommandContext(ctx, "docker", args...)
	out := io.MultiWriter(os.Stderr, &log)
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
	if (r.config.Ecosystem == "rust" || r.config.Ecosystem == "php") && code == 2 {
		prefix := "CK_CARGO_ERROR "
		if r.config.Ecosystem == "php" {
			prefix = "CK_PHP_ERROR "
		}
		var reason string
		if json.Unmarshal([]byte(marker(log.String(), prefix)), &reason) == nil && reason != "" {
			stage := "setup_failed"
			if strings.Contains(log.String(), "CK_TEST_START\n") {
				stage = "unrecognized_output"
			}
			return attempt{}, fail(stage, errors.New(reason))
		}
	}
	if usesPackageAdapter(r.config.Ecosystem) {
		return structuredResult(log.String(), code, digest)
	}
	return testResult(log.String(), code, digest)
}

// postgresArgs runs the per-attempt database with only the privileges its entrypoint needs,
// a random password, and data kept in memory.
func postgresArgs(name, label, network, password, image string) []string {
	return []string{"run", "-d", "--name", name, "--label", "commitkin.execution=" + label, "--network", network, "--network-alias", "db",
		"--cap-drop=ALL", "--cap-add=CHOWN", "--cap-add=SETUID", "--cap-add=SETGID", "--cap-add=FOWNER", "--cap-add=DAC_OVERRIDE",
		"--security-opt=no-new-privileges", "--pids-limit=256", "--memory=1g", "--tmpfs", "/var/lib/postgresql",
		"-e", "POSTGRES_PASSWORD=" + password, "-e", "POSTGRES_DB=consumer_test", image}
}

// settingKey namespaces a workflow setting for a package adapter, so CK_IMAGE becomes CK_NPM_IMAGE.
func settingKey(key, ecosystem string) string {
	if !usesPackageAdapter(ecosystem) {
		return key
	}
	return strings.Replace(key, "CK_", "CK_"+strings.ToUpper(ecosystem)+"_", 1)
}

func readSettings(lookup func(string) string, ecosystem string) (settings, error) {
	env := func(key string) string { return lookup(settingKey(key, ecosystem)) }
	s := settings{Image: env("CK_IMAGE"), Postgres: env("CK_POSTGRES"), Setup: env("CK_SETUP"), BuildSetup: env("CK_BUILD_SETUP")}
	raw := env("CK_PREPARED")
	if raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return s, errors.New("invalid CK_PREPARED")
		}
		s.Prepared = v
	}
	if s.Image == "" {
		return s, errors.New("missing CK_IMAGE")
	}
	return s, nil
}
