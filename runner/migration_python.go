package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

//go:embed assets/migration.py
var pythonMigrationScript []byte

const pythonLock = "requirements.txt"

func (pythonMigration) config() migrationConfig {
	return migrationConfig{
		framework: "pytest", image: "python:3.13-slim-bookworm", lock: pythonLock,
		manifests: []string{pythonLock}, volume: "/opt/commitkin",
		probe: "workflow.py", frozenProbe: "probe.py", testProbe: "commitkin_probe.py",
		probeCommand: "python -I -B /opt/commitkin/migration.py probe commitkin_probe.py >&2\ncat /tmp/observations.json",
	}
}

const distributionName = `[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?`
const pythonRelease = `[0-9]+(?:\.[0-9]+)*(?:(?:a|b|rc)[0-9]+)?(?:\.post[0-9]+)?(?:\.dev[0-9]+)?`

var pythonPackage = regexp.MustCompile("^" + distributionName + "$")
var pythonVersion = regexp.MustCompile("^" + pythonRelease + "$")
var pythonSeparators = regexp.MustCompile(`[-_.]+`)
var requirement = regexp.MustCompile(`^(` + distributionName + `)\s*==\s*(` + pythonRelease + `)((?:\s+--hash=sha256:[a-fA-F0-9]{64})+)$`)
var continuedLine = regexp.MustCompile(`\\\r?\n`)

func distributionKey(name string) string {
	return pythonSeparators.ReplaceAllString(strings.ToLower(name), "-")
}

func (pythonMigration) validTarget(s migrationScenario) bool {
	if s.Prisma || s.Typecheck || s.Vitest != nil || !pythonPackage.MatchString(s.Package) || !pythonVersion.MatchString(s.To) {
		return false
	}
	for _, name := range s.Companions {
		if !pythonPackage.MatchString(name) {
			return false
		}
	}
	for _, path := range s.Pytest {
		if !strings.HasSuffix(path, ".py") {
			return false
		}
	}
	return true
}

func (pythonMigration) discover(name string) bool {
	return strings.HasSuffix(name, "_test.py") || strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py")
}

func (a pythonMigration) protected(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	switch name {
	case "pyproject.toml", "setup.py", "setup.cfg", "conftest.py", "pytest.ini", ".pytest.ini", "pytest.toml", ".pytest.toml", "tox.ini", "uv.lock", "pipfile", "pipfile.lock", "poetry.lock":
		return true
	}
	return a.discover(name) || strings.HasPrefix(name, "requirements")
}

// The preview accepts one unconditional, hash-pinned registry release per name.
// A conditional lock needs marker evaluation before we can approve a transition.
func pythonPins(t tree, name string) (map[string]migrationPin, error) {
	pins := map[string]migrationPin{}
	for line := range strings.Lines(continuedLine.ReplaceAllString(string(t[pythonLock]), " ")) {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		match := requirement.FindStringSubmatch(line)
		if match == nil {
			return nil, errors.New("expected exact registry releases with SHA-256 hashes in requirements.txt")
		}
		key := distributionKey(match[1])
		if _, ok := pins[key]; ok {
			return nil, fmt.Errorf("duplicate requirement %s", key)
		}
		hashes := strings.Fields(strings.ToLower(match[3]))
		for i, h := range hashes {
			hashes[i] = strings.TrimPrefix(h, "--hash=")
		}
		slices.Sort(hashes)
		pins[key] = migrationPin{match[2], hashes}
	}
	for _, key := range []string{distributionKey(name), "pytest"} {
		if _, ok := pins[key]; !ok {
			return nil, fmt.Errorf("missing pinned %s in requirements.txt", key)
		}
	}
	return pins, nil
}

func (pythonMigration) pin(t tree, name string) (migrationPin, error) {
	pins, err := pythonPins(t, name)
	return pins[distributionKey(name)], err
}

func (pythonMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	before, err := pythonPins(base, s.Package)
	if err != nil {
		return nil, err
	}
	after, err := pythonPins(target, s.Package)
	if err != nil {
		return nil, err
	}
	key := distributionKey(s.Package)
	if before[key].version == s.To || after[key].version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s==%s", key, s.To)
	}
	approved := map[string]bool{key: true}
	for _, name := range s.Companions {
		approved[distributionKey(name)] = true
	}
	all := maps.Clone(before)
	maps.Copy(all, after)
	var changes []string
	for _, name := range slices.Sorted(maps.Keys(all)) {
		a, b := before[name], after[name]
		if a.version == b.version && slices.Equal(a.hashes, b.hashes) {
			continue
		}
		if !approved[name] {
			return nil, fmt.Errorf("unapproved requirement change for %s", name)
		}
		changes = append(changes, fmt.Sprintf("%s: %s → %s", name, a.version, b.version))
	}
	return changes, nil
}

func (pythonMigration) setup(s migrationScenario, t tree, _ migrationPin) (tree, []string) {
	files := tree{pythonLock: t[pythonLock], "suite.py": PythonSuite, "migration.py": pythonMigrationScript}
	return files, []string{`cp suite.py migration.py /opt/commitkin/
python -I -B /opt/commitkin/migration.py install "$@"`, "prepare", distributionKey(s.Package)}
}

func (pythonMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(`python -I -B /opt/commitkin/migration.py suite "$@"`, s.Pytest...)
	if err != nil {
		return err
	}
	var result struct {
		Passed, Failures []string
		Skipped          int
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("missing pytest evidence: %w", err)
	}
	if len(result.Passed)+len(result.Failures) == 0 || result.Skipped < 0 {
		return errors.New("empty or inconsistent pytest evidence")
	}
	m.Passed, m.Failures, m.Skipped = result.Passed, result.Failures, result.Skipped
	slices.Sort(m.Passed)
	return nil
}
