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
	"strconv"
	"strings"
	"time"
)

type settings struct {
	Image, Postgres, Setup, BuildSetup string
	Prepared                           bool
}

type inputs struct {
	Gem      string   `json:"gem"`
	Gemspec  string   `json:"gemspec"`
	Lockfile string   `json:"lockfile"`
	Command  []string `json:"command"`
	Verify   bool     `json:"setup"`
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

func compare(ctx context.Context, c inputs, s settings, src sources) (e evidence, err error) {
	start := time.Now()
	defer func() { e.Seconds = int(time.Since(start).Round(time.Second).Seconds()) }()
	for _, p := range []string{c.Gemspec, c.Lockfile} {
		if !filepath.IsLocal(p) {
			return e, fail("invalid_inputs", errors.New("invalid package or lockfile path"))
		}
	}
	if c.Gem == "" || len(c.Command) == 0 {
		return e, fail("invalid_inputs", errors.New("missing verified test command or gem"))
	}
	work, err := os.MkdirTemp("", "commitkin-run-")
	if err != nil {
		return e, err
	}
	defer os.RemoveAll(work)
	r := runtime{work: work, suite: filepath.Join(work, "suite.rb"), label: randomName(), config: c, settings: s}
	if err = os.WriteFile(r.suite, RubySuite, 0600); err != nil {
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

func (r runtime) prepare(ctx context.Context, consumer, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	name := r.label + "-prepare"
	defer cleanupDocker("rm", "-fv", name)
	// The reviewed consumer can install its dependencies before either producer is mounted.
	// Bind mounts are excluded from the resulting image.
	args := []string{"run", "--name", name, "--label", "commitkin.execution=" + r.label,
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory=4g",
		"-v", r.suite + ":/suite.rb:ro", "-v", consumer + ":/inputs/source.tar:ro",
		"--entrypoint", "sh", r.image, "-ec", `ruby /suite.rb prepare "$1" && rm -rf /work`, "prepare", r.config.Lockfile}
	if err := docker(ctx, args...); err != nil {
		return fail("prepare_failed", err)
	}
	return fail("prepare_failed", docker(ctx, "commit", name, tag))
}

func (r runtime) sandbox(name, network, memory string) []string {
	return []string{"run", "--rm", "--name", name, "--label", "commitkin.execution=" + r.label, "--network", network, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory=" + memory, "-v", r.suite + ":/suite.rb:ro"}
}

func (r runtime) side(ctx context.Context, side, archive, consumer string) ([]attempt, error) {
	dst := filepath.Join(r.work, side)
	if err := os.Mkdir(dst, 0700); err != nil {
		return nil, err
	}
	name := r.label + "-build-" + side
	defer cleanupDocker("rm", "-fv", name)
	args := append(r.sandbox(name, "none", "3g"), "-v", archive+":/inputs/source.tar:ro", "-v", dst+":/output", "-e", "CK_BUILD_SETUP="+r.settings.BuildSetup, "--entrypoint", "ruby", r.image, "/suite.rb", "build", r.config.Gemspec)
	build, cancel := context.WithTimeout(ctx, 10*time.Minute)
	err := docker(build, args...)
	cancel()
	if err != nil {
		return nil, fail("build_failed", fmt.Errorf("gem build: %w", err))
	}
	path := filepath.Join(dst, "change.gem")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fail("build_failed", errors.New("build did not produce a regular gem"))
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
	args = append(args, "-v", consumer+":/inputs/source.tar:ro", "-v", artifact+":/inputs/change.gem:ro", "-e", "RAILS_ENV=test", "-e", "CK_COMMAND="+string(command), "-e", "CK_SETUP="+r.settings.Setup, "--entrypoint", "ruby", r.image, "/suite.rb", "test", r.config.Lockfile, r.config.Gem)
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

func readSettings(env func(string) string) (settings, error) {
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
