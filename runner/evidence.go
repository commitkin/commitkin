package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type attempt struct {
	SelectedVersion string `json:"selected_version,omitempty"`
	Artifact        string `json:"artifact"`
	Installed       string `json:"installed"`
	Dependencies    string `json:"dependencies"`
	Status          string `json:"status"`
	Failure         string `json:"failure,omitempty"`
}

type evidence struct {
	Base      []attempt `json:"base"`
	Candidate []attempt `json:"candidate"`
	Seconds   int       `json:"seconds"`
	Error     string    `json:"error,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}

var (
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ansi           = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	rspecSummary   = regexp.MustCompile(`(?m)^\s*(\d+) examples?, (\d+) failures?(?:, (\d+) pending)?\s*$`)
	outsideSummary = regexp.MustCompile(`(?m)^0 examples, 0 failures, ([1-9]\d*) errors? occurred outside of examples[ \t]*$`)
	loadHeader     = regexp.MustCompile(`(?m)^An error occurred while loading \./[^\n]+\.rb\.$`)
	// Runtime and service errors can also abort spec loading. Only recognize Ruby
	// diagnostics that identify a missing constant or method in the loaded code.
	loadDiagnostic = regexp.MustCompile(loadHeader.String() + `\nFailure/Error: [^\n]+\n\n(?:NameError:\n  uninitialized constant [^\n]+|NoMethodError:\n  undefined method [^\n]+)(?:\n  [^\n]*)*\n# `)
	miniSummary    = regexp.MustCompile(`(?m)^\s*(\d+) runs?, \d+ assertions?, (\d+) failures?, (\d+) errors?, (\d+) skips?\s*$`)
	numbered       = regexp.MustCompile(`^\s*\d+\) (.*)$`)
	railsTestName  = regexp.MustCompile(`^[^\s#]+#[^:]+(?: \[[^\n]+:\d+\])?:$`)
)

func count(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func testResult(log string, code int, digest string) (attempt, error) {
	var result attempt
	setup, tests, ok := strings.Cut(ansi.ReplaceAllString(log, ""), "COMMITKIN_TEST_START\n")
	if !ok {
		return result, fail("setup_failed", errors.New("bundle or test setup failed"))
	}
	var markers []string
	for _, line := range strings.Split(setup, "\n") {
		if s, ok := strings.CutPrefix(line, "COMMITKIN_BUNDLE "); ok {
			markers = append(markers, s)
		}
	}
	if len(markers) != 1 || json.Unmarshal([]byte(markers[0]), &result) != nil || result.Installed != digest || result.Artifact != digest || !digestPattern.MatchString(result.Dependencies) {
		return attempt{}, fail("package_unverified", errors.New("installed bundle or artifact could not be verified"))
	}
	if summaries := outsideSummary.FindAllStringSubmatchIndex(tests, 2); len(summaries) > 0 {
		if code != 1 || len(summaries) != 1 || rspecSummary.MatchString(tests) || miniSummary.MatchString(tests) {
			return attempt{}, fail("unrecognized_output", errors.New("inconsistent RSpec load error report"))
		}
		summary := summaries[0]
		return rspecLoadResult(result, tests[:summary[0]], count(tests[summary[2]:summary[3]]))
	}
	passed, failed := false, false
	for _, m := range rspecSummary.FindAllStringSubmatch(tests, -1) {
		passed = passed || count(m[2]) == 0 && count(m[1]) > count(m[3])
		failed = failed || count(m[2]) > 0
	}
	for _, m := range miniSummary.FindAllStringSubmatch(tests, -1) {
		passed = passed || count(m[2])+count(m[3]) == 0 && count(m[1]) > count(m[4])
		failed = failed || count(m[2])+count(m[3]) > 0
	}
	if code == 0 && passed && !failed {
		result.Status = "pass"
		return result, nil
	}
	if code != 1 || !failed {
		return attempt{}, fail("unrecognized_output", errors.New("test command did not produce a recognized nonempty result"))
	}
	var failures []string
	var block []string
	flush := func() {
		if len(block) > 0 {
			failures = append(failures, strings.Join(strings.Fields(strings.Join(block, " ")), " "))
			block = nil
		}
	}
	lines := strings.Split(tests, "\n")
	for i, line := range lines {
		if (line == "Failure:" || line == "Error:") && i+1 < len(lines) && railsTestName.MatchString(lines[i+1]) {
			flush()
			block = []string{line}
			continue
		}
		if m := numbered.FindStringSubmatch(line); m != nil {
			flush()
			block = []string{m[1]}
			continue
		}
		if len(block) == 0 {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "# ") || strings.HasPrefix(line, "bin/rails test ") || strings.HasPrefix(line, "Finished in") || miniSummary.MatchString(line) || rspecSummary.MatchString(line) {
			flush()
			continue
		}
		block = append(block, line)
	}
	flush()
	if len(failures) == 0 {
		return attempt{}, fail("unrecognized_output", errors.New("test failure could not be identified"))
	}
	return failedAttempt(result, failures), nil
}

func rspecLoadResult(result attempt, output string, expected int) (attempt, error) {
	blocks := loadDiagnostic.FindAllString(output, -1)
	if len(blocks) != expected || len(loadHeader.FindAllStringIndex(output, -1)) != expected {
		return attempt{}, fail("unrecognized_output", errors.New("RSpec load errors could not all be identified"))
	}
	for i, block := range blocks {
		blocks[i] = strings.Join(strings.Fields(strings.TrimSuffix(block, "\n# ")), " ")
	}
	return failedAttempt(result, blocks), nil
}

func failedAttempt(result attempt, failures []string) attempt {
	sort.Strings(failures)
	signature := strings.Join(failures, " | ")
	chars := []rune(signature)
	if len(chars) > 900 {
		chars = chars[:900]
	}
	result.Failure = fmt.Sprintf("%s [%x]", string(chars), sha256.Sum256([]byte(signature)))
	result.Status = "fail"
	return result
}

func (e evidence) verdict() (string, string) {
	sides := [][]attempt{e.Base, e.Candidate}
	for _, side := range sides {
		if len(side) < 1 || len(side) > 2 {
			return "incomplete", "setup_error"
		}
		for _, a := range side {
			pass := a.Status == "pass" && a.Failure == ""
			fail := a.Status == "fail" && strings.TrimSpace(a.Failure) != ""
			if !(pass || fail) || !digestPattern.MatchString(a.Artifact) || a.Installed != a.Artifact || a.Artifact != side[0].Artifact || !digestPattern.MatchString(a.Dependencies) {
				return "incomplete", "setup_error"
			}
		}
	}
	for _, side := range sides {
		for _, a := range side {
			if a.Dependencies != e.Base[0].Dependencies {
				return "incomplete", "dependencies_changed"
			}
		}
	}
	for _, side := range sides {
		if side[0].Status == "fail" && len(side) == 1 {
			return "incomplete", "missing_retry"
		}
	}
	for _, side := range sides {
		if len(side) == 2 && (side[0].Status != "fail" || side[1].Status != "fail" || side[0].Failure != side[1].Failure) {
			return "flaky", "unstable_failure"
		}
	}
	base, candidate := e.Base[0].Failure, e.Candidate[0].Failure
	if base != "" && candidate != "" && base != candidate {
		return "incomplete", "changed_failure"
	}
	if base != "" {
		return "baseline_failure", "parent_failed"
	}
	if candidate != "" {
		return "regression", "candidate_failed"
	}
	return "pass", ""
}
