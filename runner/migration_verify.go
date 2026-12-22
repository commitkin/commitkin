package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/migration.mjs
var migrationInstaller []byte

type installation struct {
	Node      string `json:"node"`
	NPM       string `json:"npm"`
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
	Types     *typeCheck   `json:"types,omitempty"`
	Version   int          `json:"version"`
	Verdict   string       `json:"verdict"`
	Reason    string       `json:"reason,omitempty"`
	Installed installation `json:"installed"`
	Passed    []string     `json:"passed,omitempty"`
	Skipped   int          `json:"skipped"`
	Failures  []string     `json:"failures,omitempty"`
	Review    []string     `json:"review,omitempty"`
	Observed  observations `json:"observations,omitempty"`
	Changed   []string     `json:"changed,omitempty"`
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
	if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0700); err != nil {
		return nil, err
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
	graph, err := locked(t, lab.scenario.Package)
	if err != nil {
		return d, err
	}
	v := graph["node_modules/"+lab.scenario.Package]
	dir, err := os.MkdirTemp(lab.work, "install-")
	if err != nil {
		return d, err
	}
	defer os.RemoveAll(dir)
	files := tree{manifestFile: t[manifestFile], lockFile: t[lockFile], "install.mjs": migrationInstaller}
	if lab.scenario.Prisma {
		files["prisma/schema.prisma"] = t["prisma/schema.prisma"]
	}
	if err = files.write(dir); err != nil {
		return d, err
	}
	d.volume = randomName()
	if err = docker(ctx, "volume", "create", d.volume); err != nil {
		return d, err
	}
	data, err := lab.container(ctx, "bridge", dir, "-v", d.volume+":/work/node_modules", lab.image, "-ec",
		`npm ci --include=dev --ignore-scripts --no-audit --no-fund --fetch-retries=1 >&2
   mkdir -p node_modules/.vite node_modules/.vite-temp
   node install.mjs "$@"`, "prepare", lab.scenario.Package, v.Version, strconv.FormatBool(lab.scenario.Prisma))
	if err != nil {
		d.close()
		return d, err
	}
	if err = json.Unmarshal(data, &d.installed); err != nil || d.installed.Version != v.Version || d.installed.Integrity != v.Integrity || d.installed.Files == "" {
		d.close()
		return d, errors.New("installed package did not match the approved lockfile")
	}
	return d, nil
}

type vitestReport struct {
	NumPassedTests, NumFailedTests, NumTotalTests int
	Success                                       bool
	TestResults                                   []struct {
		Name, Status, Message string
		AssertionResults      []struct {
			FullName, Status string
			FailureMessages  []string
		}
	}
}

func (m *measurement) recordSuite(data []byte, selected ...string) error {
	var r vitestReport
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("missing Vitest evidence: %w", err)
	}
	failed := 0
	found := map[string]bool{}
	for _, suite := range r.TestResults {
		path := strings.TrimPrefix(suite.Name, "/work/")
		if path == "" || found[path] || len(selected) > 0 && !slices.Contains(selected, path) {
			return errors.New("unexpected or duplicate Vitest suite")
		}
		found[path] = true
		n := failed
		for _, test := range suite.AssertionResults {
			id := path + " / " + test.FullName
			if test.FullName == "" {
				return errors.New("missing test identity")
			}
			switch test.Status {
			case "passed":
				m.Passed = append(m.Passed, id)
			case "failed":
				failed++
				m.Failures = append(m.Failures, id+": "+strings.Join(test.FailureMessages, "\n"))
			case "pending", "skipped", "todo", "disabled":
				m.Skipped++
			default:
				return errors.New("unrecognized test result")
			}
		}
		if suite.Status == "failed" && failed == n {
			m.Failures = append(m.Failures, suite.Name+": "+suite.Message)
		}
	}
	for _, path := range selected {
		if !found[path] {
			return fmt.Errorf("missing Vitest suite %s", path)
		}
	}
	slices.Sort(m.Passed)
	if r.NumPassedTests != len(m.Passed) || r.NumFailedTests != failed ||
		r.NumTotalTests != len(m.Passed)+failed+m.Skipped ||
		r.Success != (len(m.Failures) == 0) || len(m.Passed)+len(m.Failures) == 0 {
		return errors.New("empty or inconsistent Vitest evidence")
	}
	return nil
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
	run := func(script string, tests ...string) ([]byte, error) {
		args := []string{"--read-only", "--tmpfs", "/tmp:rw,nosuid,size=512m", "-v", d.volume + ":/work/node_modules:ro",
			"--tmpfs", "/work/node_modules/.vite:rw", "--tmpfs", "/work/node_modules/.vite-temp:rw",
			"-e", "HOME=/tmp", lab.image, "-ec", script, "verify",
		}
		return lab.container(ctx, "none", dir, append(args, tests...)...)
	}
	data, err := run(`code=0
 ./node_modules/.bin/vitest run --no-cache --reporter=json --outputFile=/tmp/tests.json "$@" >&2 || code=$?
 test "$code" -le 1
 node -e 'const r=require("/tmp/tests.json"); if(r.success !== (process.argv[1] === "0")) process.exit(2); console.log(JSON.stringify(r))' "$code"`, lab.scenario.Tests...)
	if err == nil {
		err = m.recordSuite(data, lab.scenario.Tests...)
	}
	if err != nil {
		m.Reason = err.Error()
		return
	}
	if lab.scenario.Typecheck {
		data, err = run(`./node_modules/.bin/tsc --version
code=0
./node_modules/.bin/tsc --noEmit --incremental false --pretty false || code=$?
echo "exit $code"`)
		if err == nil {
			m.Types, err = readTypeCheck(string(data))
		}
		if err != nil {
			m.Reason = "type check did not complete: " + err.Error()
			return
		}
	}
	// A fresh container receives the probe only after the original suite has exited.
	if err = os.WriteFile(filepath.Join(dir, "commitkin.spec.ts"), lab.probe, 0600); err != nil {
		m.Reason = err.Error()
		return
	}
	data, err = run(`./node_modules/.bin/vitest run --no-cache commitkin.spec.ts >&2
 cat /tmp/observations.json`)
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

func readTypeCheck(output string) (*typeCheck, error) {
	compiler, body, ok := strings.Cut(strings.TrimSpace(output), "\n")
	if !ok || !strings.HasPrefix(compiler, "Version ") {
		return nil, errors.New("missing TypeScript version")
	}
	result := &typeCheck{Compiler: compiler}
	if body == "exit 0" {
		return result, nil
	}
	diagnostics, code, ok := strings.Cut(body, "\nexit ")
	if !ok || (code != "1" && code != "2") || !strings.Contains(diagnostics, "error TS") {
		return nil, errors.New("unexpected TypeScript output")
	}
	result.Diagnostics = diagnostics
	return result, nil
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
	if baseline != nil && len(m.Failures) == 0 && (!slices.Equal(m.Passed, baseline.Passed) || m.Skipped != baseline.Skipped) {
		m.Review = append(m.Review, "original test identities or skip counts changed")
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
