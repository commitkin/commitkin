package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testRun = "01a241d0-7d4f-78bb-8b20-b3aa50133b91"

func investigationOutput(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return cliOutput(t, append([]string{"investigate"}, args...)...)
}

func cliOutput(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return cliOutputContext(t, t.Context(), args...)
}

func cliOutputContext(t *testing.T, ctx context.Context, args ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	capture := func(name string) *os.File {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	read := func(f *os.File) string {
		t.Helper()
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	out, diagnostics := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = out, diagnostics }()
	os.Stdout, os.Stderr = capture("stdout"), capture("stderr")
	code := run(ctx, args, httpClient())
	return code, read(os.Stdout), read(os.Stderr)
}

func TestInvestigationSelection(t *testing.T) {
	ctx := t.Context()
	t.Setenv("COMMITKIN_TOKEN", "fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/api/cli/investigations" {
			t.Error("invalid request")
		}
		if q.Get("number") == "401" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if q.Get("number") == "404" {
			http.NotFound(w, r)
			return
		}
		if q.Get("run") != testRun && (q.Get("producer") != "owner/lib" || q.Get("number") != "42") {
			t.Errorf("bad query %s", q)
		}
		fmt.Fprintf(w, `{"version":1,"run":%q,"producer":"owner/lib","status":"completed","consumers":[{"repository":"owner/app","verdict":"regression"},{"repository":"owner/another","verdict":"regression"}]}`, testRun)
	}))
	defer server.Close()
	t.Setenv("COMMITKIN_URL", server.URL)
	code, out, diagnostics := investigationOutput(t, "--run", testRun)
	var decoded investigation
	if err := json.Unmarshal([]byte(out), &decoded); err != nil || code != 0 || decoded.Version != 2 || len(decoded.Consumers) != 2 || decoded.Consumers[0].Repository != "owner/app" || strings.Contains(out, "fixture") || diagnostics != "" {
		t.Fatal(code, out, diagnostics, err)
	}
	code, out, diagnostics = investigationOutput(t, "--run", testRun, "--human")
	if code != 0 || !strings.Contains(out, "owner/app") || json.Valid([]byte(out)) || strings.Contains(out, "fixture") || diagnostics != "" {
		t.Fatal(code, out, diagnostics)
	}
	code, out, diagnostics = investigationOutput(t, "--help")
	if code != 0 || !strings.Contains(out+diagnostics, "-human") || !strings.Contains(out+diagnostics, "JSON") || strings.Contains(out+diagnostics, "-json") {
		t.Fatal(code, out, diagnostics)
	}
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"--json"}, "flag provided but not defined"},
		{[]string{"--run", "invalid"}, "UUID"},
		{[]string{"--pr", "https://github.com/owner/lib/pull/401"}, "CLI token"},
		{[]string{"--pr", "https://github.com/owner/lib/pull/404"}, "no matching visible run"},
		{[]string{"--run", testRun, "--consumer", "owner/app", "--reproduce"}, "insufficient recorded evidence"},
		{[]string{"--run", testRun, "--consumer", "owner/app", "--producer-patch", "fix.diff"}, "insufficient recorded evidence"},
		{[]string{"--run", testRun, "--consumer", "owner/app", "--consumer-patch", "fix.diff"}, "insufficient recorded evidence"},
	} {
		code, out, diagnostics := investigationOutput(t, tc.args...)
		var result investigation
		if err := json.Unmarshal([]byte(out), &result); err != nil || code != 2 || result.Version != 2 || !strings.Contains(result.Error, tc.message) || strings.Contains(out+diagnostics, "fixture") {
			t.Fatalf("%v: %d %s %s %v", tc.args, code, out, diagnostics, err)
		}
	}
	code, out, diagnostics = investigationOutput(t, "--human", "--run", "invalid")
	if code != 2 || out != "" || !strings.Contains(diagnostics, "UUID") {
		t.Fatal(code, out, diagnostics)
	}
	var d investigation
	load := func(o investigationOptions) error { return d.load(ctx, httpClient(), o) }
	if err := load(investigationOptions{pr: "https://github.com/owner/lib/pull/42", consumer: "owner/App"}); err != nil || len(d.Consumers) != 1 || d.Consumers[0].Repository != "owner/app" {
		t.Fatal(d, err)
	}
	for _, o := range []investigationOptions{
		{run: testRun, pr: "https://github.com/owner/lib/pull/42"},
		{pr: "https://example.org/owner/lib/pull/42"},
		{pr: "https://github.com/owner/lib/pull/404"},
		{run: testRun, consumer: "owner/hidden"},
		{run: testRun, reproduce: true},
		{run: testRun, consumer: "owner/app", reproduce: true},
		{run: testRun, source: "consumer:../other"},
	} {
		if err := load(o); err == nil {
			t.Errorf("expected error for %+v", o)
		}
	}
	d.Status = "superseded"
	if err := d.retrieve(ctx, investigationOptions{reproduce: true}); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatal(err)
	}
}

