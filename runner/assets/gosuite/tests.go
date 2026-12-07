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
	"sort"
	"strings"
)

type selection struct{ tests, build, packages []string }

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
	ImportPath, ForTest, Dir                           string
	Deps, GoFiles, CgoFiles, TestGoFiles, XTestGoFiles []string
	DepOnly                                            bool
	Module                                             *selectedModule
}

type coverage struct {
	roots  map[string]bool
	builds map[string]pkg
}

func (s selection) eligible(target string) (coverage, error) {
	c := coverage{roots: map[string]bool{}, builds: map[string]pkg{}}
	args := append([]string{"go", "list", "-mod=readonly", "-deps", "-test", "-json=ImportPath,ForTest,Dir,Deps,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,DepOnly,Module"}, s.build...)
	data, err := command(append(args, s.packages...)...)
	if err != nil {
		return c, err
	}
	targets := map[string]bool{}
	modules := map[string]pkg{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			return c, err
		}
		if p.Module == nil {
			continue
		}
		if p.Module.Main {
			modules[p.ImportPath] = p
		}
		if p.Module.Path == target {
			targets[p.ImportPath] = true
		}
	}
	for id, p := range modules {
		root := p
		if p.ForTest != "" {
			root = modules[p.ForTest]
		}
		for _, dep := range p.Deps {
			if !targets[dep] {
				continue
			}
			c.builds[id] = root
			if root.ImportPath != "" && !root.DepOnly {
				c.roots[root.ImportPath] = true
			}
			break
		}
	}
	if len(c.roots) == 0 {
		return c, errors.New("selected downstream packages do not import the target module")
	}
	return c, nil
}

type event struct{ Action, ImportPath, Package, Test, Output, FailedBuild string }
type results struct {
	Passed   int
	Failures []string
}

var diagnostic = regexp.MustCompile(`^(.+\.go):[0-9]+:[0-9]+: .+$`)

// Panic traces carry goroutine IDs, wait durations, and addresses that differ between runs of
// the same failure. Files, lines, functions, and the panic message stay in the signature.
var (
	goroutineID = regexp.MustCompile(`\bgoroutine [0-9]+( \[[^,\]]+)(, [^\]]+)?\]`)
	creatorID   = regexp.MustCompile(`\bin goroutine [0-9]+\b`)
	address     = regexp.MustCompile(`\b0x[0-9a-f]+\??`)
)

func stableOutput(line string) string {
	line = goroutineID.ReplaceAllString(line, "goroutine$1]")
	line = creatorID.ReplaceAllString(line, "in goroutine")
	return address.ReplaceAllString(line, "0x?")
}

//go:embed compiler.sh
var compilerWrapper []byte

func (s selection) compilerFailure(p pkg, lines []string) (string, error) {
	// vet also emits build-fail events. Require the compiler itself to reproduce a
	// source diagnostic in this downstream package with the same build flags.
	dir, err := os.MkdirTemp("", "commitkin-compiler-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	wrapper := filepath.Join(dir, "tool")
	if err := os.WriteFile(wrapper, compilerWrapper, 0700); err != nil {
		return "", err
	}
	args := append([]string{"test", "-mod=readonly", "-c", "-vet=off", "-toolexec=" + wrapper, "-o", filepath.Join(dir, "test")}, s.build...)
	cmd := exec.Command("go", append(args, p.ImportPath)...)
	cmd.Env = append(os.Environ(), "COMMITKIN_COMPILER_DIR="+dir)
	if err := cmd.Run(); err == nil {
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
	for _, group := range [][]string{p.GoFiles, p.CgoFiles, p.TestGoFiles, p.XTestGoFiles} {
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
	return "Downstream build failed · " + p.ImportPath + " · " + strings.Join(messages, " | "), nil
}

func (s selection) run(eligible coverage) (results, error) {
	args := append([]string{"test", "-mod=readonly", "-json", "-count=1"}, s.tests...)
	cmd := exec.Command("go", append(args, s.packages...)...)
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
	passed := map[string]bool{}
	timedOut := false
	var report results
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
		case "pass":
			passed[id] = true
		case "fail":
			failing[e.Package] = append(failing[e.Package], strings.TrimSpace(id+" "+strings.Join(logs[id], " ")))
		}
	}
	err = cmd.Wait()
	if timedOut {
		return results{}, errors.New("go test timed out")
	}
	for test := range passed {
		if !parents[test] {
			report.Passed++
		}
	}
	if err == nil {
		return report, nil
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 1 || len(packageFailures) == 0 {
		return results{}, fmt.Errorf("go test did not complete: %w", err)
	}
	for name, build := range packageFailures {
		if !eligible.roots[name] {
			return results{}, fmt.Errorf("failure outside selected target coverage: %s", name)
		}
		if p, ok := eligible.builds[build]; ok && failedBuild[build] {
			cause, err := s.compilerFailure(p, buildLogs[build])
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
		record, err := install(target)
		if err != nil {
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
