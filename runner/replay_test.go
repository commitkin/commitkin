package main

import (
	"context"
	"encoding/json"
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

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The Python fixture builder pins historical tarballs and a prepared Docker image.
// Only the GitHub identity and network endpoints are substituted in this replay.
func TestHistoricalCommands(t *testing.T) {
	dir := os.Getenv("COMMITKIN_REPLAY_DIR")
	if dir == "" {
		t.Skip("use script/compatibility/acceptance.py")
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var d discovery
	if err := json.Unmarshal(read("discovery.json"), &d); err != nil {
		t.Fatal(err)
	}
	var expected map[string]string
	if err := json.Unmarshal(read("expected.json"), &expected); err != nil {
		t.Fatal(err)
	}
	reports := map[string]evidence{}
	received := make(chan evidence, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/cli/consumers":
			if r.Header.Get("Authorization") != "Bearer test" || r.URL.Query().Get("producer") != "replay/producer" {
				http.Error(w, "discovery", 403)
				return
			}
			json.NewEncoder(w).Encode(d)
		case "/oidc":
			if r.URL.Query().Get("audience") != "commitkin-compatibility" || r.Header.Get("Authorization") != "Bearer fixture-request" {
				http.Error(w, "identity", 401)
				return
			}
			io.WriteString(w, `{"value":"fixture-identity"}`)
		default:
			if r.Header.Get("Authorization") != "Bearer fixture-identity" {
				http.Error(w, "unauthorized", 401)
				return
			}
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) != 3 || parts[0] != "runner" {
				http.NotFound(w, r)
				return
			}
			id := parts[1]
			switch parts[2] {
			case "inputs":
				for _, consumer := range d.Consumers {
					if consumer.Repository == "replay/"+id {
						json.NewEncoder(w).Encode(map[string]any{"ecosystem": d.Ecosystem, "package": d.Package, "manifest": d.Manifest, "lockfile": consumer.Lockfile, "command": consumer.Command, "framework": consumer.Framework, "base": "https://codeload.github.com/base.tar", "candidate": "https://codeload.github.com/candidate.tar", "consumer": "https://codeload.github.com/" + id + ".tar"})
						return
					}
				}
				http.NotFound(w, r)
			case "heartbeat":
				w.WriteHeader(204)
			case "result":
				var p struct{ Report evidence }
				if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
					http.Error(w, "bad report", 400)
					return
				}
				received <- p.Report
				w.WriteHeader(204)
			default:
				http.NotFound(w, r)
			}
		}
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	t.Setenv("COMMITKIN_TOKEN", "test")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", api.URL+"/oidc")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "fixture-request")
	cli := exec.Command(os.Getenv("COMMITKIN_REPLAY_BINARY"), "check")
	cli.Dir = filepath.Join(dir, "checkout")
	cli.Stderr = os.Stderr
	bytes, err := cli.Output()
	wantExit := 0
	for _, v := range expected {
		if v == "regression" {
			wantExit = 1
		}
	}
	if cli.ProcessState == nil || cli.ProcessState.ExitCode() != wantExit {
		t.Fatalf("check: %v: %s", err, bytes)
	}
	var local result
	if err := json.Unmarshal(bytes, &local); err != nil {
		t.Fatal(err)
	}
	if len(local.Consumers) != len(expected) {
		t.Fatalf("incomplete local results: %+v", local)
	}
	client := httpClient()
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "codeload.github.com" {
			f, err := os.Open(filepath.Join(dir, filepath.Base(r.URL.Path)))
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: 200, Body: f, Header: http.Header{}}, nil
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	for _, f := range local.Consumers {
		id := strings.TrimPrefix(f.Repository, "replay/")
		t.Setenv("EXECUTION_ID", id)
		if run(context.Background(), []string{"ci"}, client) != 0 {
			t.Fatalf("ci failed for %s", id)
		}
		reports[id] = <-received
		report := reports[id]
		if len(report.Base) != 1 || len(report.Candidate) != 1 || len(report.Retries) != 0 ||
			len(f.Base) != 1 || len(f.Candidate) != 1 || len(f.Retries) != 0 {
			t.Fatalf("%s: expected one run per side, local %+v, CI %+v", id, f, report)
		}
		verdict, _ := report.verdict()
		if f.Verdict != expected[id] || verdict != f.Verdict {
			t.Fatalf("%s: local %+v; CI %s; expected %s", id, f, verdict, expected[id])
		}
		fmt.Printf("Verified local and CI / %s: %s\n", id, verdict)
	}
	data, err := json.Marshal(reports)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ci-reports.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDockerLifecycle(t *testing.T) {
	dir := os.Getenv("COMMITKIN_REPLAY_DIR")
	if dir == "" {
		t.Skip("use script/compatibility/acceptance.py")
	}
	image := os.Getenv("COMMITKIN_RUBYGEMS_IMAGE")
	src := sources{filepath.Join(dir, "base.tar"), filepath.Join(dir, "candidate.tar"), filepath.Join(dir, "activesupport-7.0.8.4.tar")}
	config := inputs{packageFields: packageFields{Ecosystem: "rubygems", Package: "concurrent-ruby", Manifest: "concurrent-ruby.gemspec"}, Lockfile: "Gemfile.lock", Command: []string{"bundle", "exec", "rake", "test"}, Verify: true}
	preparation := settings{Image: image, Postgres: "postgres:18", BuildSetup: os.Getenv("COMMITKIN_RUBYGEMS_BUILD_SETUP"), Setup: `ruby -rsocket -e 'TCPSocket.new("db", 5432).close'`}
	report, err := compare(t.Context(), config, preparation, src)
	if verdict, _ := report.verdict(); err != nil || verdict != "pass" || len(report.Base) != 1 || !reflect.DeepEqual(report.Base[0], report.Candidate[0]) {
		t.Fatalf("consumer verification with bundle preparation and PostgreSQL: %s, %v", verdict, err)
	}
	tampered := preparation
	tampered.Setup = `touch "$(bundle info --path concurrent-ruby)/lib/extra.rb"`
	if report, err := compare(t.Context(), config, tampered, src); err == nil {
		verdict, _ := report.verdict()
		t.Fatalf("setup added a file to the installed gem without failing verification: %s", verdict)
	}
	drifting := preparation
	drifting.Setup = `date +%s%N >> "$(bundle info --path i18n)/README.md"`
	// A verification runs one side once, so only a comparison has attempts to compare.
	comparison := config
	comparison.Verify = false
	if report, err := compare(t.Context(), comparison, drifting, src); err != nil {
		t.Fatal(err)
	} else if verdict, reason := report.verdict(); verdict != "incomplete" || reason != "dependencies_changed" {
		t.Fatalf("setup edited a dependency differently each attempt: %s (%s)", verdict, reason)
	}
	type running struct {
		name   string
		cancel context.CancelFunc
		done   chan error
	}
	start := func() running {
		work := t.TempDir()
		suite, err := ecosystems[config.Ecosystem].installSuite(work)
		if err != nil {
			t.Fatal(err)
		}
		r := runtime{work: work, suite: suite, image: image, label: randomName(), config: config, settings: settings{BuildSetup: "sleep 120"}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		t.Cleanup(cancel)
		go func() { _, err := r.side(ctx, "base", src.Base, src.Consumer); done <- err }()
		name := r.label + "-build-base"
		for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
			b, err := exec.Command("docker", "inspect", "--format", "{{.State.Running}}", name).Output()
			if err == nil && strings.TrimSpace(string(b)) == "true" {
				return running{name, cancel, done}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("container %s did not start", name)
		return running{}
	}
	first, second := start(), start()
	stop := func(r running) {
		r.cancel()
		if err := <-r.done; err == nil {
			t.Fatal("cancelled build succeeded")
		}
		if err := exec.Command("docker", "inspect", r.name).Run(); err == nil {
			t.Fatalf("container %s survived cancellation", r.name)
		}
	}
	stop(first)
	if err := exec.Command("docker", "exec", second.name, "true").Run(); err != nil {
		t.Fatalf("other run interrupted: %v", err)
	}
	stop(second)
}