func TestReplayRequiresRecordedPackageInputs(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	fail := failedAttempt(pass, []string{"expected 42"})
	d := investigation{
		packageFields: packageFields{Ecosystem: "rubygems", Package: "lib", Manifest: "lib.gemspec"},
		Consumers: []investigationEntry{{
			Verdict: "regression", Command: []string{"rake"}, Lockfile: "Gemfile.lock",
			evidence: evidence{Base: []attempt{pass}, Candidate: []attempt{fail, fail}},
		}},
	}
	for _, options := range []investigationOptions{{reproduce: true}, {producerPatch: "fix.diff"}, {consumerPatch: "fix.diff"}} {
		err := d.retrieve(t.Context(), options)
		if err == nil || !strings.Contains(err.Error(), "insufficient recorded evidence") || d.Local != nil {
			t.Fatalf("expected incomplete evidence before fetching revisions, got %v, %v", err, d.Local)
		}
	}
}

func TestGitTextLimit(t *testing.T) {
	dir := t.TempDir()
	if _, err := git(t.Context(), dir, nil, "init", "--bare", "-q"); err != nil {
		t.Fatal(err)
	}
	const limit = 128 << 10
	for _, size := range []int{limit, 150000} {
		blob := strings.Repeat("x", size)
		hash, err := git(t.Context(), dir, []byte(blob), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		got, truncated, err := gitText(t.Context(), dir, "cat-file", "blob", strings.TrimSpace(string(hash)))
		if err != nil || got != blob[:limit] || truncated != (size > limit) {
			t.Fatalf("blob %d: got %d bytes, truncated=%t, err=%v", size, len(got), truncated, err)
		}
	}
}

func TestInvestigationUsesOnlyPinnedGitObjects(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	ctx := t.Context()
	g := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, root, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-q", "-b", "main")
	g("remote", "add", "origin", "https://github.com/owner/lib.git")
	write("file", "base\n")
	g("add", "file")
	g("commit", "-qm", "base")
	base := g("rev-parse", "HEAD")
	write("file", "assert old\n")
	g("add", "--chmod=+x", "file")
	g("commit", "-qm", "candidate")
	candidate := g("rev-parse", "HEAD")
	write("file", "local changes\n")
	before := g("status", "--porcelain")
	q, err := (&investigationOptions{}).lookup(ctx)
	if err != nil || q.Get("head") != candidate || q.Get("producer") != "owner/lib" {
		t.Fatal(q, err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+root+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/owner/lib.git")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(investigation{Version: 1, Run: testRun, Producer: "owner/lib", Base: base, Head: candidate, Candidate: candidate})
	}))
	defer server.Close()
	t.Setenv("COMMITKIN_URL", server.URL)
	t.Setenv("COMMITKIN_TOKEN", "fixture")
	code, out, diagnostics := investigationOutput(t, "--diff")
	var d investigation
	if err := json.Unmarshal([]byte(out), &d); err != nil || code != 0 || !strings.Contains(d.Diff, "+assert old") || d.Base != base || d.Candidate != candidate || strings.Contains(out, "consumers") {
		t.Fatal(code, out, diagnostics, err)
	}
	code, out, diagnostics = investigationOutput(t, "--source", "base:file")
	var text struct {
		Revision, Source, Path string
	}
	if json.Unmarshal([]byte(out), &text) != nil || code != 0 || text.Revision != base || text.Source != "base\n" || text.Path != "file" || strings.Contains(out, "consumers") {
		t.Fatal(code, out, diagnostics)
	}
	code, out, diagnostics = investigationOutput(t, "--source", "base:file", "--human")
	if code != 0 || !strings.HasSuffix(out, "base\n\n") {
		t.Fatal(code, out, diagnostics)
	}
	scratch := t.TempDir()
	if err = fetchRevision(ctx, scratch, d.Producer, candidate, false); err != nil {
		t.Fatal(err)
	}
	checkArchive := func(path, want string) {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		tr := tar.NewReader(f)
		for {
			h, err := tr.Next()
			if err != nil {
				t.Fatal(err)
			}
			if h.Typeflag != tar.TypeReg {
				continue
			}
			data, err := io.ReadAll(tr)
			if err != nil || h.Name != "owner-lib-"+candidate[:7]+"/file" || h.Mode&0111 == 0 || string(data) != want {
				t.Errorf("archived %s mode %o contents %q: %v", h.Name, h.Mode, data, err)
			}
			return
		}
	}
	pin := pinnedRevision{scratch, d.Producer, candidate}
	original := filepath.Join(scratch, "original.tar")
	if err := pin.archive(ctx, candidate, original); err != nil {
		t.Fatal(err)
	}
	checkArchive(original, "assert old\n")
	file := filepath.Join(t.TempDir(), "fix.diff")
	write(file, "--- a/file\n+++ b/file\n@@ -1 +1 @@\n-assert old\n+skip\n")
	review, err := pin.applyPatch(ctx, file, filepath.Join(scratch, "out.tar"))
	if err != nil || !review {
		t.Fatal(review, err)
	}
	checkArchive(filepath.Join(scratch, "out.tar"), "skip\n")
	for _, name := range []string{"../outside", ".github/workflows/test.yml", "Gemfile.lock", "lib.gemspec", "nested/app.gemspec"} {
		write(file, "--- /dev/null\n+++ b/"+name+"\n@@ -0,0 +1 @@\n+bad\n")
		if _, err = pin.applyPatch(ctx, file, filepath.Join(scratch, "bad.tar")); err == nil {
			t.Fatal(name)
		}
	}
	bytes, err := os.ReadFile("file")
	if err != nil || string(bytes) != "local changes\n" || before != g("status", "--porcelain") {
		t.Fatal("checkout changed")
	}
}

