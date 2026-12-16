package main

import (
	"archive/tar"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStructuredExecutionCounts(t *testing.T) {
	digest := strings.Repeat("a", 64)
	record, _ := json.Marshal(attempt{Artifact: digest, Installed: digest, Dependencies: digest})
	setup := "COMMITKIN_PACKAGE " + string(record) + "\nCOMMITKIN_TEST_START\nCOMMITKIN_RESULTS "
	for _, tc := range []struct {
		report string
		code   int
		want   int
	}{
		{`{"passed":2,"failures":[]}`, 0, 2},
		{`{"passed":0,"failures":["downstream build failed"]}`, 1, 0},
		{`{"passed":1,"failures":["compiler error","second diagnostic"]}`, 1, 0},
	} {
		a, err := structuredResult(setup+tc.report, tc.code, digest)
		if err != nil || a.Tests != tc.want {
			t.Fatalf("%s: %+v %v", tc.report, a, err)
		}
		data, err := json.Marshal(a)
		if err != nil || strings.Contains(string(data), `"tests":`) != (tc.want > 0) {
			t.Fatalf("unexpected execution count: %s %v", data, err)
		}
	}
}

func TestNpmEvidence(t *testing.T) {
	digest := strings.Repeat("a", 64)
	record, _ := json.Marshal(attempt{Artifact: digest, Installed: digest, Dependencies: digest})
	setup := "COMMITKIN_PACKAGE " + string(record) + "\nCOMMITKIN_TEST_START\n"
	for _, tc := range []struct {
		report string
		code   int
		status string
	}{
		{`{"passed":0,"failures":[]}`, 0, ""}, {`{"passed":4,"failures":[]}`, 1, ""},
		{`{"passed":3,"failures":["checkout: wrong price"]}`, 0, ""},
		{`{"passed":2,"failures":[]}`, 0, "pass"}, {`{"passed":0,"failures":["checkout: wrong price"]}`, 1, "fail"},
	} {
		a, err := structuredResult(setup+"COMMITKIN_RESULTS "+tc.report, tc.code, digest)
		if a.Status != tc.status || (err == nil) != (tc.status != "") {
			t.Fatalf("%s: %+v %v", tc.report, a, err)
		}
	}
	if _, err := structuredResult(setup+"COMMITKIN_RESULTS "+`{"passed":1}`, 0, strings.Repeat("b", 64)); err == nil {
		t.Fatal("accepted wrong artifact")
	}
	// unittest writes progress dots to stderr, which can precede the stdout marker on its line.
	if a, err := structuredResult(setup+"F"+"COMMITKIN_RESULTS "+`{"passed":0,"failures":["total: expected 42"]}`, 1, digest); err != nil || a.Status != "fail" {
		t.Fatalf("marker after stderr output: %+v %v", a, err)
	}
	pass, err := structuredResult(setup+"COMMITKIN_RESULTS "+`{"passed":1,"failures":[]}`, 0, digest)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := structuredResult(setup+"COMMITKIN_RESULTS "+`{"passed":0,"failures":["total: expected 42"]}`, 1, digest)
	if err != nil {
		t.Fatal(err)
	}
	result := evidence{Base: []attempt{pass}, Candidate: []attempt{failed, pass}}
	if verdict, _ := result.verdict(); verdict != "flaky" {
		t.Fatalf("unstable npm failure classified as %s", verdict)
	}
	changed := pass
	changed.Dependencies = strings.Repeat("c", 64)
	result.Candidate = []attempt{changed}
	if verdict, reason := result.verdict(); verdict != "incomplete" || reason != "dependencies_changed" {
		t.Fatalf("changed npm tree: %s, %s", verdict, reason)
	}
}

func sourceArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	return prefixedArchive(t, "source/", files)
}

func prefixedArchive(t *testing.T, prefix string, files map[string]string) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "source.tar"))
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(file)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: prefix + name, Mode: 0644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return file.Name()
}

func TestNpmFrameworksInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_NPM_DOCKER") != "1" {
		t.Skip("set COMMITKIN_NPM_DOCKER=1 to run the offline package comparisons")
	}
	ctx := t.Context()
	dir := t.TempDir()
	manifest := `{"name":"consumer","version":"1.0.0","dependencies":{"is-number":"7.0.0"},"devDependencies":{"jest":"30.2.0","vitest":"3.2.4"},"scripts":{"test":"node --test answer.test.js","jest":"jest","vitest":"vitest"}}`
	image := randomName()
	dockerfile := "FROM node:26-bookworm\nWORKDIR /fixture\nCOPY package.json .\nRUN npm install -g typescript@5.9.3 && npm install --lockfile-version=2 --include=dev --no-audit --no-fund && rm -rf node_modules\n"
	for name, data := range map[string]string{"Dockerfile": dockerfile, "package.json": manifest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := docker(ctx, "build", "-qt", image, dir); err != nil {
		t.Fatal(err)
	}
	defer cleanupDocker("image", "rm", image)
	id, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", image).Output()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := exec.Command("docker", "run", "--rm", image, "cat", "/fixture/package-lock.json").Output()
	if err != nil {
		t.Fatal(err)
	}
	pack := func(source string) string {
		return sourceArchive(t, map[string]string{
			"package.json": `{"name":"is-number","version":"7.0.0","main":"index.js","files":["index.js"],"scripts":{"prepack":"tsc index.ts --module commonjs"}}`,
			"index.ts":     source})
	}
	base, candidate := pack("export function answer(): number {return 42}"), pack("export function answer(): number {return 17}")
	// Removing the export breaks consumer test files that call it while loading.
	removed := pack("export function total(): number {return 42}")
	for _, framework := range []string{"node", "jest", "vitest"} {
		t.Run(framework, func(t *testing.T) {
			command := []string{"npm", "run", framework}
			test := "const {answer}=require('is-number');test('answer',()=>expect(answer()).toBe(42));"
			if framework == "node" {
				command = []string{"npm", "test"}
				test = "const test=require('node:test');const assert=require('node:assert/strict');test('answer',()=>assert.equal(require('is-number').answer(),42));"
			}
			if framework == "vitest" {
				test = "import {test,expect} from 'vitest'; import {answer} from 'is-number'; test('answer',()=>expect(answer()).toBe(42));"
			}
			consumer := sourceArchive(t, map[string]string{"app/package.json": manifest, "app/package-lock.json": string(lock), "app/answer.test.js": test})
			c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Lockfile: "app/package-lock.json", Framework: framework, Command: command}
			e, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true}, sources{base, candidate, consumer})
			if verdict, why := e.verdict(); err != nil || verdict != "regression" {
				t.Fatalf("expected a regression; got %s (%s): %v", verdict, why, err)
			}
		})
	}
	for _, framework := range []string{"node", "jest", "vitest"} {
		t.Run(framework+" test file that cannot load", func(t *testing.T) {
			command := []string{"npm", "run", framework}
			test := "const {answer}=require('is-number');const value=answer();test('answer',()=>expect(value).toBe(42));"
			if framework == "node" {
				command = []string{"npm", "test"}
				test = "const {answer}=require('is-number');const value=answer();const test=require('node:test');const assert=require('node:assert/strict');test('answer',()=>assert.equal(value,42));"
			}
			if framework == "vitest" {
				test = "import {test,expect} from 'vitest'; import {answer} from 'is-number'; const value=answer(); test('answer',()=>expect(value).toBe(42));"
			}
			consumer := sourceArchive(t, map[string]string{"package.json": manifest, "package-lock.json": string(lock), "answer.test.js": test})
			c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Lockfile: "package-lock.json", Framework: framework, Command: command}
			e, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true}, sources{base, removed, consumer})
			if verdict, why := e.verdict(); err != nil || verdict != "regression" {
				t.Fatalf("expected a regression; got %s (%s): %v", verdict, why, err)
			}
			if failure := e.Candidate[0].Failure; !strings.Contains(failure, "failed to run") || !strings.Contains(failure, "answer") {
				t.Fatalf("load failure lacks its cause: %s", failure)
			}
		})
	}
	t.Run("setup replaces the target", func(t *testing.T) {
		consumer := sourceArchive(t, map[string]string{"package.json": manifest, "package-lock.json": string(lock), "answer.test.js": "const test=require('node:test');test('answer',()=>{})"})
		c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Framework: "node", Lockfile: "package-lock.json", Command: []string{"npm", "test"}, Verify: true}
		patch := `echo 'exports.answer=()=>42' > node_modules/is-number/index.js`
		_, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true, Setup: patch}, sources{base, base, consumer})
		if err == nil {
			t.Fatal("setup changed the installed target after verification")
		}
	})
	t.Run("setup adds a file to the target", func(t *testing.T) {
		consumer := sourceArchive(t, map[string]string{"package.json": manifest, "package-lock.json": string(lock), "answer.test.js": "const test=require('node:test');test('answer',()=>{})"})
		c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Framework: "node", Lockfile: "package-lock.json", Command: []string{"npm", "test"}, Verify: true}
		_, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true, Setup: "touch node_modules/is-number/extra.js"}, sources{base, base, consumer})
		if err == nil {
			t.Fatal("setup added a file to the installed target without failing verification")
		}
	})
	t.Run("setup edits a dependency differently each attempt", func(t *testing.T) {
		consumer := sourceArchive(t, map[string]string{"package.json": manifest, "package-lock.json": string(lock), "answer.test.js": "const test=require('node:test');test('answer',()=>{})"})
		c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Framework: "node", Lockfile: "package-lock.json", Command: []string{"npm", "test"}}
		e, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true, Setup: "date +%s%N >> node_modules/jest/README.md"}, sources{base, base, consumer})
		if verdict, reason := e.verdict(); err != nil || verdict != "incomplete" || reason != "dependencies_changed" {
			t.Fatalf("expected changed dependencies; got %s (%s): %v", verdict, reason, err)
		}
	})
	t.Run("skipped only", func(t *testing.T) {
		consumer := sourceArchive(t, map[string]string{"package.json": manifest, "package-lock.json": string(lock), "answer.test.js": "require('node:test').skip('later',()=>{})"})
		c := inputs{packageFields: packageFields{Ecosystem: "npm", Package: "is-number", Manifest: "package.json"}, Framework: "node", Lockfile: "package-lock.json", Command: []string{"npm", "test"}, Verify: true}
		_, err := compare(ctx, c, settings{Image: strings.TrimSpace(string(id)), Prepared: true}, sources{base, base, consumer})
		if errorCode(err) != "unrecognized_output" {
			t.Fatalf("expected skipped suite to be inconclusive: %v", err)
		}
	})
}
