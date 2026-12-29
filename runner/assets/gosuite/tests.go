package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/module"
)

type selection struct {
	tests, build, packages, priorityPackages []string
	base                                     baseline
	targetDir                                string
}

var packagePattern = regexp.MustCompile(`^(\.|\./[\w./~-]+|[\w][\w./~-]*)$`)

func testSelection(args []string) (selection, error) {
	var s selection
	invalid := errors.New("select packages with go test and supported test flags")
	if len(args) < 2 || args[0] != "go" || args[1] != "test" {
		return s, invalid
	}
	for i := 2; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if !packagePattern.MatchString(arg) || strings.Contains("/"+arg+"/", "/../") || arg == "all" || arg == "std" || arg == "cmd" {
				return s, invalid
			}
			s.packages = append(s.packages, arg)
			continue
		}
		key, value, has := strings.Cut(arg, "=")
		switch key {
		case "-race", "-short", "-v":
			if has && value != "true" && value != "false" {
				return s, invalid
			}
		case "-run", "-tags", "-timeout":
			if !has {
				i++
				if i >= len(args) {
					return s, invalid
				}
				value = args[i]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return s, invalid
			}
			arg = key + "=" + value
		default:
			return s, invalid
		}
		s.tests = append(s.tests, arg)
		if key == "-tags" || key == "-race" {
			s.build = append(s.build, arg)
		}
	}
	if len(s.packages) == 0 {
		s.packages = []string{"."}
	}
	return s, nil
}

type pkg struct {
	ImportPath, ForTest, Dir                string
	Match, Imports, Deps, GoFiles, CgoFiles []string
	DepOnly, Incomplete                     bool
	Module                                  *selectedModule
	Error                                   *loadError
	DepsErrors                              []loadError
}

type coverage struct {
	target   string
	roots    map[string]bool
	builds   map[string]pkg
	packages map[string]pkg
	removed  *removal
}

func (s selection) eligible(target string) (coverage, error) {
	c := coverage{target: target, roots: map[string]bool{}, builds: map[string]pkg{}, packages: map[string]pkg{}}
	args := append([]string{"go", "list", "-mod=readonly", "-deps", "-test", "-json=ImportPath,ForTest,Dir,Match,Imports,Deps,GoFiles,CgoFiles,DepOnly,Module,Error,DepsErrors,Incomplete"}, s.build...)
	data, err := command(append(args, s.packages...)...)
	probing := err != nil
	if probing {
		var exit *exec.ExitError
		if len(s.base.Imports) == 0 || !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return c, err
		}
		// Request structured loader errors only after the normal preflight failed.
		data, err = command(append(append(args, "-e"), s.packages...)...)
		if err != nil {
			return c, err
		}
	}
	targets := map[string]bool{}

	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			return c, err
		}
		if !probing && (p.Incomplete || p.Error != nil || len(p.DepsErrors) > 0) {
			return c, errors.New("incomplete Go package selection")
		}
		c.packages[p.ImportPath] = p
		if p.Module != nil && p.Module.Path == target {
			targets[p.ImportPath] = true
		}
	}
	if probing {
		err := s.confirmRemoval(&c)
		return c, err
	}
	for id, p := range c.packages {
		if p.Module == nil || targets[id] || !slices.ContainsFunc(p.Deps, func(dep string) bool { return targets[dep] }) {
			continue
		}
		if !p.Module.Main {
			if p.pinned() {
				c.builds[id] = p
			}
			continue
		}
		c.builds[id] = p
		root := p
		if p.ForTest != "" {
			root = c.packages[p.ForTest]
		}
		if len(root.Match) > 0 && !root.DepOnly && root.Module != nil && root.Module.Main {
			c.roots[root.ImportPath] = true
		}
	}
	if len(c.roots) == 0 {
		return c, errors.New("selected downstream packages do not import the target module")
	}
	return c, nil
}

// Only the original versioned cache entry covered by mod verify and the graph fingerprint qualifies.
func (p pkg) pinned() bool {
	m := p.Module
	if m.Replace != nil || m.Version == "" || m.Sum == "" || m.GoModSum == "" {
		return false
	}
	path, err := module.EscapePath(m.Path)
	version, versionErr := module.EscapeVersion(m.Version)
	cache := os.Getenv("GOMODCACHE")
	if err != nil || versionErr != nil || cache == "" || m.Dir != filepath.Join(cache, path+"@"+version) {
		return false
	}
	id, _, _ := strings.Cut(p.ImportPath, " ")
	rel := strings.TrimPrefix(id, m.Path+"/")
	return id == m.Path && p.Dir == m.Dir || rel != id && filepath.IsLocal(rel) && p.Dir == filepath.Join(m.Dir, rel)
}