func TestLocalVerification(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum, Tests: 2, Assertions: 4}
	fail := pass
	fail.Status = "fail"
	fail.Failure = "expected 42"
	original := evidence{Base: []attempt{pass}, Candidate: []attempt{fail, fail}}
	for _, tc := range []struct {
		name, want string
		change     func(*evidence, *patch)
	}{
		{"replay", "reproduced", func(_ *evidence, p *patch) { p.archive = "" }},
		{"consumer", "verified_local", func(*evidence, *patch) {}},
		{"unchanged producer artifact", "review_required", func(_ *evidence, p *patch) { p.producer = true }},
		{"producer", "verified_local", func(e *evidence, p *patch) {
			p.producer = true
			e.Patched[0].Installed = strings.Repeat("b", 64)
			e.Patched[0].Artifact = e.Patched[0].Installed
		}},
		{"artifact", "provenance_changed", func(e *evidence, p *patch) { e.Patched[0].Installed = "wrong" }},
		{"dependencies", "provenance_changed", func(e *evidence, p *patch) { e.Patched[0].Dependencies = strings.Repeat("c", 64) }},
		{"baseline", "not_reproduced", func(e *evidence, p *patch) { e.Base = e.Candidate }},
		{"different", "not_reproduced", func(e *evidence, p *patch) { p.failure = "unrelated" }},
		{"flaky", "not_reproduced", func(e *evidence, p *patch) { e.Candidate = []attempt{fail, pass} }},
		{"failed", "patch_failed", func(e *evidence, p *patch) { e.Patched = []attempt{fail} }},
		{"assertions", "review_required", func(e *evidence, p *patch) { e.Patched[0].Assertions-- }},
		{"skips", "review_required", func(e *evidence, p *patch) { e.Patched[0].Skipped++ }},
		{"diff", "review_required", func(e *evidence, p *patch) { p.review = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := original
			local.Patched = []attempt{pass}
			fix := patch{archive: "fix", failure: fail.Failure}
			tc.change(&local, &fix)
			v := verify(original, local, fix, "rubygems")
			if v.Outcome != tc.want || (tc.want == "review_required" && v.exitCode() != 2) {
				t.Fatal(v)
			}
		})
	}
}

func TestBoundedReport(t *testing.T) {
	got := locations("Failure: Example#test_it [test/request.rb:44]\n# test/request.rb:44\n# lib/handler.rb:25")
	if strings.Join(got, ",") != "test/request.rb:44,lib/handler.rb:25" {
		t.Fatal(got)
	}
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	diagnostic := strings.Repeat("<", 1024)
	a := failedAttempt(pass, []string{diagnostic})
	b, err := json.Marshal(boundedReport(evidence{Base: []attempt{pass}, Candidate: []attempt{a, a}, Detail: strings.Repeat("<", 4096)}))
	if err != nil || len(b) > 32<<10 {
		t.Fatal(len(b), err)
	}
	var body struct{ Report evidence }
	if err = json.Unmarshal(b, &body); err != nil {
		t.Fatal(err)
	}
	recorded := body.Report.Candidate[0].Failure
	local := evidence{Base: []attempt{pass}, Candidate: []attempt{a, a}}
	if recorded == a.Failure || !reproduced(local, recorded) {
		t.Fatal("bounded diagnostic did not match its original")
	}
	other := failedAttempt(pass, []string{diagnostic + "different"})
	local.Candidate = []attempt{other, other}
	if reproduced(local, recorded) {
		t.Fatal("matched a different failure with the same diagnostic prefix")
	}
}

