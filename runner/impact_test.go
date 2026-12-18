package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestImpactCLI(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "commitkin")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "https://user:origin-secret@github.com/acme/pricing.git"},
		{"commit", "-q", "--allow-empty", "-m", "fixture"},
	} {
		if _, err := git(t.Context(), root, nil, args...); err != nil {
			t.Fatal(err)
		}
	}

	// Only origin discovery is allowed. No other tools on PATH, no writable temp path.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", realGit)
	log := filepath.Join(dir, "unexpected")
	t.Setenv("UNEXPECTED", log)
	for name, script := range map[string]string{
		"git": `if [ -z "$COMMITKIN_TOKEN" ]; then
  case "$*" in
    "rev-parse --show-toplevel"|"config --get remote.origin.url") exec "$REAL_GIT" "$@" ;;
  esac
fi`,
		"docker": "", "npm": "",
	} {
		body := "#!/bin/sh\n" + script + "\necho \"$0 $*\" >> \"$UNEXPECTED\"\nexit 1\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}

	var requests atomic.Int32
	api := impactServer(t, &requests)
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "token-secret")

	runCLI := func(exit int, requestCount int32, args ...string) string {
		t.Helper()
		before := requests.Load()
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		if args[0] == "impact" {
			cmd.Env = append(os.Environ(), "PATH="+dir, "TMPDIR="+bin)
		}
		var out, diagnostics strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &diagnostics
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		if cmd.ProcessState.ExitCode() != exit || requests.Load()-before != requestCount || strings.Contains(out.String()+diagnostics.String(), "secret") {
			t.Fatalf("%v: exit %d requests %d, %s %s", args, cmd.ProcessState.ExitCode(), requests.Load()-before, out.String(), diagnostics.String())
		}
		if data, err := os.ReadFile(log); !os.IsNotExist(err) {
			t.Fatalf("unexpected subprocess: %s %v", data, err)
		}
		if slices.Contains(args, "--help") {
			return diagnostics.String() + out.String()
		}
		return out.String()
	}
	var doc struct {
		Version                    int
		Producer, Status, Consumer string
		impactScope
	}
	all := runCLI(2, 1, "impact")
	if all != runCLI(2, 1, "impact") {
		t.Fatal("output changed with API order")
	}
	if json.Unmarshal([]byte(all), &doc) != nil || doc.Version != 1 || doc.Producer != "acme/pricing" ||
		doc.Package != "@acme/pricing" || doc.Status != "partial" || doc.Summary.EligibleApps != 2 || doc.Summary.EligibleTargets != 3 ||
		doc.Summary.UnavailableTargets == nil || *doc.Summary.UnavailableTargets != 1 {
		t.Fatal(all)
	}
	if len(doc.Consumers) != 3 || doc.Consumers[0].Repository != "acme/billing" || doc.Consumers[1].Lockfile != "package-lock.json" ||
		doc.Consumers[2].Lockfile != "web/package-lock.json" || doc.Consumers[2].Framework != "jest" || !slices.Equal(doc.Consumers[2].Command, []string{"npm", "test"}) ||
		!slices.Equal(doc.Unknowns, []string{"code_path_coverage", "runtime_readiness", "breakage"}) || len(doc.Gaps) != 1 || doc.Gaps[0].Reason != "verifying" {
		t.Fatal(all)
	}
	t.Log(all)
	human := runCLI(2, 1, "impact", "--human")
	for _, part := range []string{"Eligible apps 2", "verification in progress", "commitkin check --consumer acme/billing", "No tests run"} {
		if !strings.Contains(human, part) {
			t.Fatal(human)
		}
	}
	t.Log(human)
	if help := runCLI(0, 0, "impact", "--help"); !strings.Contains(help, "--consumer") || !strings.Contains(help, "JSON") {
		t.Fatal(help)
	}

	filtered := runCLI(0, 1, "impact", "--consumer", "ACME/store")
	if json.Unmarshal([]byte(filtered), &doc) != nil || doc.Status != "available" || doc.Consumer != "ACME/store" || len(doc.Consumers) != 2 ||
		doc.Consumers[0].Check != "commitkin check --consumer acme/store" || doc.Gaps == nil || len(doc.Gaps) != 0 {
		t.Fatal(filtered)
	}
	t.Log(filtered)
	// Check can fetch only from the local fixture. Its missing workflow makes both targets CI only.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	for i, repo := range []string{"https://user:origin-secret@github.com/acme/pricing.git", repoURL("acme/store", false)} {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), "url.file://"+root+".insteadOf")
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), repo)
	}
	checked := runCLI(2, 1, "check", "--consumer", "ACME/store")
	var check result
	if json.Unmarshal([]byte(checked), &check) != nil || check.Error != "" || len(check.Consumers) != 2 {
		t.Fatal(checked)
	}
	for _, c := range check.Consumers {
		if c.Verdict != "ci_only" || !slices.ContainsFunc(doc.Consumers, func(target impactTarget) bool {
			return target.Repository == c.Repository && target.Lockfile == c.Lockfile
		}) {
			t.Fatal(checked, filtered)
		}
	}

	for _, tc := range []struct {
		filter, status, contains string
		requests                 int32
	}{
		{"acme/pending", "unavailable", "verifying", 1},
		{"acme/none", "empty", `"consumers":[]`, 1},
		{"acme/legacy", "partial", "setup_gaps", 1},
		{"acme/missing", "partial", `"breakage","default_branch"`, 1},
		{"acme/auth", "failed", "token", 1},
		{"acme/unknown", "failed", "no visible package", 1},
		{"acme/error", "failed", "503", 1},
		{"acme/malformed", "failed", "invalid", 1},
		{"acme/duplicate", "failed", "invalid", 1},
		{"acme/mismatch", "failed", "invalid", 1},
		{"bad", "failed", "owner/repo", 0},
	} {
		out := runCLI(2, tc.requests, "impact", "--consumer", tc.filter)
		if !json.Valid([]byte(out)) || !strings.Contains(out, `"status":"`+tc.status+`"`) || !strings.Contains(out, tc.contains) || tc.status == "failed" && strings.Contains(out, "summary") {
			t.Fatal(tc, out)
		}
	}
	t.Setenv("COMMITKIN_TOKEN", "")
	if out := runCLI(2, 0, "impact"); !strings.Contains(out, "set COMMITKIN_TOKEN") {
		t.Fatal(out)
	}
}

