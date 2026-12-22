package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const manifestFile = "package.json"
const lockFile = "package-lock.json"
const shrinkwrapFile = "npm-shrinkwrap.json"

//go:embed assets/migration.mjs
var migrationInstaller []byte

func (npmMigration) config() migrationConfig {
	return migrationConfig{
		framework: "vitest", image: "node:24-bookworm", lock: lockFile, conflictingLock: shrinkwrapFile,
		manifests: []string{manifestFile, lockFile},
		probe:     "workflow.spec.ts", frozenProbe: "probe.ts", testProbe: "commitkin.spec.ts",
		volume: "/work/node_modules", mounts: []string{"--tmpfs", "/work/node_modules/.vite:rw", "--tmpfs", "/work/node_modules/.vite-temp:rw"},
		probeCommand: "./node_modules/.bin/vitest run --no-cache commitkin.spec.ts >&2\ncat /tmp/observations.json",
	}
}

func (npmMigration) validTarget(s migrationScenario) bool {
	return npmPackageName.MatchString(s.Package) && exactNpmVersion.MatchString(s.To)
}

func (npmMigration) discover(name string) bool {
	return strings.HasSuffix(name, ".spec.ts") || strings.HasSuffix(name, ".test.ts")
}

func (npmMigration) protected(path string) bool {
	return path == "prisma/schema.prisma" || path == shrinkwrapFile
}

func (npmMigration) pin(t tree, name string) (migrationPin, error) {
	graph, err := locked(t, name)
	if err != nil {
		return migrationPin{}, err
	}
	entry := graph["node_modules/"+name]
	return migrationPin{entry.Version, []string{entry.Integrity}}, nil
}

func (npmMigration) setup(s migrationScenario, t tree, v migrationPin) (tree, []string) {
	files := tree{manifestFile: t[manifestFile], lockFile: t[lockFile], "install.mjs": regularFile(migrationInstaller)}
	if s.Prisma {
		files["prisma/schema.prisma"] = t["prisma/schema.prisma"]
	}
	return files, []string{`npm ci --include=dev --ignore-scripts --no-audit --no-fund --fetch-retries=1 >&2
   mkdir -p node_modules/.vite node_modules/.vite-temp
   node install.mjs "$@"`, "prepare", s.Package, v.version, strconv.FormatBool(s.Prisma)}
}

func (npmMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(`code=0
 ./node_modules/.bin/vitest run --no-cache --reporter=json --outputFile=/tmp/tests.json "$@" >&2 || code=$?
 test "$code" -le 1
 node -e 'const r=require("/tmp/tests.json"); if(r.success !== (process.argv[1] === "0")) process.exit(2); console.log(JSON.stringify(r))' "$code"`, s.Vitest...)
	if err == nil {
		err = m.recordSuite(data, s.Vitest...)
	}
	if err != nil {
		return err
	}
	if s.Typecheck {
		data, err = run(`./node_modules/.bin/tsc --version
code=0
./node_modules/.bin/tsc --noEmit --incremental false --pretty false || code=$?
echo "exit $code"`)
		if err == nil {
			m.Types, err = readTypeCheck(string(data))
		}
		if err != nil {
			return fmt.Errorf("type check did not complete: %w", err)
		}
	}

	return nil
}

var npmPackageName = regexp.MustCompile(`^(@[a-z0-9_.-]+/)?[a-z0-9_][a-z0-9_.-]*$`)
var exactNpmVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[A-Za-z0-9.-]+)?$`)

type npmEntry struct {
	Name, Version, Resolved, Integrity string
	Link, InBundle                     bool
}

func locked(t tree, name string) (map[string]npmEntry, error) {
	if _, ok := t[shrinkwrapFile]; ok {
		return nil, errors.New("npm-shrinkwrap.json can override the reviewed package-lock.json")
	}
	var lock struct {
		LockfileVersion int
		Packages        map[string]npmEntry
	}
	var pkg struct {
		Workspaces                    any
		Dependencies, DevDependencies map[string]string
	}
	if json.Unmarshal(t[manifestFile].data, &pkg) != nil || json.Unmarshal(t[lockFile].data, &lock) != nil || pkg.Workspaces != nil || lock.LockfileVersion < 2 || lock.LockfileVersion > 3 || pkg.Dependencies[name]+pkg.DevDependencies[name] == "" {
		return nil, errors.New("expected a direct dependency in a standalone npm application with a v2/v3 lock")
	}
	key := "node_modules/" + name
	for path, e := range lock.Packages {
		if path == "" {
			continue
		}
		if !fs.ValidPath(path) || !strings.HasPrefix(path, "node_modules/") || e.Link || (e.Resolved != "" && !strings.HasPrefix(e.Resolved, "https://registry.npmjs.org/")) || !e.InBundle && (e.Resolved == "" || e.Integrity == "") {
			return nil, fmt.Errorf("unverified npm source: %s", path)
		}
		if path != key && (strings.HasSuffix(path, "/"+key) || e.Name == name) {
			return nil, fmt.Errorf("duplicate or aliased %s", name)
		}
	}
	e := lock.Packages[key]
	if e.Version == "" || e.InBundle || e.Name != "" && e.Name != name || !strings.HasPrefix(e.Resolved, "https://registry.npmjs.org/"+name+"/-/") {
		return nil, fmt.Errorf("missing ordinary npm registry copy of %s", name)
	}
	return lock.Packages, nil
}

func (npmMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	a, err := locked(base, s.Package)
	if err != nil {
		return nil, err
	}
	b, err := locked(target, s.Package)
	if err != nil {
		return nil, err
	}
	key := "node_modules/" + s.Package
	if a[key].Version == s.To || b[key].Version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s@%s", s.Package, s.To)
	}
	// Only the reviewed pair of manifests can supply the transition. No agent-generated
	// dependency graph is ever installed.
	normalized := func(t tree) map[string]any {
		var obj map[string]any
		json.Unmarshal(t[manifestFile].data, &obj)
		for _, section := range []string{"dependencies", "devDependencies"} {
			deps, _ := obj[section].(map[string]any)
			delete(deps, s.Package)
			for _, n := range s.Companions {
				delete(deps, n)
			}
		}
		return obj
	}
	direct := normalized(base)
	if !reflect.DeepEqual(direct, normalized(target)) {
		return nil, errors.New("target changed scripts, metadata or unapproved direct dependencies")
	}
	for _, section := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
		deps, _ := direct[section].(map[string]any)
		for name := range deps {
			path := "node_modules/" + name
			if a[path] != b[path] {
				return nil, fmt.Errorf("target changed the locked copy of unrelated direct dependency %s", name)
			}
		}
	}
	var changes []string
	keys := maps.Clone(a)
	maps.Copy(keys, b)
	for _, p := range slices.Sorted(maps.Keys(keys)) {
		if p != "" && a[p] != b[p] {
			changes = append(changes, fmt.Sprintf("%s: %s → %s", p, a[p].Version, b[p].Version))
		}
	}
	return changes, nil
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
