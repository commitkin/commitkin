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
import ("log"; "math/rand"; "testing"; "time"; lib "example.org/upstream/v2")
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
func TestTimestampedFailure(t *testing.T){
	start := time.Now()
	time.Sleep(time.Duration(2+rand.Intn(5)) * time.Millisecond)
	now := time.Now()
	log.Printf("GET /payments status=500 at %s (%s)", now.UTC().Format(time.RFC3339Nano), time.Since(start))
	t.Fatalf("expected status 200, got 500 at %s", now.String())
}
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
	t.Run("repeated timestamped failure", func(t *testing.T) {
		s, err := testSelection([]string{"go", "test", "-run", "^TestTimestampedFailure$", "-tags=payments", "."})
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
			if err != nil || len(r.Failures) != 1 || !strings.Contains(r.Failures[0], "expected status 200, got 500") || !strings.Contains(r.Failures[0], "consumer_test.go:") {
				t.Fatalf("report %+v, err %v", r, err)
			}
			signatures = append(signatures, r.Failures[0])
		}
		if signatures[0] != signatures[1] || signatures[1] != signatures[2] {
			t.Fatalf("the same timestamped failure produced different signatures:\n%s\n%s\n%s", signatures[0], signatures[1], signatures[2])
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

func TestStableOutput(t *testing.T) {
	t.Run("normalizes dynamic timestamps and durations identically", func(t *testing.T) {
		cases := []struct {
			name, a, b, want string
		}{
			{
				name: "RFC3339 Z and fractional seconds",
				a:    `client_test.go:42: response={"created_on":"2026-12-28T20:15:01Z","status":500}`,
				b:    `client_test.go:42: response={"created_on":"2026-12-28T20:15:09.123456789Z","status":500}`,
				want: `client_test.go:42: response={"created_on":"<timestamp>","status":500}`,
			},
			{
				name: "RFC3339 with timezone offsets",
				a:    `time=2026-12-28T20:15:01.123-04:00 level=ERROR msg="request failed"`,
				b:    `time=2026-12-28T21:15:02.987+02:00 level=ERROR msg="request failed"`,
				want: `time=<timestamp> level=ERROR msg="request failed"`,
			},
			{
				name: "ISO-8601 compact offset",
				a:    "2026-12-28T20:15:01.123-0400\tERROR\tclient.go:19\tfailed",
				b:    "2026-12-28T20:15:09.987+0000\tERROR\tclient.go:19\tfailed",
				want: "<timestamp>\tERROR\tclient.go:19\tfailed",
			},
			{
				name: "space-separated timestamps with and without fractional seconds",
				a:    `query failed at 2026-12-28 20:15:01: expected 1 row`,
				b:    `query failed at 2026-12-28 20:15:09.456789: expected 1 row`,
				want: `query failed at <timestamp>: expected 1 row`,
			},
			{
				name: "Go log timestamps",
				a:    `2026/12/28 20:15:01 client.go:42: unexpected status 500`,
				b:    `2026/12/28 20:15:09.654321 client.go:42: unexpected status 500`,
				want: `<timestamp> client.go:42: unexpected status 500`,
			},
			{
				name: "Go time.Time.String with monotonic clock",
				a:    `expected: 2026-12-28 20:15:01.123456789 +0000 UTC m=+0.001234567, actual: 2026-12-28 20:15:01.234567890 -0400 EDT m=-0.009876543`,
				b:    `expected: 2026-12-28 20:15:09.999999999 +0000 UTC m=+1.234567890, actual: 2026-12-28 20:15:10.000000001 +0000 Local m=+2.345678901`,
				want: `expected: <timestamp>, actual: <timestamp>`,
			},
			{
				name: "Go time.Time.String without monotonic clock",
				a:    `ProcessedOn: 2026-12-28 20:15:01.123 +0000 UTC`,
				b:    `ProcessedOn: 2026-12-28 20:15:09.987 +0000 +0000`,
				want: `ProcessedOn: <timestamp>`,
			},
			{
				name: "Go time.Time.String in local timezone without monotonic clock",
				a:    `ProcessedOn: 2026-12-28 20:15:01.123 -0400 EDT`,
				b:    `ProcessedOn: 2026-12-28 20:15:09.987 -0400 EDT`,
				want: `ProcessedOn: <timestamp> EDT`,
			},
			{
				name: "standalone 9-digit monotonic reading",
				a:    `monotonic= m=+0.001234567`,
				b:    `monotonic= m=-12.987654321`,
				want: `monotonic= m=?`,
			},
			{
				name: "HTTP RFC1123 Date header",
				a:    `Date: Mon, 28 Dec 2026 20:15:01 GMT`,
				b:    `Date: Tue, 29 Dec 2026 03:04:05 +0000`,
				want: `Date: <timestamp>`,
			},
			{
				name: "key-labeled epoch ms us ns and fractional seconds",
				a:    `{"timestamp":1735416901123,"ts":1735416901.123456} unix_nano=1735416901123456789 Timestamp: (int64) 1735416901123456`,
				b:    `{"timestamp":1735416999999,"ts":1735416999.987654} unix_nano=1735416999987654321 Timestamp: (int64) 1735416999987654`,
				want: `{"timestamp":<timestamp>,"ts":<timestamp>} unix_nano=<timestamp> Timestamp: (int64) <timestamp>`,
			},
			{
				name: "quoted key-labeled epoch ms",
				a:    `"timestamp": "1735416901123"`,
				b:    `"timestamp": "1735416999999"`,
				want: `"timestamp": "<timestamp>"`,
			},
			{
				name: "parenthesized and bare Go durations",
				a:    `request failed (0.12s) retry (123ms) wait (2s) took 12.34ms, 1.234s, 456µs, 789μs, 321us, 99ns, 1m2.345s, 1h2m3s, diff=-0.005s.`,
				b:    `request failed (0.98s) retry (456ms) wait (5s) took 98.76ms, 9.876s, 123µs, 456μs, 654us, 12ns, 2m9.876s, 3h4m5s, diff=-1.234s.`,
				want: `request failed (<duration>) retry (<duration>) wait (<duration>) took <duration>, <duration>, <duration>, <duration>, <duration>, <duration>, <duration>, <duration>, diff=<duration>.`,
			},
			{
				name: "adjacent comma-separated durations",
				a:    `timings=12.34ms,56.78ms`,
				b:    `timings=99.01ms,0.12s`,
				want: `timings=<duration>,<duration>`,
			},
			{
				name: "Go time.Time.String pointer in spew output",
				a:    `(*time.Time)(0xc0001a2000)(2026-12-28 20:15:01.123456789 +0000 UTC m=+0.001234567)`,
				b:    `(*time.Time)(0xc0009f4080)(2026-12-28 20:15:09.987654321 +0000 UTC m=+1.234567890)`,
				want: `(*time.Time)(0x?)(<timestamp>)`,
			},
			{
				name: "space-separated timestamp followed by 5-digit negative number",
				a:    `2026-12-28 20:15:01 -12345`,
				b:    `2026-12-28 20:15:09 -12345`,
				want: `<timestamp> -12345`,
			},
			{
				name: "panic goroutine IDs wait durations and addresses",
				a:    `goroutine 42 [chan receive, 2 minutes]: created by pkg.run in goroutine 19 at 0xc000123400`,
				b:    `goroutine 99 [chan receive, 5 minutes]: created by pkg.run in goroutine 77 at 0xc000999999`,
				want: `goroutine [chan receive]: created by pkg.run in goroutine at 0x?`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gotA := stableOutput(tc.a)
				gotB := stableOutput(tc.b)
				if gotA != tc.want {
					t.Fatalf("stableOutput(%q) =\n  %q\nwant:\n  %q", tc.a, gotA, tc.want)
				}
				if gotA != gotB {
					t.Fatalf("inputs did not normalize identically:\n  a: %q\n  b: %q", gotA, gotB)
				}
			})
		}
	})

	t.Run("preserves distinct failures and non-dynamic tokens", func(t *testing.T) {
		distinct := []struct {
			name, a, b string
			unchanged  bool
		}{
			{
				name:      "different assertion values",
				a:         `expected: 200, actual: 500`,
				b:         `expected: 200, actual: 404`,
				unchanged: true,
			},
			{
				name: "different error messages",
				a:    `2026-12-28T20:15:01Z connection refused`,
				b:    `2026-12-28T20:15:01Z unexpected EOF`,
			},
			{
				name:      "different line numbers",
				a:         `client_test.go:42: expected status 200`,
				b:         `client_test.go:43: expected status 200`,
				unchanged: true,
			},
			{
				name: "different log levels after offset timestamp",
				a:    `2026-12-28 20:15:01 +0000 ERROR request failed`,
				b:    `2026-12-28 20:15:01 +0000 WARN request failed`,
			},
			{
				name:      "semantic version numbers and dotted tokens",
				a:         `expected v1.2.3, go1.27.5, 1.2.3s, v1.2s`,
				b:         `expected v1.2.4, go1.27.6, 1.2.4s, v1.3s`,
				unchanged: true,
			},
			{
				name:      "bare integer seconds HTTP status plurals and decades",
				a:         `retries on 500s since 1990s with timeout 5s`,
				b:         `retries on 400s since 2000s with timeout 10s`,
				unchanged: true,
			},
			{
				name:      "filenames identifiers and hyphenated labels containing duration units",
				a:         `123ms.go:10 foo123ms foo-123ms 100ms-bucket 10ms-20ms`,
				b:         `456ms.go:10 foo456ms foo-456ms 200ms-bucket 30ms-40ms`,
				unchanged: true,
			},
			{
				name:      "bare dates without time",
				a:         `"expiry_date":"2026-12-28"`,
				b:         `"expiry_date":"2026-12-29"`,
				unchanged: true,
			},
			{
				name:      "unlabeled epoch-sized numbers and Snowflake IDs",
				a:         `expected 1735416901123 id=1735416901123456789 counts=1735416901123`,
				b:         `expected 1735416901999 id=1735416901999999999 counts=1735416901999`,
				unchanged: true,
			},
			{
				name:      "small or non-epoch timestamp values and dotted non-timestamps",
				a:         `timestamp=42 ts=1735416901.123.456 m=+1.5`,
				b:         `timestamp=43 ts=1735416901.123.789 m=+2.5`,
				unchanged: true,
			},
		}
		for _, tc := range distinct {
			t.Run(tc.name, func(t *testing.T) {
				gotA := stableOutput(tc.a)
				gotB := stableOutput(tc.b)
				if tc.unchanged && (gotA != tc.a || gotB != tc.b) {
					t.Fatalf("non-dynamic tokens were modified:\n  a: %q -> %q\n  b: %q -> %q", tc.a, gotA, tc.b, gotB)
				}
				if gotA == gotB {
					t.Fatalf("distinct failures collapsed to %q:\n  a: %q\n  b: %q", gotA, tc.a, tc.b)
				}
			})
		}
	})
}

func TestOrderedPackagesPreservesCoverage(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")

	const target = "example.org/upstream/v2"
	writeFixture(t, "go.mod", "module example.org/app\ngo 1.26\nrequire "+target+" v2.0.0\nreplace "+target+" => ./lib\n")
	writeFixture(t, "lib/go.mod", "module "+target+"\ngo 1.26\n")
	writeFixture(t, "lib/lib.go", "package lib\nconst Value = 1\n")
	writeFixture(t, "a_low/low.go", "package low\nimport lib \""+target+"\"\nfunc Low() int { return lib.Value }\n")
	writeFixture(t, "a_low/low_test.go", "package low\nimport \"testing\"\nfunc TestLow(t *testing.T) { if Low() != 1 { t.Fail() } }\n")
	writeFixture(t, "m_mid/mid.go", "package mid\nfunc Mid() int { return 2 }\n")
	writeFixture(t, "m_mid/mid_test.go", "package mid\nimport \"testing\"\nfunc TestMid(t *testing.T) { if Mid() != 2 { t.Fail() } }\n")
	writeFixture(t, "z_high/high.go", "package high\nimport lib \""+target+"\"\nfunc High() int { return lib.Value }\n")
	writeFixture(t, "z_high/high_test.go", "package high\nimport \"testing\"\nfunc TestHigh(t *testing.T) { if High() != 1 { t.Fail() } }\n")

	s, err := testSelection([]string{"go", "test", "./..."})
	if err != nil {
		t.Fatal(err)
	}
	s.priorityPackages = []string{"example.org/app/z_high"}
	c, err := s.eligible(target)
	if err != nil {
		t.Fatal(err)
	}
	ordered := s.orderedPackages(c)
	want := []string{"example.org/app/z_high", "example.org/app/a_low", "example.org/app/m_mid"}
	if strings.Join(ordered, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected package priority order:\n got: %v\nwant: %v", ordered, want)
	}
	r, err := s.run(c)
	if err != nil || r.Passed != 2 || len(r.Failures) != 0 {
		t.Fatalf("expected all eligible packages to run and pass, got %+v err=%v", r, err)
	}

	// Explicitly selected packages outside the main module must also be preserved.
	sWithStd, err := testSelection([]string{"go", "test", "./...", "errors"})
	if err != nil {
		t.Fatal(err)
	}
	sWithStd.priorityPackages = []string{"example.org/app/z_high"}
	cWithStd, err := sWithStd.eligible(target)
	if err != nil {
		t.Fatal(err)
	}
	orderedWithStd := sWithStd.orderedPackages(cWithStd)
	wantWithStd := []string{"example.org/app/z_high", "example.org/app/a_low", "errors", "example.org/app/m_mid"}
	if strings.Join(orderedWithStd, ",") != strings.Join(wantWithStd, ",") {
		t.Fatalf("expected external package errors to be preserved:\n got: %v\nwant: %v", orderedWithStd, wantWithStd)
	}
}
