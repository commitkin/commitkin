package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestRSpecLoadErrors(t *testing.T) {
	sum := strings.Repeat("a", 64)
	marker := fmt.Sprintf("COMMITKIN_BUNDLE {\"artifact\":%q,\"installed\":%q,\"dependencies\":%q}\nCOMMITKIN_TEST_START\n", sum, sum, sum)
	first := "An error occurred while loading ./spec/first_spec.rb.\nFailure/Error: require 'active_record'\n\nNameError:\n  uninitialized constant ActiveSupport::LoggerThreadSafeLevel::Logger\n# ./spec/spec_helper.rb:15\n"
	second := "An error occurred while loading ./spec/second_spec.rb.\nFailure/Error: Config.start\n\nNoMethodError:\n  undefined method 'start' for Config\n# ./spec/second_spec.rb:8\n"
	one := "0 examples, 0 failures, 1 error occurred outside of examples"
	two := "0 examples, 0 failures, 2 errors occurred outside of examples"
	parse := func(output string) attempt {
		t.Helper()
		a, err := testResult(marker+output, 1, sum)
		if err != nil || a.Status != "fail" {
			t.Fatal(a, err)
		}
		return a
	}
	if a := parse(first + one); !strings.Contains(a.Failure, "first_spec.rb") || !strings.Contains(a.Failure, "ActiveSupport::LoggerThreadSafeLevel::Logger") {
		t.Fatalf("missing load error details: %s", a.Failure)
	}
	initial := parse(first + second + two)
	retry := parse(second + strings.Replace(first, "helper.rb:15", "helper.rb:33", 1) + two)
	if initial.Failure != retry.Failure {
		t.Fatal("report order or backtrace changed the failure signature")
	}
	for _, changed := range []string{
		strings.Replace(second, "second_spec.rb", "third_spec.rb", 1),
		strings.Replace(second, "for Config", "for Options", 1),
	} {
		e := evidence{Base: []attempt{{Artifact: sum, Installed: sum, Dependencies: sum, Status: "pass"}}, Candidate: []attempt{initial, parse(first + changed + two)}}
		if verdict, _ := e.verdict(); verdict != "flaky" {
			t.Fatalf("changed load failure classified as %s", verdict)
		}
	}
	for _, tc := range []struct {
		name, output string
		exit         int
	}{
		{"no examples", "No examples found.\n0 examples, 0 failures", 1},
		{"incomplete report", first, 1},
		{"unidentified outside error", one, 1},
		{"count mismatch", first + two, 1},
		{"missing exception", strings.Replace(first, "NameError:", "", 1) + one, 1},
		{"unavailable database", strings.Replace(first, "NameError:\n  uninitialized constant ActiveSupport::LoggerThreadSafeLevel::Logger", "PG::ConnectionBad:\n  connection refused", 1) + one, 1},
		{"load failure plus passing summary", first + one + "\n3 examples, 0 failures", 0},
		{"duplicate summary", first + one + "\n" + one, 1},
		{"success exit", first + one, 0},
		{"process killed", first + one, 137},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := testResult(marker+tc.output, tc.exit, sum); err == nil || errorCode(err) != "unrecognized_output" {
				t.Fatalf("expected inconclusive output, got %v", err)
			}
		})
	}
}
