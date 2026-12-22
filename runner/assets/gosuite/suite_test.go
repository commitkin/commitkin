package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestGoTestEvidence(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	const target = "example.org/upstream/v2"
	writeFixture(t, "go.mod", "module example.org/app\ngo 1.25\nrequire "+target+" v2.0.0\nreplace "+target+" => ./lib\n")
	writeFixture(t, "lib/go.mod", "module "+target+"\ngo 1.25\n")
	writeFixture(t, "lib/lib.go", "package lib\nconst Value = 1\n")
	writeFixture(t, "consumer.go", "package app\n")
	writeFixture(t, "consumer_test.go", `//go:build payments

package app_test
import ("math/rand"; "testing"; lib "example.org/upstream/v2")
func TestPass(t *testing.T){ if lib.Value != 1 { t.Fatal("price changed") } }
func TestFail(t *testing.T){ t.Fatal("invalid total") }
func TestSkip(t *testing.T){ t.Run("pending", func(t *testing.T){t.Skip("pending")}) }
// Vary the heap and goroutine IDs between runs, as an ordinary suite's scheduling would.
func TestPanic(t *testing.T){
	for range rand.Intn(64) { go func(){}() }
	_ = make([]byte, rand.Intn(1<<20))
	explode(new([64]byte))
}
//go:noinline
func explode(total *[64]byte){ panic("nil total") }
`)
	writeFixture(t, "other/other_test.go", `package other
import "testing"
func TestPass(t *testing.T){}
`)
	for _, tc := range []struct {
		name, expr string
		passed     int
		failure    string
	}{
		{"pass", "^TestPass$", 1, ""}, {"named failure", "^TestFail$", 0, "invalid total"},
		{"no tests", "^TestMissing$", 0, ""}, {"skip only", "^TestSkip$", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := testSelection([]string{"go", "test", "-run", tc.expr, "./...", "-tags=payments"})
			if err != nil {
				t.Fatal(err)
			}
			c, err := s.eligible(target)
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.run(c)
			if tc.name == "pass" && (len(r.passedIDs) != 1 || r.passedIDs[0] != "example.org/app TestPass") || tc.name == "skip only" && r.skipped != 1 {
				t.Fatalf("unexpected migration evidence %+v", r)
			}
			if err != nil || r.Passed != tc.passed || (tc.failure == "" && len(r.Failures) != 0) || !strings.Contains(strings.Join(r.Failures, " "), tc.failure) {
				t.Fatalf("report %+v, err %v", r, err)
			}
		})
	}
	for _, args := range [][]string{{"go", "test", "./other"}, {"go", "test", "./..."}} {
		s, err := testSelection(args)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.eligible(target); err == nil {
			t.Fatalf("accepted packages without active target import: %v", args)
		}
	}
	t.Run("repeated panic", func(t *testing.T) {
		s, err := testSelection([]string{"go", "test", "-run", "^TestPanic$", "-tags=payments", "."})
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.eligible(target)
		if err != nil {
			t.Fatal(err)
		}
		var signatures []string
		for range 3 {
			r, err := s.run(c)
			if err != nil || len(r.Failures) != 1 || !strings.Contains(r.Failures[0], "nil total") || !strings.Contains(r.Failures[0], "consumer_test.go:") {
				t.Fatalf("report %+v, err %v", r, err)
			}
			signatures = append(signatures, r.Failures[0])
		}
		if signatures[0] != signatures[1] || signatures[1] != signatures[2] {
			t.Fatalf("the same panic produced different signatures:\n%s\n%s\n%s", signatures[0], signatures[1], signatures[2])
		}
	})
	s, _ := testSelection([]string{"go", "test", "-tags=payments", "."})
	writeFixture(t, "vet.go", "package app\nimport \"fmt\"\nfunc vet() { fmt.Printf(\"%d\", \"oops\") }\n")
	c, err := s.eligible(target)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.run(c); err == nil || len(r.Failures) != 0 {
		t.Fatalf("vet failure became regression evidence: %+v", r)
	}
	if err := os.Remove("vet.go"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, "consumer_test.go", `package app_test
import ("testing"; lib "example.org/upstream/v2")
func TestPrice(t *testing.T){ _ = lib.Removed }
`)
	c, err = s.eligible(target)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r, err := s.run(c)
		if err != nil || len(r.Failures) != 1 || !strings.Contains(r.Failures[0], "Downstream build failed · example.org/app · ") || !strings.Contains(r.Failures[0], "undefined: lib.Removed") {
			t.Fatalf("unconfirmed compiler evidence: %+v, %v", r, err)
		}
	}

	writeFixture(t, "consumer_test.go", `package app
import ("testing"; lib "example.org/upstream/v2")
func TestPrice(t *testing.T){ _ = lib.Value; missing() }
`)
	writeFixture(t, "native.go", "package app\nfunc missing()\n")
	writeFixture(t, "native.s", "// no implementation\n")
	c, err = s.eligible(target)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.run(c); err == nil || len(r.Failures) != 0 {
		t.Fatalf("link failure became regression evidence: %+v", r)
	}
}