func (c coverage) build(root, id string) (pkg, bool) {
	p, ok := c.builds[id]
	if !ok || p.ForTest != "" && p.ForTest != root {
		return pkg{}, false
	}
	// Go's test binary lists the exact build IDs, including test-specific variants.
	binary, ok := c.packages[root+".test"]
	if !ok {
		binary = c.packages[root]
	}
	return p, id == binary.ImportPath || slices.Contains(binary.Deps, id)
}

type event struct{ Action, ImportPath, Package, Test, Output, FailedBuild string }
type results struct {
	Baseline  *baseline `json:",omitempty"`
	Passed    int
	passedIDs []string
	skipped   int
	Failures  []string
}

var diagnostic = regexp.MustCompile(`^(.+\.go):[0-9]+:[0-9]+: .+$`)

// Failure output can carry per-run goroutine IDs, wait durations, heap addresses, wall-clock
// timestamps, and measured durations. Normalize those dynamic tokens conservatively so repeat
// runs of the same failure match while assertion values, files, lines, and messages stay distinct.
var (
	goroutineID = regexp.MustCompile(`\bgoroutine [0-9]+( \[[^,\]]+)(, [^\]]+)?\]`)
	creatorID   = regexp.MustCompile(`\bin goroutine [0-9]+\b`)
	address     = regexp.MustCompile(`\b0x[0-9a-f]+\??`)

	// Go time.Time.String() with a monotonic suffix (e.g. "2026-12-28 20:15:01.123 +0000 UTC m=+0.001234567").
	goTimeMonotonic = regexp.MustCompile(`\b[0-9]{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12][0-9]|3[01]) (?:[01][0-9]|2[0-3]):[0-5][0-9]:(?:[0-5][0-9]|60)(?:\.[0-9]+)? [+-](?:[01][0-9]|2[0-3])[0-5][0-9] [^\s]+ m=[+-][0-9]+\.[0-9]+\b`)
	// RFC3339 / ISO-8601 and space-separated YYYY-MM-DD HH:MM:SS(.fff...) timestamps.
	// Only consume unambiguous trailing zone names (UTC, GMT, Local, or numeric fixed offsets) so
	// log levels like ERROR or WARN after an offset stay intact.
	isoTimestamp = regexp.MustCompile(`\b[0-9]{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12][0-9]|3[01])[Tt ](?:[01][0-9]|2[0-3]):[0-5][0-9]:(?:[0-5][0-9]|60)(?:\.[0-9]+)?(?:[Zz]| ?[+-](?:[01][0-9]|2[0-3]):?[0-5][0-9](?: (?:UTC|GMT|Local|[+-][0-9]{4}))?)?\b`)
	// Standard Go log timestamps (YYYY/MM/DD HH:MM:SS(.ffffff)).
	goLogTimestamp = regexp.MustCompile(`\b[0-9]{4}/(?:0[1-9]|1[0-2])/(?:0[1-9]|[12][0-9]|3[01]) (?:[01][0-9]|2[0-3]):[0-5][0-9]:(?:[0-5][0-9]|60)(?:\.[0-9]+)?\b`)
	// HTTP Date / RFC1123 timestamps (e.g. "Mon, 28 Dec 2026 20:15:01 GMT").
	rfc1123Timestamp = regexp.MustCompile(`\b(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun), (?:0[1-9]|[12][0-9]|3[01]) (?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) [0-9]{4} (?:[01][0-9]|2[0-3]):[0-5][0-9]:(?:[0-5][0-9]|60) (?:GMT|UTC|[+-](?:[01][0-9]|2[0-3])[0-5][0-9])\b`)
	// Standalone Go monotonic clock readings always emit 9 fractional digits.
	monotonicReading = regexp.MustCompile(`\bm=[+-][0-9]+\.[0-9]{9}\b`)
	// Epoch ms/us/ns (13/16/19 digits) and fractional Unix seconds (~2017-2065) are only
	// normalized when bound to an explicit timestamp key so bare numeric assertions, Snowflake
	// IDs, phone numbers, and amounts are never collapsed.
	labeledEpoch = regexp.MustCompile(`(?i)(\b(?:ts|timestamp|epoch(?:_?(?:ms|ns|us|milli|micro|nano))?|unix(?:_?(?:ms|ns|us|milli|micro|nano))?)["']?\s*[:=]\s*(?:\((?:u?int64|float64)\)\s*)?["']?)(?:1[5-9][0-9]{17}|2[0-9]{18}|1[5-9][0-9]{14}|2[0-9]{15}|1[5-9][0-9]{11}|2[0-9]{12}|1[5-9][0-9]{8}\.[0-9]+|2[0-9]{9}\.[0-9]+)\b`)
	// Measured Go durations: compound (1m2.34s), sub-second (123ms, 456µs, 789ns), and fractional
	// seconds (0.12s, 1.234s). Bare integer seconds like 500s or 1990s stay untouched except when
	// parenthesized as a timing suffix like (2s).
	duration     = regexp.MustCompile(`-?(?:(?:[0-9]+h)?[0-9]+m[0-9]+(?:\.[0-9]+)?s|[0-9]+(?:\.[0-9]+)?(?:ns|µs|μs|us|ms)|[0-9]+\.[0-9]+s)`)
	parenSeconds = regexp.MustCompile(`(^|\s)\(-?[0-9]+s\)`)
)

func isIdentifierByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b == '_'
}

func replaceLabeledEpoch(line string) string {
	matches := labeledEpoch.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return line
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		end, prefixEnd := m[1], m[3]
		if end < len(line) && line[end] == '.' && end+1 < len(line) && isIdentifierByte(line[end+1]) {
			continue
		}
		b.WriteString(line[last:prefixEnd])
		b.WriteString("<timestamp>")
		last = end
	}
	if last == 0 {
		return line
	}
	b.WriteString(line[last:])
	return b.String()
}

func replaceDurations(line string) string {
	matches := duration.FindAllStringIndex(line, -1)
	if len(matches) == 0 {
		return line
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if start > 0 {
			prev := line[start-1]
			if isIdentifierByte(prev) || prev == '.' || prev == '-' {
				continue
			}
		}
		if end < len(line) {
			next := line[end]
			if isIdentifierByte(next) || (next == '.' || next == '-') && end+1 < len(line) && isIdentifierByte(line[end+1]) {
				continue
			}
		}
		b.WriteString(line[last:start])
		b.WriteString("<duration>")
		last = end
	}
	if last == 0 {
		return line
	}
	b.WriteString(line[last:])
	return b.String()
}

func stableOutput(line string) string {
	line = goroutineID.ReplaceAllString(line, "goroutine$1]")
	line = creatorID.ReplaceAllString(line, "in goroutine")
	line = address.ReplaceAllString(line, "0x?")
	line = goTimeMonotonic.ReplaceAllString(line, "<timestamp>")
	line = isoTimestamp.ReplaceAllString(line, "<timestamp>")
	line = goLogTimestamp.ReplaceAllString(line, "<timestamp>")
	line = rfc1123Timestamp.ReplaceAllString(line, "<timestamp>")
	line = monotonicReading.ReplaceAllString(line, "m=?")
	line = replaceLabeledEpoch(line)
	line = replaceDurations(line)
	return parenSeconds.ReplaceAllString(line, "$1(<duration>)")
}

//go:embed compiler.sh
var compilerWrapper []byte