func impactServer(t *testing.T, requests *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := requests.Add(1)
		q := req.URL.Query()
		if req.Method != "GET" || req.URL.Path != "/api/cli/consumers" || q.Get("producer") != "acme/pricing" ||
			req.Header.Get("Authorization") != "Bearer token-secret" || req.ContentLength != 0 || strings.Contains(req.URL.RawQuery, "secret") {
			t.Error("unexpected discovery request")
		}
		targets := []consumer{}
		for _, pair := range [][2]string{{"acme/store", "web/"}, {"acme/billing", ""}, {"acme/store", ""}} {
			if q.Get("consumer") == "" || strings.EqualFold(q.Get("consumer"), pair[0]) {
				targets = append(targets, consumer{Repository: pair[0], Branch: "main", Lockfile: pair[1] + "package-lock.json", Framework: "jest", Command: []string{"npm", "test"}})
			}
		}
		if n%2 == 0 {
			slices.Reverse(targets)
		}
		doc := map[string]any{"ecosystem": "npm", "package": "@acme/pricing", "manifest": "package.json", "default_branch": "main", "consumers": targets}
		if q.Get("include_gaps") == "true" {
			doc["gaps"] = []coverageGap{}
		} else if q.Get("consumer") != "ACME/store" {
			t.Error("missing gap request")
		}
		switch q.Get("consumer") {
		case "", "acme/pending":
			doc["gaps"] = []coverageGap{{"acme/pending", "package-lock.json", "verifying"}}
		case "acme/legacy", "acme/missing":
			c := consumer{Repository: q.Get("consumer"), Lockfile: "package-lock.json", Framework: "node", Command: []string{"npm", "test"}}
			if c.Repository == "acme/legacy" {
				delete(doc, "gaps")
				c.Branch = "main"
			}
			doc["consumers"] = []consumer{c}
		case "acme/auth":
			http.Error(w, "response-secret", 401)
			return
		case "acme/unknown":
			http.Error(w, "response-secret", 404)
			return
		case "acme/error":
			http.Error(w, "response-secret", 503)
			return
		case "acme/malformed":
			io.WriteString(w, `{"consumers":[]} response-secret`)
			return
		case "acme/mismatch":
			doc["gaps"] = []coverageGap{{"other/response-secret", "package-lock.json", "verifying"}}
		case "acme/duplicate":
			gap := coverageGap{"acme/duplicate", "package-lock.json", "verifying"}
			doc["gaps"] = []coverageGap{gap, gap}
		}
		json.NewEncoder(w).Encode(doc)
	}))
}
