package main

import (
	"encoding/json"
	"errors"
	"strings"
)

var errMissingResult = errors.New("test command ended without a result")

func structuredResult(log string, code int, digest string) (attempt, error) {
	return parseStructuredResult(log, code, digest, false)
}

func parseStructuredResult(log string, code int, digest string, requirePHPUnit bool) (attempt, error) {
	var result attempt
	before, after, ok := strings.Cut(log, "COMMITKIN_TEST_START\n")
	if !ok {
		return result, fail("setup_failed", errors.New("package installation or test setup failed"))
	}
	bundle := marker(before, "COMMITKIN_PACKAGE ")
	if json.Unmarshal([]byte(bundle), &result) != nil || result.Artifact != digest || result.Installed != digest || !digestPattern.MatchString(result.Dependencies) {
		return attempt{}, fail("package_unverified", errors.New("installed package could not be verified"))
	}
	if !strings.Contains(after, "COMMITKIN_RESULTS ") {
		return attempt{}, fail("unrecognized_output", errMissingResult)
	}
	var report struct {
		Baseline json.RawMessage
		Passed   int
		Failures []string
		PHPUnit  *struct{ Assertions, Skipped int }
	}
	if json.Unmarshal([]byte(marker(after, "COMMITKIN_RESULTS ")), &report) == nil {
		// Only PHPUnit identifies every failure as a completed test case.
		// Other adapters can emit compiler or collection diagnostics.
		if requirePHPUnit {
			counts := report.PHPUnit
			if counts == nil || counts.Assertions < 0 || counts.Skipped < 0 || report.Passed < 0 {
				return attempt{}, fail("unrecognized_output", errors.New("missing or invalid PHPUnit counts"))
			}
			result.Assertions = counts.Assertions
			result.Skipped = counts.Skipped
			result.Tests = report.Passed + len(report.Failures) + result.Skipped
		} else if code == 0 {
			result.Tests = report.Passed
		} else {
			result.Tests = 0
		}
		if code == 0 && report.Passed > 0 && len(report.Failures) == 0 {
			result.Status = "pass"
			result.goBaseline = report.Baseline
			return result, nil
		}
		if code == 1 && len(report.Failures) > 0 {
			return failedAttempt(result, report.Failures), nil
		}
	}
	return attempt{}, fail("unrecognized_output", errors.New("missing or inconclusive test report"))
}

// marker returns the value after prefix on the one line that holds it. The suite writes the marker
// to stdout, and stderr output without a trailing newline, such as unittest's progress dots, can
// land just before it in the combined log.
func marker(log, prefix string) string {
	var found string
	for _, line := range strings.Split(log, "\n") {
		if _, value, ok := strings.Cut(line, prefix); ok {
			if found != "" {
				return ""
			}
			found = value
		}
	}
	return found
}
