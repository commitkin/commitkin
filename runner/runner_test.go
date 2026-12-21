package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSharedVerdicts(t *testing.T) {
	var fixture struct {
		Attempts map[string]attempt
		Cases    []struct {
			Name            string
			Base, Candidate []string
			Verdict, Reason string
		}
	}
	data, err := os.ReadFile("../test/fixtures/files/runner-verdicts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var e evidence
			for _, id := range c.Base {
				e.Base = append(e.Base, fixture.Attempts[id])
			}
			for _, id := range c.Candidate {
				e.Candidate = append(e.Candidate, fixture.Attempts[id])
			}
			v, r := e.verdict()
			if v != c.Verdict || r != c.Reason {
				t.Fatalf("got %s %s", v, r)
			}
		})
	}
}

func TestGoComparisonEvidence(t *testing.T) {
	digest := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	log := fmt.Sprintf("COMMITKIN_PACKAGE {\"artifact\":%q,\"installed\":%q,\"dependencies\":%q,\"selected_version\":\"v1.0.0\"}\nCOMMITKIN_TEST_START\nCOMMITKIN_RESULTS ", digest, digest, other)
	pass := log + `{"Passed":1,"Baseline":{"Roots":{"example.org/app":true}}}`
	base, err := structuredResult(pass, 0, digest)
	if err != nil || base.Tests != 1 || len(base.goBaseline) == 0 {
		t.Fatal(base, err)
	}
	if _, err := structuredResult(pass, 0, other); errorCode(err) != "package_unverified" {
		t.Fatal("accepted unverified baseline", err)
	}
	for _, failure := range []string{"Downstream package load failed · app · app.go:2:8: cannot find module providing package example.org/lib/api", "Downstream build failed · client · client.go:3:19: undefined: api.Value"} {
		candidateLog := log + fmt.Sprintf(`{"Passed":0,"Failures":[%q]}`, failure)
		candidate, err := structuredResult(candidateLog, 1, digest)
		if err != nil || candidate.Tests != 0 || len(candidate.Locations) != 1 || !strings.HasPrefix(candidate.Failure, failure) {
			t.Fatal(candidate, err)
		}
		if _, err := structuredResult(candidateLog, 1, other); errorCode(err) != "package_unverified" {
			t.Fatal("accepted unverified candidate", err)
		}
		e := evidence{Base: []attempt{base}, Candidate: []attempt{candidate}}
		if verdict, _ := e.verdict(); verdict != "regression" {
			t.Fatal(verdict)
		}
		data, err := json.Marshal(boundedReport(e))
		if err != nil || strings.Contains(string(data), "Roots") || !strings.Contains(string(data), failure) {
			t.Fatal(string(data), err)
		}
		e.Candidate[0].Dependencies = digest
		if verdict, reason := e.verdict(); verdict != "incomplete" || reason != "dependencies_changed" {
			t.Fatal(verdict, reason)
		}
	}
}

func TestTestOutput(t *testing.T) {
	sum := strings.Repeat("a", 64)
	marker := fmt.Sprintf("COMMITKIN_BUNDLE {\"artifact\":%q,\"installed\":%q,\"dependencies\":%q}\nCOMMITKIN_TEST_START\n", sum, sum, sum)
	for _, s := range []string{"2 examples, 0 failures", "2 runs, 2 assertions, 0 failures, 0 errors, 0 skips"} {
		if a, err := testResult(marker+s, 0, sum); err != nil || a.Status != "pass" {
			t.Fatal(a, err)
		}
	}
	for _, s := range []string{"0 examples, 0 failures", "2 examples, 0 failures, 2 pending", "finished", "2 runs, 0 assertions, 0 failures, 0 errors, 2 skips"} {
		if _, err := testResult(marker+s, 0, sum); err == nil {
			t.Fatalf("accepted empty suite %q", s)
		}
	}
	for _, s := range []string{"  1) billing rounds down\n     expected 2\n     # spec.rb:33\nFinished in 2s\n1 example, 1 failure", "  1) Failure:\nBillingTest#test_total [test.rb:3]\nexpected 2\n1 runs, 1 assertions, 1 failures, 0 errors, 0 skips"} {
		a, err := testResult(marker+s, 1, sum)
		if err != nil || a.Status != "fail" || !strings.Contains(a.Failure, "expected 2") {
			t.Fatal(a, err)
		}
	}
}

