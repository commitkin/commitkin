package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

func structuredResult(log string, code int, digest string) (attempt, error) {
	var result attempt
	before, after, ok := strings.Cut(log, "COMMITKIN_TEST_START\n")
	if !ok {
		return result, fail("setup_failed", errors.New("package installation or test setup failed"))
	}
	bundle := marker(before, "COMMITKIN_PACKAGE ")
	if json.Unmarshal([]byte(bundle), &result) != nil || result.Artifact != digest || result.Installed != digest || !digestPattern.MatchString(result.Dependencies) {
		return attempt{}, fail("package_unverified", errors.New("installed package could not be verified"))
	}
	var report struct {
		Passed   int
		Failures []string
	}
	if json.Unmarshal([]byte(marker(after, "COMMITKIN_RESULTS ")), &report) == nil {
		if code == 0 && report.Passed > 0 && len(report.Failures) == 0 {
			result.Status = "pass"
			return result, nil
		}
		if code == 1 && len(report.Failures) > 0 {
			sort.Strings(report.Failures)
			signature := strings.Join(report.Failures, " | ")
			chars := []rune(signature)
			if len(chars) > 900 {
				chars = chars[:900]
			}
			result.Failure = fmt.Sprintf("%s [%x]", string(chars), sha256.Sum256([]byte(signature)))
			result.Status = "fail"
			return result, nil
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
