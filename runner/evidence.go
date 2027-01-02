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
	goBaseline       json.RawMessage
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
	PreparedFiles    string `json:"prepared_files_v1,omitempty"`
	PreparedRuntime  string `json:"prepared_runtime_v1,omitempty"`
	Postgres         string `json:"postgres,omitempty"`
	PostgresConfig   string `json:"postgres_config,omitempty"`
	PostgresPlatform string `json:"postgres_platform,omitempty"`
	Redis            string `json:"redis,omitempty"`
	RedisPlatform    string `json:"redis_platform,omitempty"`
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

type preparedComparison struct {
	Config   string `json:"config"`
	Platform string `json:"platform"`
	Files    string `json:"files"`
	Runtime  string `json:"runtime"`
}

func (e *environment) hasPreparation() bool {
	return e != nil && (e.PreparedImage != "" || e.PreparedConfig != "" || e.PreparedPlatform != "" || e.PreparedFiles != "" || e.PreparedRuntime != "")
}

func (e *environment) comparePreparation(local *environment) *preparedComparison {
	if !e.hasPreparation() && !local.hasPreparation() {
		return nil
	}
	p := &preparedComparison{Config: "unknown", Platform: "unknown", Files: "unknown", Runtime: "unknown"}
	for _, env := range []*environment{e, local} {
		if env == nil || !imageDigest.MatchString(env.PreparedImage) || !imageDigest.MatchString(env.PreparedConfig) || !platformName.MatchString(env.PreparedPlatform) {
			return p
		}
	}
	compare := func(a, b string) string {
		if a == b {
			return "match"
		}
		return "changed"
	}
	p.Config = compare(e.PreparedConfig, local.PreparedConfig)
	p.Platform = compare(e.PreparedPlatform, local.PreparedPlatform)
	if imageDigest.MatchString(e.PreparedFiles) && imageDigest.MatchString(local.PreparedFiles) {
		p.Files = compare(e.PreparedFiles, local.PreparedFiles)
	}
	if imageDigest.MatchString(e.PreparedRuntime) && imageDigest.MatchString(local.PreparedRuntime) {
		p.Runtime = compare(e.PreparedRuntime, local.PreparedRuntime)
	}
	return p
}

func (p *preparedComparison) difference() string {
	switch {
	case p == nil:
		return ""
	case p.Config == "unknown" || p.Platform == "unknown":
		return "prepared_image_unknown"
	case p.Config == "changed" || p.Platform == "changed":
		return "prepared_image_changed"
	case p.Files == "changed" || p.Runtime == "changed":
		return "prepared_image_unknown"
	}
	return ""
}

func (p *preparedComparison) note() string {
	switch {
	case p.Platform == "changed":
		return "The prepared image OS or architecture changed."
	case p.Config == "unknown":
		return "Prepared image identity is unavailable."
	case p.Config == "match":
		return "Prepared image measurements conflict with the matching config."
	case p.Files == "changed" && p.Runtime == "changed":
		return "Prepared files and runtime settings changed."
	case p.Files == "changed":
		return "Prepared files changed."
	case p.Runtime == "changed":
		return "Prepared runtime settings changed."
	case p.Files == "match" && p.Runtime == "match":
		return "Measured files and runtime settings match despite different prepared image configs. Metadata can vary."
	default:
		return "Prepared image configs differ. File or runtime evidence is missing, so the cause is unknown."
	}
}

type evidence struct {
	EcosystemResult *hostedEcosystemResult `json:"ecosystem_result,omitempty"`
	Retries         map[string]string      `json:"retries,omitempty"`
	Environment     *environment           `json:"environment,omitempty"`
	StaticRisk      *goStaticRisk          `json:"static_risk,omitempty"`
	Patched         []attempt              `json:"patched,omitempty"`
	Base            []attempt              `json:"base"`
	Candidate       []attempt              `json:"candidate"`
	Seconds         int                    `json:"seconds,omitempty"`
	Error           string                 `json:"error,omitempty"`
	Detail          string                 `json:"detail,omitempty"`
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
	if !miniSummary.MatchString(tests) && !rspecSummary.MatchString(tests) {
		return attempt{}, fail("unrecognized_output", errMissingResult)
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
		if len(side) == 2 && (side[0].Status != side[1].Status || side[0].Failure != side[1].Failure) {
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
