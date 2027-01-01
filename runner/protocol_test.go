package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestErrorCodes(t *testing.T) {
	wrapped := fail("image_unavailable", errImageUnavailable)
	if got := errorCode(wrapped); got != "image_unavailable" {
		t.Fatalf("code %q", got)
	}
	if !errors.Is(wrapped, errImageUnavailable) {
		t.Fatal("the local CLI still needs to recognize an unavailable image")
	}
	if got := errorCode(context.DeadlineExceeded); got != "timed_out" {
		t.Fatalf("deadline code %q", got)
	}
	if got := errorCode(errors.New("boom")); got != "runner_error" {
		t.Fatalf("fallback code %q", got)
	}
	if fail("build_failed", nil) != nil {
		t.Fatal("a nil error must stay nil")
	}
	if detail := errorDetail(errors.New(strings.Repeat("é", 2000))); len([]rune(detail)) != 1024 {
		t.Fatalf("detail length %d", len([]rune(detail)))
	}
}

func TestInputsRequireAKnownEcosystem(t *testing.T) {
	for _, ecosystem := range []string{"", "cobol"} {
		c := inputs{packageFields: packageFields{Ecosystem: ecosystem, Package: "g", Manifest: "g.gemspec"}, Lockfile: "Gemfile.lock", Command: []string{"rake"}}
		if _, err := compare(t.Context(), c, settings{}, sources{}); errorCode(err) != "invalid_inputs" {
			t.Fatalf("ecosystem %q: %v", ecosystem, err)
		}
	}
}

func TestInputsMustMatchTheEcosystemsFiles(t *testing.T) {
	for _, pkg := range []struct{ ecosystem, manifest, lockfile, framework string }{
		{"npm", "package.json", "Cargo.lock", "node"},
		{"npm", "package.json", "package-lock.json", "pytest"},
		{"rubygems", "package.json", "Gemfile.lock", ""},
	} {
		c := inputs{packageFields: packageFields{Ecosystem: pkg.ecosystem, Package: "g", Manifest: pkg.manifest}, Lockfile: pkg.lockfile, Framework: pkg.framework, Command: []string{"test"}}
		if _, err := compare(t.Context(), c, settings{}, sources{}); errorCode(err) != "invalid_inputs" {
			t.Fatalf("%v: %v", pkg, err)
		}
	}
}

func TestRequestsIdentifyTheRunnerVersion(t *testing.T) {
	var agent string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { agent = r.UserAgent() }))
	defer api.Close()

	resp, err := request(t.Context(), httpClient(), "GET", api.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if agent != "commitkin/"+version {
		t.Fatalf("user agent %q", agent)
	}
}

func TestCIReportsTheFailureCode(t *testing.T) {
	reported := make(chan map[string]any, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			io.WriteString(w, `{"value":"oidc"}`)
		case "/runner/id/inputs":
			io.WriteString(w, `{"base":"https://example.com/base.tar","candidate":"https://codeload.github.com/a","consumer":"https://codeload.github.com/b","ecosystem":"rubygems","package":"g","manifest":"g.gemspec","lockfile":"Gemfile.lock","command":["bundle","exec","rspec"]}`)
		case "/runner/id/result":
			var body struct{ Report map[string]any }
			json.NewDecoder(r.Body).Decode(&body)
			reported <- body.Report
		}
	}))
	defer api.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", api.URL+"/token")

	if err := runCI(t.Context(), ciSession{httpClient(), api.URL, "id"}, time.Hour); err == nil {
		t.Fatal("expected the archive check to fail")
	}
	report := <-reported
	if report["error"] != "archive_unavailable" || !strings.Contains(report["detail"].(string), "GitHub source archive") {
		t.Fatalf("report %v", report)
	}
}

func TestPostgresRunsWithoutExtraPrivileges(t *testing.T) {
	args := postgresArgs("db", "label", "net", "secret", "postgres:18")
	for _, flag := range []string{"--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=256", "--memory=1g", "POSTGRES_PASSWORD=secret", "/var/lib/postgresql", "PGDATA=/var/lib/postgresql/commitkin"} {
		if !slices.Contains(args, flag) {
			t.Fatalf("missing %s in %v", flag, args)
		}
	}
	if slices.Contains(args, "POSTGRES_PASSWORD=local") {
		t.Fatal("password must be random per attempt")
	}
}

// fakeDocker puts a docker executable on PATH that records its arguments and fails `run`.
func fakeDocker(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\ncase \"$1\" in run) exit 1;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestMountedSuitesAreReadableByContainerUsers(t *testing.T) {
	for name, eco := range ecosystems {
		t.Run(name, func(t *testing.T) {
			path, err := eco.installSuite(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			err = filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if info.Mode()&0004 == 0 || (entry.IsDir() && info.Mode()&0001 == 0) {
					t.Errorf("%s is inaccessible to the container: %v", path, info.Mode())
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGemBuildRunsSandboxedAndReportsBuildFailure(t *testing.T) {
	log := fakeDocker(t)
	r := runtime{work: t.TempDir(), suite: "/suite.rb", image: "sha256:image", label: "commitkin-test", config: inputs{packageFields: packageFields{Ecosystem: "rubygems", Package: "g", Manifest: "g.gemspec"}}}

	_, err := r.side(t.Context(), "base", "/base.tar", "/consumer.tar")

	if errorCode(err) != "build_failed" {
		t.Fatalf("code %q from %v", errorCode(err), err)
	}
	calls, _ := os.ReadFile(log)
	for _, flag := range []string{"--network none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=512", "--memory=3g", "--volume /output"} {
		if !strings.Contains(string(calls), flag) {
			t.Fatalf("build missing %s: %s", flag, calls)
		}
	}
}
