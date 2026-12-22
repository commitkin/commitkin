package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

type installation struct {
	Ruby      string `json:"ruby,omitempty"`
	Bundler   string `json:"bundler,omitempty"`
	Rust      string `json:"rust,omitempty"`
	Cargo     string `json:"cargo,omitempty"`
	Go        string `json:"go,omitempty"`
	PHP       string `json:"php,omitempty"`
	Composer  string `json:"composer,omitempty"`
	Node      string `json:"node,omitempty"`
	Python    string `json:"python,omitempty"`
	Pip       string `json:"pip,omitempty"`
	NPM       string `json:"npm,omitempty"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Files     string `json:"files"`
	Entry     string `json:"entry"`
}

type typeCheck struct {
	Compiler    string `json:"compiler"`
	Diagnostics string `json:"diagnostics,omitempty"`
}

type measurement struct {
	Assertions int          `json:"assertions,omitempty"`
	Types      *typeCheck   `json:"types,omitempty"`
	Version    int          `json:"version"`
	Verdict    string       `json:"verdict"`
	Reason     string       `json:"reason,omitempty"`
	Installed  installation `json:"installed"`
	Passed     []string     `json:"passed,omitempty"`
	Skipped    int          `json:"skipped"`
	Failures   []string     `json:"failures,omitempty"`
	Review     []string     `json:"review,omitempty"`
	Observed   observations `json:"observations,omitempty"`
	Changed    []string     `json:"changed,omitempty"`
}

type migrationLab struct {
	scenario migrationScenario
	image    string
	probe    []byte
	work     string
}

type dependencies struct {
	volume    string
	installed installation
}

func (d dependencies) close() {
	if d.volume != "" {
		cleanupDocker("volume", "rm", d.volume)
	}
}

func (lab migrationLab) container(ctx context.Context, network, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	// Nested mounts need an existing directory under the read-only checkout.
	if path, ok := strings.CutPrefix(lab.scenario.adapter().config().volume, "/work/"); ok {
		if err := os.MkdirAll(filepath.Join(dir, path), 0700); err != nil {
			return nil, err
		}
	}
	name := randomName()
	defer cleanupDocker("rm", "-f", name)
	options := []string{"run", "--pull=never", "--name", name, "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--pids-limit=512", "--memory=4g", "--cpus=2",
		"--network=" + network, "-w", "/work", "-v", dir + ":/work:ro", "--entrypoint", "sh",
	}
	cmd := exec.CommandContext(ctx, "docker", append(options, args...)...)
	var log limitedLog
	var tail logTail
	cmd.Stdout = &log
	cmd.Stderr = &tail
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("container: %w %s", err, string(tail))
	}
	if log.overflow {
		return nil, errors.New("verification output exceeded 16 MiB")
	}
	return log.Bytes(), nil
}

func (lab migrationLab) prepare(ctx context.Context, t tree) (dependencies, error) {
	var d dependencies
	adapter := lab.scenario.adapter()
	v, err := adapter.pin(t, lab.scenario.Package)
	if err != nil {
		return d, err
	}

	dir, err := os.MkdirTemp(lab.work, "install-")
	if err != nil {
		return d, err
	}
	defer os.RemoveAll(dir)
	if install := adapter.config().installSuite; install != nil {
		if _, err = install(dir); err != nil {
			return d, err
		}
	}
	files, command := adapter.setup(lab.scenario, t, v)
	if err = files.write(dir); err != nil {
		return d, err
	}
	d.volume = randomName()
	if err = docker(ctx, "volume", "create", d.volume); err != nil {
		return d, err
	}
	args := []string{"-v", d.volume + ":" + adapter.config().volume, lab.image, "-ec"}
	data, err := lab.container(ctx, "bridge", dir, append(args, command...)...)
	if err != nil {
		d.close()
		return d, err
	}
	if err = json.Unmarshal(data, &d.installed); err != nil || d.installed.Version != v.version || !slices.Contains(v.hashes, d.installed.Integrity) || d.installed.Files == "" {
		d.close()
		return d, errors.New("installed package did not match the approved lockfile")
	}
	return d, nil
}

func (lab migrationLab) measure(ctx context.Context, t tree, d dependencies, baseline *measurement, review []string) (m measurement) {
	m = measurement{Version: 1, Installed: d.installed, Verdict: "inconclusive", Review: review}
	dir, err := os.MkdirTemp(lab.work, "verify-")
	if err != nil {
		m.Reason = err.Error()
		return
	}
	defer os.RemoveAll(dir)
	if err = t.write(dir); err != nil {
		m.Reason = err.Error()
		return
	}
	adapter := lab.scenario.adapter()
	config := adapter.config()
	run := func(script string, tests ...string) ([]byte, error) {
		args := []string{"--read-only", "--tmpfs", "/tmp:rw,nosuid,size=512m", "-e", "HOME=/tmp", "-v"}
		mount := d.volume + ":" + config.volume
		// Only the offline setup command can update generated dependency metadata.
		if config.prepareSource != "" {
			if _, err := lab.container(ctx, "none", dir, append(args, mount, lab.image, "-ec", config.prepareSource)...); err != nil {
				return nil, err
			}
		}
		args = append(args, mount+":ro")
		args = append(args, config.mounts...)
		args = append(args, lab.image, "-ec", script, "verify")
		return lab.container(ctx, "none", dir, append(args, tests...)...)
	}
	if err = adapter.suite(lab.scenario, run, &m); err != nil {
		m.Reason = err.Error()
		return
	}
	// A fresh container receives the probe only after the original suite has exited.
	if err = os.WriteFile(filepath.Join(dir, config.testProbe), lab.probe, 0600); err != nil {
		m.Reason = err.Error()
		return
	}
	data, err := run(config.probeCommand)
	if err != nil {
		m.Reason = "probe did not complete: " + err.Error()
		return
	}
	if err = json.Unmarshal(data, &m.Observed); err != nil {
		m.Reason = "invalid observation document"
		return
	}
	m.grade(lab.scenario.Expected, baseline)
	return
}

func (m *measurement) recordTests(framework string, data []byte) error {
	var result struct {
		Passed, Failures []string
		Assertions       int
		Skipped          int
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("missing %s evidence: %w", framework, err)
	}
	if len(result.Passed)+len(result.Failures) == 0 || result.Skipped < 0 || result.Assertions < 0 {
		return fmt.Errorf("empty or inconsistent %s evidence", framework)
	}
	m.Passed, m.Failures, m.Skipped = result.Passed, result.Failures, result.Skipped
	m.Assertions = result.Assertions
	slices.Sort(m.Passed)
	return nil
}

func (m *measurement) grade(expected observations, baseline *measurement) {
	if len(expected) == 0 || !slices.Equal(slices.Sorted(maps.Keys(expected)), slices.Sorted(maps.Keys(m.Observed))) {
		m.Verdict = "inconclusive"
		m.Reason = "missing or unexpected workflow observations"
		return
	}
	for _, k := range slices.Sorted(maps.Keys(expected)) {
		if !reflect.DeepEqual(expected[k], m.Observed[k]) {
			m.Changed = append(m.Changed, k)
		}
	}
	if baseline != nil && len(m.Failures) == 0 {
		if !slices.Equal(m.Passed, baseline.Passed) || m.Skipped != baseline.Skipped {
			m.Review = append(m.Review, "original test identities or skip counts changed")
		}
		if m.Assertions != baseline.Assertions {
			framework := "PHPUnit"
			if baseline.Installed.Ruby != "" {
				framework = "Minitest"
			}
			m.Review = append(m.Review, "original "+framework+" assertion count changed")
		}
	}
	switch {
	case len(m.Changed) > 0:
		m.Verdict = "behavior_changed"
	case len(m.Failures) > 0 || m.Types != nil && m.Types.Diagnostics != "":
		m.Verdict = "migration_failed"
	case len(m.Review) > 0:
		m.Verdict = "review_required"
	default:
		m.Verdict = "verified"
	}
}