func TestCommandFlags(t *testing.T) {
	for _, args := range [][]string{{"go", "test", "-exec", "other"}, {"go", "test", "-mod=vendor"}, {"go", "test", "-count=0"}, {"go", "test", "../other"}, {"go", "test", "-run"}} {
		if _, err := testSelection(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestGraphFingerprint(t *testing.T) {
	local := t.TempDir()
	version := selectedModule{Path: "example.org/target", Version: "v1.2.0", Replace: &selectedModule{Dir: "/target"}}
	other := selectedModule{Path: "example.org/other", Version: "v1.0.0", Replace: &selectedModule{Dir: local, Path: "./other"}}
	graph := []selectedModule{version, other}
	writeFixture(t, filepath.Join(local, "other.go"), "package other")
	before, selected, err := fingerprint(graph, version.Path, "/target")
	if err != nil || selected != "v1.2.0" {
		t.Fatal(selected, err)
	}
	writeFixture(t, filepath.Join(local, "other.go"), "package newer")
	after, _, err := fingerprint(graph, version.Path, "/target")
	if err != nil || before == after {
		t.Fatal("missing dependency drift", err)
	}
	if _, _, err := fingerprint(graph, version.Path, "/another"); err == nil {
		t.Fatal("accepted different target directory")
	}
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	graph[1].Replace = nil
	if _, _, err := fingerprint(graph, version.Path, "/target"); err == nil {
		t.Fatal("accepted missing module cache")
	}
}

const (
	targetPath = "example.org/lib"
	clientPath = targetPath + "/client"
	rootPath   = "example.org/app"
)

func pinnedClient(t *testing.T) {
	t.Helper()
	proxy := t.TempDir()
	t.Setenv("GOPROXY", "file://"+proxy)
	dir := proxy + "/" + clientPath + "/@v/v1.0.0"

	manifest := "module " + clientPath + "\ngo 1.26\n"
	writeFixture(t, dir+".mod", manifest)
	writeFixture(t, dir+".info", `{"Version":"v1.0.0","Time":"2025-01-01T00:00:00Z"}`)
	archive, err := os.Create(dir + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(archive)
	for path, data := range map[string]string{
		"go.mod":         manifest,
		"client.go":      "package client\nimport \"example.org/lib/api\"\nconst Value = api.Value\n",
		"client_test.go": "package client\nfunc broken(){ unknown() }\n",
	} {
		f, err := w.Create(clientPath + "@v1.0.0/" + path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}

func passingApp(t *testing.T, imported string) selection {
	t.Helper()
	t.Chdir(t.TempDir())
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOSUMDB", "off")
	mod := "module example.org/app\ngo 1.26\nrequire example.org/lib v1.0.0\nreplace example.org/lib => ./lib\n"
	writeFixture(t, "lib/go.mod", "module "+targetPath+"\ngo 1.26\n")
	writeFixture(t, "lib/api/api.go", "package api\nconst Value = 1\n")
	if imported == clientPath {
		pinnedClient(t)
		mod += "require " + clientPath + " v1.0.0\n"
	}
	writeFixture(t, "go.mod", mod)
	writeFixture(t, "app.go", "package app\nimport x \""+imported+"\"\nconst Value = x.Value\n")
	writeFixture(t, "app_test.go", "package app\nimport \"testing\"\nfunc TestValue(t *testing.T){ if Value!=1 { t.Fail() } }\n")
	if _, err := command("go", "mod", "download", "all"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	s, _ := testSelection([]string{"go", "test", "."})
	s.targetDir, _ = filepath.Abs("lib")
	base, err := s.eligible(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	passed, err := s.run(base)
	if err != nil || passed.Baseline == nil || passed.Passed != 1 || len(passed.Failures) != 0 {
		t.Fatal(passed, err)
	}
	s.base = *passed.Baseline
	return s
}

func expectFailure(t *testing.T, s selection, want string) coverage {
	t.Helper()
	c, err := s.eligible(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.run(c)
	if err != nil || r.Passed != 0 || len(r.Failures) != 1 || !strings.Contains(r.Failures[0], want) {
		t.Fatal(r, err)
	}
	return c
}

func expectInconclusive(t *testing.T, s selection) {
	t.Helper()
	c, err := s.eligible(targetPath)
	if err == nil {
		if r, err := s.run(c); err == nil || len(r.Failures) > 0 {
			t.Fatalf("accepted inconclusive result: %+v", r)
		}
	}
}

func TestRemovedPackage(t *testing.T) {
	s := passingApp(t, targetPath+"/api")
	if err := os.RemoveAll("lib/api"); err != nil {
		t.Fatal(err)
	}
	if removed := s.base.removed(targetPath, s.targetDir); len(removed) != 1 || removed[0] != targetPath+"/api" {
		t.Fatal(removed)
	}
	c := expectFailure(t, s, "Downstream package load failed · example.org/app · app.go:2:8: cannot find module providing package example.org/lib/api")
	without := s
	without.base = baseline{}
	expectInconclusive(t, without)
	without.base.Roots = s.base.Roots
	expectInconclusive(t, without)
	c.removed.Message += " other diagnostic"
	if _, err := s.run(c); err == nil {
		t.Fatal("accepted mismatched loader diagnostic")
	}
	writeFixture(t, "app.go", "package app\nimport x \"example.org/lib/api\"\nconst Value = x.Value\n// changed\n")
	expectInconclusive(t, s)
	writeFixture(t, "app.go", "package app\nimport x \"example.org/lib/api\"\nconst Value = x.Value\n")
	writeFixture(t, "other.go", "package app\nimport _ \"example.org/missing\"\n")
	expectInconclusive(t, s)
	if err := os.Remove("other.go"); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, "lib/api/api.go", "//go:build excluded\n\npackage api\n")
	expectInconclusive(t, s)
}

func TestProducerExclusions(t *testing.T) {
	b := baseline{Imports: map[string][]string{targetPath + "/sub/api": {"key"}}}
	for _, name := range []string{"sub/go.mod", "sub/api/go.mod", "sub/api/excluded.go", "sub/api/README"} {
		dir := t.TempDir()
		writeFixture(t, filepath.Join(dir, name), "")
		if len(b.removed(targetPath, dir)) != 0 {
			t.Fatalf("treated %s as a package removal", name)
		}
	}
}

func TestPinnedDependency(t *testing.T) {
	s := passingApp(t, clientPath)
	writeFixture(t, "lib/api/api.go", "package api\n")
	c := expectFailure(t, s, "undefined: api.Value")
	if len(c.roots) != 1 || !c.roots[rootPath] {
		t.Fatal(c.roots)
	}
	without := s
	without.base = baseline{}
	expectInconclusive(t, without)
	p, ok := c.build(rootPath, clientPath)
	if !ok {
		t.Fatal("missing verified build")
	}
	if _, ok := c.build(rootPath, targetPath+"/api"); ok {
		t.Fatal("accepted target build")
	}
	if _, ok := c.build("example.org/other", clientPath); ok {
		t.Fatal("accepted build outside root closure")
	}
	if _, ok := c.build(rootPath, clientPath+" [other.test]"); ok {
		t.Fatal("accepted wrong test variant")
	}
	delete(c.builds, clientPath)
	if _, err := s.run(c); err == nil {
		t.Fatal("accepted missing build evidence")
	}
	for _, line := range []string{"client_test.go:3:19: undefined: api.Value", "client.go:3:19: undefined: api.Other", "generated.go:3:19: undefined: api.Value"} {
		if cause, err := s.compilerFailure(rootPath, p, []string{filepath.Join(p.Dir, line)}); err != nil || cause != "" {
			t.Fatal(cause, err)
		}
	}
	for _, change := range []func(*selectedModule){
		func(m *selectedModule) { m.Sum = "" },
		func(m *selectedModule) { m.GoModSum = "" },
		func(m *selectedModule) { m.Version = "" },
		func(m *selectedModule) { m.Replace = &selectedModule{} },
		func(m *selectedModule) { m.Dir = t.TempDir() },
	} {
		m := *p.Module
		change(&m)
		altered := p
		altered.Module = &m
		if altered.pinned() {
			t.Fatal("accepted unverified module", m)
		}
	}
	writeFixture(t, "lib/api/api.go", "package api\nconst Value=unknown\n")
	expectInconclusive(t, s)
	writeFixture(t, "lib/api/api.go", "package api\nconst Value=1\n")
	writeFixture(t, "other/other.go", "package other\nconst Value=missing\n")
	writeFixture(t, "other/other_test.go", "package other\nimport \"testing\"\nfunc TestOther(t *testing.T){}\n")
	s.packages = []string{"./..."}
	expectInconclusive(t, s)
}