func TestRailsInlineFailures(t *testing.T) {
	sum := strings.Repeat("a", 64)
	marker := fmt.Sprintf("COMMITKIN_BUNDLE {\"artifact\":%q,\"installed\":%q,\"dependencies\":%q}\nCOMMITKIN_TEST_START\n", sum, sum, sum)
	blocks := []string{
		"Failure:\nSessionsTest#test_cookie [test/sessions_test.rb:41]:\nexpected cookie\n\nbin/rails test test/sessions_test.rb:33\n",
		"Error:\nSessionsTest#test_name:\nArgumentError: invalid name\n\nbin/rails test test/sessions_test.rb:10\n",
	}
	result := func(body string) attempt {
		t.Helper()
		a, err := testResult(marker+body+"\n7 runs, 41 assertions, 1 failures, 1 errors, 0 skips", 1, sum)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first := result("F\n" + blocks[0] + ".E\n" + blocks[1])
	retry := result("E\n" + blocks[1] + "..F\n" + blocks[0])
	if first.Status != "fail" || first.Failure != retry.Failure || !strings.Contains(first.Failure, "expected cookie") || !strings.Contains(first.Failure, "invalid name") {
		t.Fatalf("unexpected failure signatures: %+v, %+v", first, retry)
	}
	if first.Failure == result(blocks[0]+strings.Replace(blocks[1], "invalid name", "missing id", 1)).Failure {
		t.Fatal("different errors received the same signature")
	}
}

func TestSnapshotPreservesWorktreeAndIndex(t *testing.T) {
	root := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		b, err := git(t.Context(), root, nil, args...)
		if err != nil {
			t.Fatal(args, err)
		}
		return string(b)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-b", "main")
	write("edit", "base")
	write("deleted", "old")
	write("outside-checkout", "sparse")
	write(".gitignore", "ignored\n")
	g("add", ".")
	g("commit", "-m", "base")
	g("remote", "add", "origin", root)
	g("switch", "-c", "topic")
	g("update-index", "--skip-worktree", "outside-checkout")
	if err := os.Remove(filepath.Join(root, "outside-checkout")); err != nil {
		t.Fatal(err)
	}
	write("edit", "staged")
	g("add", "edit")
	write("edit", "unstaged")
	write("new file", "new")
	write("ignored", "secret")
	write("staged file", "new")
	g("add", "staged file")
	os.Remove(filepath.Join(root, "deleted"))
	status := g("status", "--porcelain")
	index := g("ls-files", "--stage")
	head := g("rev-parse", "HEAD")
	s, _, _, err := producerSnapshot(t.Context(), root, t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(s.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	contents := map[string]string{}
	ar := tar.NewReader(f)
	for {
		h, err := ar.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(ar)
			contents[strings.TrimPrefix(h.Name, "source/")] = string(b)
		}
	}
	want := map[string]string{"edit": "unstaged", ".gitignore": "ignored\n", "new file": "new", "staged file": "new", "outside-checkout": "sparse"}
	if !reflect.DeepEqual(contents, want) {
		t.Fatalf("%#v", contents)
	}
	if g("status", "--porcelain") != status || g("ls-files", "--stage") != index || g("rev-parse", "HEAD") != head {
		t.Fatal("producer checkout changed")
	}
	g("commit", "-am", "topic")
	g("switch", "main")
	write("edit", "different")
	g("commit", "-am", "diverged")
	g("switch", "topic")
	if _, _, _, err = producerSnapshot(t.Context(), root, t.TempDir(), "main"); err == nil {
		t.Fatal("accepted merge conflict")
	}
}

func TestWorkflowSettings(t *testing.T) {
	s, err := workflowSettings(Workflow, "rubygems")
	if err != nil || s.Image == "" {
		t.Fatal(s, err)
	}
	for _, w := range []string{strings.Replace(string(Workflow), "ruby:4.0.10-bookworm", "${{ secrets.IMAGE }}", 1), strings.Replace(string(Workflow), "    steps:", "    steps:\n      - run: custom", 1), strings.Replace(string(Workflow), "./commitkin ci", "customize && ./commitkin ci", 1)} {
		if _, err := workflowSettings([]byte(w), "rubygems"); err == nil {
			t.Fatal("unsupported workflow accepted")
		}
	}
}

func TestCancelledCIStopsBeforeReport(t *testing.T) {
	resultPosted := make(chan struct{}, 1)
	waiting := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			io.WriteString(w, `{"value":"oidc"}`)
		case "/runner/id/inputs":
			io.Copy(io.Discard, r.Body)
			close(waiting)
			<-r.Context().Done()
		case "/runner/id/heartbeat":
			<-waiting
			http.Error(w, "revoked", 403)
		case "/runner/id/result":
			resultPosted <- struct{}{}
		}
	}))
	defer api.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", api.URL+"/token")
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	if err := runCI(ctx, ciSession{httpClient(), api.URL, "id"}, 10*time.Millisecond); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case <-resultPosted:
		t.Fatal("reported after revocation")
	default:
	}
}

