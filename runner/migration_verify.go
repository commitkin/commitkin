package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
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
	platform string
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
	name := randomName()
	defer cleanupDocker("rm", "-f", name)
	options := []string{"run", "--pull=never", "--platform=" + lab.platform, "--name", name, "--cap-drop=ALL",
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

// Only the child mounted at /work is readable across UIDs. The temporary
// parent and all persisted evidence stay private, including on replay.
func (c migrationConfig) writeMount(dir string, files tree) error {
	if err := files.write(dir); err != nil {
		return err
	}
	if path, ok := strings.CutPrefix(c.volume, "/work/"); ok {
		if err := os.MkdirAll(filepath.Join(dir, path), 0700); err != nil {
			return err
		}
	}
	return makeContainerReadable(dir)
}

func (lab migrationLab) prepare(ctx context.Context, t tree) (dependencies, error) {
	var d dependencies
	adapter := lab.scenario.adapter()
	v, err := adapter.pin(t, lab.scenario.Package)
	if err != nil {
		return d, err
	}

	tmp, err := os.MkdirTemp(lab.work, "install-")
	if err != nil {
		return d, err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "work")
	config := adapter.config()
	if install := config.installSuite; install != nil {
		if _, err = install(dir); err != nil {
			return d, err
		}
	}
	files, command := adapter.setup(lab.scenario, t, v)
	if err = config.writeMount(dir, files); err != nil {
		return d, err
	}
	d.volume = randomName()
	if err = docker(ctx, "volume", "create", d.volume); err != nil {
		return d, err
	}
	args := []string{"-v", d.volume + ":" + config.volume, lab.image, "-ec"}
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
	tmp, err := os.MkdirTemp(lab.work, "verify-")
	if err != nil {
		m.Reason = err.Error()
		return
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "work")
	adapter := lab.scenario.adapter()
	config := adapter.config()
	if err = config.writeMount(dir, t); err != nil {
		m.Reason = err.Error()
		return
	}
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
	probe := filepath.Join(dir, config.testProbe)
	if err = os.WriteFile(probe, lab.probe, 0600); err != nil {
		m.Reason = err.Error()
		return
	}
	if err = os.Chmod(probe, 0444); err != nil {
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

// A workflow can emit 1, 1.0 or 1e0 for the same value. Compare different
// spellings exactly while preserving the original JSON in the evidence.
func equalObservation(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if x == y {
			return true
		}
		left, okLeft := new(big.Rat).SetString(x.String())
		right, okRight := new(big.Rat).SetString(y.String())
		return okLeft && okRight && left.Cmp(right) == 0
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, equalObservation)
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && maps.EqualFunc(x, y, equalObservation)
	default:
		return reflect.DeepEqual(a, b)
	}
}

func (m measurement) sameBaseline(other measurement) bool {
	if !maps.EqualFunc(m.Observed, other.Observed, equalObservation) {
		return false
	}
	m.Observed, other.Observed = nil, nil
	return reflect.DeepEqual(m, other)
}

func (m *measurement) grade(expected observations, baseline *measurement) {
	if len(expected) == 0 || !slices.Equal(slices.Sorted(maps.Keys(expected)), slices.Sorted(maps.Keys(m.Observed))) {
		m.Verdict = "inconclusive"
		m.Reason = "missing or unexpected workflow observations"
		return
	}
	for _, k := range slices.Sorted(maps.Keys(expected)) {
		if !equalObservation(expected[k], m.Observed[k]) {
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
