package main

import (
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
		if err != nil || len(r.Failures) != 1 || !strings.Contains(r.Failures[0], "Downstream build failed · example.org/app") || !strings.Contains(r.Failures[0], "undefined: lib.Removed") {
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