func TestExitCodes(t *testing.T) {
	for _, c := range []struct {
		v    []string
		exit int
	}{{nil, 2}, {[]string{"ci_only", "pass"}, 2}, {[]string{"incomplete", "regression"}, 1}, {[]string{"pass", "pass"}, 0}, {[]string{"flaky"}, 2}} {
		var r result
		for _, v := range c.v {
			r.Consumers = append(r.Consumers, finding{Verdict: v})
		}
		if r.exitCode() != c.exit {
			t.Fatal(c)
		}
	}
}

func TestLocalSelectionAndOutput(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	for _, cmd := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "git@github.com:acme/pricing.git"},
		{"commit", "-q", "--allow-empty", "-m", "fixture"},
	} {
		if _, err := git(t.Context(), root, nil, cmd...); err != nil {
			t.Fatal(err)
		}
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("producer") != "acme/pricing" || r.Header.Get("Authorization") != "Bearer read-only" {
			t.Error("wrong discovery scope")
		}
		switch r.URL.Query().Get("consumer") {
		case "acme/billing":
			io.WriteString(w, `{"ecosystem":"rubygems","package":"pricing","manifest":"pricing.gemspec","consumers":[]}`)
		case "":
			io.WriteString(w, `{"ecosystem":"rubygems","package":"pricing","manifest":"pricing.gemspec","default_branch":"main","consumers":[{"repository":"acme/store","default_branch":"main","lockfile":"Gemfile.lock","command":["rake"]}],"gaps":[{"repository":"acme/billing","lockfile":"Gemfile.lock","reason":"verifying"}]}`)
		default:
			t.Error("wrong consumer filter")
		}
	}))
	defer api.Close()
	bin := filepath.Join(t.TempDir(), "commitkin")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	// Both repositories point at the local fixture, which has no consumer workflow.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	for i, repo := range []string{"acme/pricing", "acme/store"} {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), "url.file://"+root+".insteadOf")
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), repoURL(repo, true))
	}
	runCheck := func(args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"check"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "COMMITKIN_URL="+api.URL, "COMMITKIN_TOKEN=read-only")
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
	}

	t.Setenv("GIT_TRACE", "1")
	code, out, diagnostics := runCheck()
	var resultDoc result
	if code != 2 || diagnostics != "" || json.Unmarshal([]byte(out), &resultDoc) != nil || resultDoc.Version != 1 || resultDoc.Error != "" ||
		len(resultDoc.Gaps) != 1 || resultDoc.Gaps[0].Reason != "verifying" || len(resultDoc.Consumers) != 1 || resultDoc.Consumers[0].Verdict != "ci_only" || !strings.Contains(resultDoc.Consumers[0].Reason, "consumer workflow unavailable") {
		t.Fatal(code, out, diagnostics)
	}
	verboseCode, verboseOut, trace := runCheck("--verbose")
	if verboseCode != code || verboseOut != out || !strings.Contains(trace, "rev-parse") {
		t.Fatal(verboseCode, verboseOut, trace)
	}
	code, out, diagnostics = runCheck("--human")
	if code != 2 || !strings.HasPrefix(out, "acme/store (Gemfile.lock): ci_only consumer workflow unavailable") {
		t.Fatal(code, out, diagnostics)
	}
	code, out, diagnostics = runCheck("--help")
	if code != 0 || !strings.Contains(out+diagnostics, "-human") || !strings.Contains(out+diagnostics, "JSON") || strings.Contains(out+diagnostics, "-json") {
		t.Fatal(code, out, diagnostics)
	}
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"--consumer", "acme/billing"}, "no verified consumers"},
		{[]string{"--consumer"}, "flag needs an argument"},
		{[]string{"--json"}, "flag provided but not defined"},
		{[]string{"unexpected"}, "Usage:"},
	} {
		code, out, diagnostics := runCheck(tc.args...)
		var r result
		if code != 2 || json.Unmarshal([]byte(out), &r) != nil || r.Version != 1 || r.Consumers == nil || !strings.Contains(r.Error, tc.message) {
			t.Fatalf("%v: %d %s %s", tc.args, code, out, diagnostics)
		}
	}
	code, out, diagnostics = runCheck("--consumer", "acme/billing", "--human")
	if code != 2 || out != "" || !strings.Contains(diagnostics, "no verified consumers") {
		t.Fatal(code, out, diagnostics)
	}
}