func TestReplayReportsDependencyDrift(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	fail := failedAttempt(pass, []string{"expected 42"})
	env := &environment{Image: "sha256:" + sum, ImageConfig: "sha256:" + sum, Platform: "linux/amd64"}
	recorded := evidence{Environment: env, Base: []attempt{pass}, Candidate: []attempt{fail, fail}}
	pass.Dependencies = strings.Repeat("b", 64)
	fail.Dependencies = pass.Dependencies
	local := evidence{Environment: env, Base: []attempt{pass}, Candidate: []attempt{fail, fail}}
	v := verify(recorded, local, patch{failure: fail.Failure}, "python")
	if v.Outcome != "reproduced" || strings.Join(v.Differences, ",") != "dependency_fingerprint" {
		t.Fatal(v)
	}
}

func TestConciseAndFullEvidence(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum, Tests: 3}
	failed := failedAttempt(pass, []string{"cart_test.rb:18 expected 42"})
	failed.Locations = []string{"cart_test.rb:18"}
	doc := investigation{Version: 1, Run: testRun, Producer: "owner/lib", Status: "completed",
		Base: strings.Repeat("b", 40), Head: strings.Repeat("c", 40), Candidate: strings.Repeat("d", 40),
		PrivateCounts: map[string]int{"pass": 1}, Consumers: []investigationEntry{{
			Repository: "owner/shop", Revision: strings.Repeat("e", 40), Execution: testRun, Verdict: "regression",
			Log: "https://github.com/owner/shop/actions/runs/123", Command: []string{"rake"}, Lockfile: "Gemfile.lock", Missing: []string{"configuration"},
			evidence: evidence{Base: []attempt{pass}, Candidate: []attempt{failed, failed}, Environment: &environment{Image: sum}, Retries: map[string]string{"base": "test_timeout"}},
		}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(doc)
	}))
	defer server.Close()
	t.Setenv("COMMITKIN_URL", server.URL)
	t.Setenv("COMMITKIN_TOKEN", "fixture")
	code, compact, stderr := investigationOutput(t, "--run", testRun)
	var d investigation
	if code != 0 || stderr != "" || json.Unmarshal([]byte(compact), &d) != nil || d.Version != 2 || len(d.Consumers) != 1 ||
		d.Base != doc.Base || d.Head != doc.Head || d.Candidate != doc.Candidate || d.PrivateCounts["pass"] != 1 ||
		strings.Contains(compact, sum) || strings.Count(compact, "expected 42") != 1 {
		t.Fatal(compact, stderr)
	}
	c := d.Consumers[0]
	if c.Log != doc.Consumers[0].Log || c.Revision != doc.Consumers[0].Revision || len(c.Candidate) != 2 || c.Candidate[1].Status != "fail" ||
		c.Candidate[0].Locations[0] != "cart_test.rb:18" || c.Missing[0] != "configuration" || c.Retries["base"] != "test_timeout" {
		t.Fatal(c)
	}
	code, full, stderr := investigationOutput(t, "--run", testRun, "--full")
	want, _ := json.Marshal(doc)
	if code != 0 || stderr != "" || strings.TrimSpace(full) != string(want) || len(compact) >= len(full) {
		t.Fatal(full, stderr)
	}
	t.Logf("v1 %d bytes, v2 %d bytes", len(full), len(compact))
}

func TestCompactReplayPreservesLimits(t *testing.T) {
	d := investigation{Version: 1, Run: testRun, Local: &verification{
		Outcome: "review_required", Differences: []string{"prepared_image_changed"},
		Prepared: &preparedComparison{Files: "unknown"}, Build: &imageBuild{Reused: true, Skipped: []string{"wrapper"}},
		evidence: evidence{Base: []attempt{{Status: "pass"}}, Candidate: []attempt{{Status: "fail", Failure: "A"}}, Patched: []attempt{{Status: "pass", Tests: 5, Artifact: "hash"}}},
	}}
	v := d.summary(investigationOptions{}).(investigation).Local
	if v.exitCode() != 2 || v.Outcome != "review_required" || !v.Build.Reused || len(v.Build.Skipped) != 1 || v.Prepared.Files != "unknown" || v.Differences[0] != "prepared_image_changed" || v.Patched[0].Tests != 5 || v.Patched[0].Artifact != "" || d.Local.Patched[0].Artifact != "hash" {
		t.Fatal(v)
	}
}
