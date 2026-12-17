package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type attempt struct {
	Locations        []string `json:"locations,omitempty"`
	Tests            int      `json:"tests,omitempty"`
	Assertions       int      `json:"assertions,omitempty"`
	Skipped          int      `json:"skipped,omitempty"`
	SelectedVersion  string   `json:"selected_version,omitempty"`
	Artifact         string   `json:"artifact,omitempty"`
	Installed        string   `json:"installed,omitempty"`
	Dependencies     string   `json:"dependencies,omitempty"`
	DependencySchema string   `json:"dependency_schema,omitempty"`
	Status           string   `json:"status"`
	Failure          string   `json:"failure,omitempty"`
}

type environment struct {
	Image            string `json:"image"`
	ImageConfig      string `json:"image_config,omitempty"`
	PreparedImage    string `json:"prepared_image,omitempty"`
	PreparedConfig   string `json:"prepared_config,omitempty"`
	PreparedPlatform string `json:"prepared_platform,omitempty"`
	Postgres         string `json:"postgres,omitempty"`
	PostgresConfig   string `json:"postgres_config,omitempty"`
	PostgresPlatform string `json:"postgres_platform,omitempty"`
	Platform         string `json:"platform,omitempty"`
}

func (e *environment) comparable() bool {
	if e == nil || !imageDigest.MatchString(e.Image) || !imageDigest.MatchString(e.ImageConfig) || !platformName.MatchString(e.Platform) {
		return false
	}
	if e.Postgres == "" {
		return e.PostgresConfig == "" && e.PostgresPlatform == ""
	}
	return imageDigest.MatchString(e.Postgres) && imageDigest.MatchString(e.PostgresConfig) && platformName.MatchString(e.PostgresPlatform)
}

func (e *environment) difference(local *environment) string {
	switch {
	case !e.comparable():
		return "original_image_unknown"
	case !local.comparable():
		return "local_image_unknown"
	case e.ImageConfig != local.ImageConfig || e.Platform != local.Platform ||
		e.PostgresConfig != local.PostgresConfig || e.PostgresPlatform != local.PostgresPlatform:
		return "image_or_platform"
	}
	return ""
}

func (e *environment) preparedDifference(local *environment) string {
	if e == nil || local == nil {
		return ""
	}
	if e.PreparedImage == "" && local.PreparedImage == "" && e.PreparedConfig == "" && local.PreparedConfig == "" && e.PreparedPlatform == "" && local.PreparedPlatform == "" {
		return ""
	}
	for _, env := range []*environment{e, local} {
		if !imageDigest.MatchString(env.PreparedImage) || !imageDigest.MatchString(env.PreparedConfig) || !platformName.MatchString(env.PreparedPlatform) {
			return "prepared_image_unknown"
		}
	}
	if e.PreparedConfig != local.PreparedConfig || e.PreparedPlatform != local.PreparedPlatform {
		return "prepared_image_changed"
	}
	return ""
}

type evidence struct {
	Environment *environment `json:"environment,omitempty"`
	Patched     []attempt    `json:"patched,omitempty"`
	Base        []attempt    `json:"base"`
	Candidate   []attempt    `json:"candidate"`
	Seconds     int          `json:"seconds,omitempty"`
	Error       string       `json:"error,omitempty"`
	Detail      string       `json:"detail,omitempty"`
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
	miniSummary    = regexp.MustCompile(`(?m)^\s*(\d+) runs?, (\d+) assertions?, (\d+) failures?, (\d+) errors?, (\d+) skips?\s*$`)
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
		result.Locations = locations(tests)
		return rspecLoadResult(result, tests[:summary[0]], count(tests[summary[2]:summary[3]]))
	}
	passed, failed := false, false
	for _, m := range rspecSummary.FindAllStringSubmatch(tests, -1) {
		result.Tests += count(m[1])
		result.Skipped += count(m[3])
		passed = passed || count(m[2]) == 0 && count(m[1]) > count(m[3])
		failed = failed || count(m[2]) > 0
	}
	for _, m := range miniSummary.FindAllStringSubmatch(tests, -1) {
		result.Tests += count(m[1])
		result.Assertions += count(m[2])
		result.Skipped += count(m[5])
		passed = passed || count(m[3])+count(m[4]) == 0 && count(m[1]) > count(m[5])
		failed = failed || count(m[3])+count(m[4]) > 0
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
	result.Locations = locations(tests)
	return failedAttempt(result, failures), nil
}

func locations(text string) []string {
	var files []string
	for _, path := range locationPattern.FindAllString(text, 16) {
		if len(path) <= 256 && !slices.Contains(files, path) {
			files = append(files, path)
		}
		if len(files) == 5 {
			break
		}
	}
	return files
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

var locationPattern = regexp.MustCompile(`(?:[A-Za-z0-9_@.-]+/)*[A-Za-z0-9_@.-]+\.(?:rb|php|py|go|rs|[cm]?[jt]sx?):[0-9]+(?::[0-9]+)?`)

func failedAttempt(result attempt, failures []string) attempt {
	sort.Strings(failures)
	signature := strings.Join(failures, " | ")
	if len(result.Locations) == 0 {
		result.Locations = locations(signature)
	}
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
			if a.Dependencies != e.Base[0].Dependencies || a.DependencySchema != e.Base[0].DependencySchema {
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
