package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testRun = "01a241d0-7d4f-78bb-8b20-b3aa50133b91"

func TestInvestigationSelection(t *testing.T) {
	ctx := t.Context()
	t.Setenv("COMMITKIN_TOKEN", "fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/api/cli/investigations" {
			t.Error("invalid request")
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
	for _, machine := range []bool{false, true} {
		output, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"investigate", "--run", testRun}
		if machine {
			args = append(args, "--json")
		}
		code := func() int {
			saved := os.Stdout
			defer func() { os.Stdout = saved }()
			os.Stdout = output
			return run(ctx, args, httpClient())
		}()
		if err := output.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(output.Name())
		if err != nil || code != 0 || !strings.Contains(string(data), "owner/app") || strings.Contains(string(data), "fixture") {
			t.Fatal(code, string(data), err)
		}
		if machine {
			var decoded investigation
			if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != 1 || len(decoded.Consumers) != 2 {
				t.Fatal(err, decoded)
			}
		}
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
	g("commit", "-qam", "candidate")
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
	d := investigation{Producer: "owner/lib", Base: base, Candidate: candidate}
	if err = d.retrieve(ctx, investigationOptions{diff: true}); err != nil || !strings.Contains(d.Diff, "+assert old") {
		t.Fatal(d.Diff, err)
	}
	if err = d.retrieve(ctx, investigationOptions{source: "base:file"}); err != nil || d.Source != "base\n" {
		t.Fatal(d.Source, err)
	}
	scratch := t.TempDir()
	if err = fetchRevision(ctx, scratch, d.Producer, candidate, false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "fix.diff")
	write(file, "--- a/file\n+++ b/file\n@@ -1 +1 @@\n-assert old\n+skip\n")
	review, err := applyPatch(ctx, scratch, candidate, file, filepath.Join(scratch, "out.tar"))
	if err != nil || !review {
		t.Fatal(review, err)
	}
	for _, name := range []string{"../outside", ".github/workflows/test.yml", "Gemfile.lock", "lib.gemspec", "nested/app.gemspec"} {
		write(file, "--- /dev/null\n+++ b/"+name+"\n@@ -0,0 +1 @@\n+bad\n")
		if _, err = applyPatch(ctx, scratch, candidate, file, filepath.Join(scratch, "bad.tar")); err == nil {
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
			v := verify(original, local, fix)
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