func TestAttemptBudget(t *testing.T) {
	pass := attempt{Status: "pass"}
	failed := attempt{Status: "fail", Failure: "A"}
	timeout := fail("test_timeout", context.DeadlineExceeded)
	for _, tc := range []struct {
		name, expected string
		first          attempt
		err            error
		retry          string
	}{
		{"pass", "", pass, nil, ""},
		{"assertion", "", failed, nil, ""},
		{"recorded failure", "A", failed, nil, ""},
		{"different failure", "B", failed, nil, "replay_mismatch"},
		{"unexpected local pass", "A", pass, nil, "replay_mismatch"},
		{"timeout", "", attempt{}, timeout, "test_timeout"},
		{"database readiness", "", attempt{}, fail("database_unavailable", context.DeadlineExceeded), "database_unavailable"},
		{"interrupted", "", attempt{}, fail("unrecognized_output", errMissingResult), "missing_result"},
		{"empty", "", attempt{}, fail("unrecognized_output", errors.New("empty suite")), ""},
		{"setup", "", attempt{}, fail("setup_failed", errors.New("bad config")), ""},
		{"database configuration", "", attempt{}, fail("database_unavailable", errors.New("invalid settings")), ""},
		{"unverified", "", attempt{}, fail("package_unverified", errors.New("mismatch")), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			runs, reason, err := runAttempts(t.Context(), tc.expected, func() (attempt, error) {
				calls++
				if calls == 1 {
					return tc.first, tc.err
				}
				return failed, nil
			})
			wantCalls, wantErr := 1, tc.err
			var want []attempt
			if tc.err == nil {
				want = append(want, tc.first)
			}
			if tc.retry != "" {
				wantCalls, wantErr = 2, nil
				want = append(want, failed)
			}
			if calls != wantCalls || err != wantErr || reason != tc.retry || !reflect.DeepEqual(runs, want) {
				t.Fatal(calls, runs, reason, err)
			}
		})
	}
	t.Run("two interruptions", func(t *testing.T) {
		calls := 0
		runs, reason, err := runAttempts(t.Context(), "", func() (attempt, error) {
			calls++
			return attempt{}, timeout
		})
		if calls != 2 || reason != "test_timeout" || err != timeout || len(runs) != 0 {
			t.Fatal(calls, runs, reason, err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		_, reason, err := runAttempts(ctx, "", func() (attempt, error) {
			calls++
			cancel()
			return attempt{}, timeout
		})
		if calls != 1 || reason != "" || err != context.Canceled {
			t.Fatal(calls, reason, err)
		}
	})
}

func TestBoundedDiagnostics(t *testing.T) {
	var tail logTail
	for _, s := range []string{strings.Repeat("x", 1024), strings.Repeat("y", 2500), "end"} {
		if n, err := tail.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatal(n, err)
		}
	}
	if string(tail) != strings.Repeat("y", 2045)+"end" {
		t.Fatal(string(tail))
	}
}