func (s selection) compilerFailure(root string, p pkg, lines []string) (string, error) {
	// vet also emits build-fail events. Require the compiler itself to reproduce a
	// source diagnostic in this downstream package with the same build flags.
	// The wrapper needs the same executable storage as Go test binaries.
	dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "commitkin-compiler-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	wrapper := filepath.Join(dir, "tool")
	if err := os.WriteFile(wrapper, compilerWrapper, 0700); err != nil {
		return "", err
	}
	args := append([]string{"test", "-mod=readonly", "-c", "-vet=off", "-toolexec=" + wrapper, "-o", filepath.Join(dir, "test")}, s.build...)
	cmd := exec.Command("go", append(args, root)...)
	cmd.Env = append(os.Environ(), "COMMITKIN_COMPILER_DIR="+dir, "COMMITKIN_BUILD_ID="+p.ImportPath)
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return "", nil
	}
	output, err := os.ReadFile(filepath.Join(dir, "diagnostics"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	files := map[string]bool{}
	for _, group := range [][]string{p.GoFiles, p.CgoFiles} {
		for _, file := range group {
			files[filepath.Join(p.Dir, file)] = true
		}
	}
	confirmed := map[string]bool{}
	for _, line := range strings.Split(string(output), "\n") {
		if m := diagnostic.FindStringSubmatch(line); m != nil {
			path := m[1]
			if !filepath.IsAbs(path) {
				path = filepath.Join(p.Dir, path)
			}
			confirmed[filepath.Clean(path)+line[len(m[1]):]] = true
		}
	}
	var messages []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		m := diagnostic.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		path := m[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if files[path] && confirmed[path+line[len(m[1]):]] {
			messages = append(messages, line)
		}
	}
	if len(messages) == 0 {
		return "", nil
	}
	sort.Strings(messages)
	owner, _, _ := strings.Cut(p.ImportPath, " ")
	if p.Module.Main && p.ForTest != "" {
		owner = p.ForTest
	}
	return "Downstream build failed · " + owner + " · " + strings.Join(messages, " | "), nil
}

// orderedPackages places static-risk prioritized packages ahead of other matched
// packages while preserving every package matched by the original selection.
func (s selection) orderedPackages(eligible coverage) []string {
	if eligible.removed != nil || len(s.priorityPackages) == 0 {
		return s.packages
	}
	matched := map[string]bool{}
	for id, p := range eligible.packages {
		if len(p.Match) > 0 && !p.DepOnly && p.Module != nil && p.Module.Main && p.ForTest == "" {
			matched[id] = true
		}
	}
	if len(matched) <= 1 {
		return s.packages
	}
	ordered := make([]string, 0, len(matched))
	seen := make(map[string]bool, len(matched))
	for _, pkg := range s.priorityPackages {
		if matched[pkg] && !seen[pkg] {
			seen[pkg] = true
			ordered = append(ordered, pkg)
		}
	}
	if len(ordered) == 0 {
		return s.packages
	}
	var roots, rest []string
	for id := range matched {
		if seen[id] {
			continue
		}
		if eligible.roots[id] {
			roots = append(roots, id)
		} else {
			rest = append(rest, id)
		}
	}
	sort.Strings(roots)
	sort.Strings(rest)
	ordered = append(ordered, roots...)
	return append(ordered, rest...)
}

func (s selection) run(eligible coverage) (results, error) {
	args := append([]string{"test", "-mod=readonly", "-json", "-count=1"}, s.tests...)
	base := eligible.baseline(s.targetDir)
	cmd := exec.Command("go", append(args, s.orderedPackages(eligible)...)...)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return results{}, err
	}
	if err = cmd.Start(); err != nil {
		return results{}, err
	}
	logs := map[string][]string{}
	buildLogs := map[string][]string{}
	failedBuild := map[string]bool{}
	packageFailures := map[string]string{}
	failing := map[string][]string{}
	parents := map[string]bool{}
	passed := map[string]string{}
	skipped := map[string]bool{}
	timedOut := false
	var report results
	tested := map[string]bool{}
	named := false
	dec := json.NewDecoder(stdout)
	for dec.More() {
		if dec.InputOffset() > 16<<20 {
			cmd.Process.Kill()
			cmd.Wait()
			return results{}, errors.New("Go test output exceeded 16 MiB")
		}
		var e event
		if err := dec.Decode(&e); err != nil {
			cmd.Process.Kill()
			cmd.Wait()
			return results{}, err
		}
		if strings.HasPrefix(strings.TrimSpace(e.Output), "panic: test timed out after ") {
			timedOut = true
		}
		switch e.Action {
		case "build-output":
			buildLogs[e.ImportPath] = append(buildLogs[e.ImportPath], e.Output)
		case "build-fail":
			failedBuild[e.ImportPath] = true
		}
		if e.Test == "" {
			if e.Action == "fail" {
				packageFailures[e.Package] = e.FailedBuild
			}
			continue
		}
		named = true
		if !eligible.roots[e.Package] {
			continue
		}
		id := e.Package + " " + e.Test
		if parent := strings.LastIndexByte(e.Test, '/'); parent >= 0 {
			parents[e.Package+" "+e.Test[:parent]] = true
		}
		switch e.Action {
		case "output":
			line := strings.TrimSpace(e.Output)
			if line != "" && !strings.HasPrefix(line, "===") && !strings.HasPrefix(line, "---") {
				logs[id] = append(logs[id], stableOutput(line))
			}
		case "skip":
			skipped[id] = true
		case "pass":
			passed[id] = e.Package
		case "fail":
			failing[e.Package] = append(failing[e.Package], strings.TrimSpace(id+" "+strings.Join(logs[id], " ")))
		}
	}
	err = cmd.Wait()
	if timedOut {
		return results{}, errors.New("go test timed out")
	}
	for test, root := range passed {
		if !parents[test] {
			report.Passed++
			report.passedIDs = append(report.passedIDs, test)
			tested[root] = true
		}
	}
	for id := range skipped {
		if !parents[id] {
			report.skipped++
		}
	}
	if err == nil {
		if eligible.removed != nil {
			return results{}, errors.New("package load error did not recur")
		}
		if report.Passed > 0 {
			base.Roots = tested
			report.Baseline = base
		}
		return report, nil
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 1 || len(packageFailures) == 0 {
		return results{}, fmt.Errorf("go test did not complete: %w", err)
	}
	if m := eligible.removed; m != nil {
		expected := []string{"# " + m.Root + "\n", m.Message + "\n"}
		if named || len(packageFailures) != 1 || packageFailures[m.Root] != m.Path ||
			len(failedBuild) != 1 || !failedBuild[m.Path] ||
			len(buildLogs) != 1 || !slices.Equal(buildLogs[m.Path], expected) {
			return results{}, errors.New("unconfirmed package load failure")
		}
		return results{Failures: []string{"Downstream package load failed · " + m.Root + " · " + m.Message}}, nil
	}
	for name, build := range packageFailures {
		if !eligible.roots[name] {
			return results{}, fmt.Errorf("failure outside selected target coverage: %s", name)
		}
		if p, ok := eligible.build(name, build); ok && failedBuild[build] {
			if !p.Module.Main && (!s.base.Roots[name] || len(failedBuild) != 1 || named) {
				return results{}, fmt.Errorf("unconfirmed dependency build in %s", name)
			}
			cause, err := s.compilerFailure(name, p, buildLogs[build])
			if err != nil {
				return results{}, err
			}
			if cause != "" {
				report.Failures = append(report.Failures, cause)
				continue
			}
		} else if build == "" && len(failing[name]) > 0 {
			report.Failures = append(report.Failures, failing[name]...)
			continue
		}
		return results{}, fmt.Errorf("unconfirmed failure in %s", name)
	}
	return report, nil
}

func execute() (int, error) {
	mode := os.Args[1]
	switch mode {
	case "migration-install":
		return 0, migrationInstall(os.Args[2])
	case "migration-probe":
		return 0, migrationProbe()
	case "migration-test":
		return 0, migrationTest(os.Args[2], os.Args[3:])
	case "prepare":
		return 0, prepare()
	case "build":
		return 0, build(os.Args[3])
	case "test":
		target := os.Args[3]
		var args []string
		if err := json.Unmarshal([]byte(os.Getenv("COMMITKIN_COMMAND")), &args); err != nil {
			return 2, err
		}
		s, err := testSelection(args)
		if err != nil {
			return 2, err
		}
		if rawPriority := os.Getenv("COMMITKIN_GO_PRIORITY_PACKAGES"); rawPriority != "" {
			var prioritized []string
			if json.Unmarshal([]byte(rawPriority), &prioritized) == nil {
				s.priorityPackages = prioritized
			}
		}
		record, err := install(target)
		if err != nil {
			return 2, err
		}
		s.targetDir = targetDir
		if err := s.useBaseline(record); err != nil {
			return 2, err
		}
		eligible, err := s.eligible(target)
		if err != nil {
			return 2, err
		}
		b, err := json.Marshal(record)
		if err != nil {
			return 2, err
		}
		fmt.Printf("COMMITKIN_PACKAGE %s\nCOMMITKIN_TEST_START\n", b)
		results, err := s.run(eligible)
		if err != nil {
			return 2, err
		}
		if results.Baseline != nil {
			results.Baseline.Version = record["selected_version"]
			results.Baseline.Dependencies = record["dependencies"]
		}
		b, err = json.Marshal(results)
		if err != nil {
			return 2, err
		}
		fmt.Printf("COMMITKIN_RESULTS %s\n", b)
		if len(results.Failures) > 0 {
			return 1, nil
		}
		return 0, nil
	default:
		return 2, errors.New("unknown suite operation")
	}
}

func main() {
	code, err := execute()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(code)
}
