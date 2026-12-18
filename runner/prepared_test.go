package main

import (
	"archive/tar"
	"bytes"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPreparedDigest(t *testing.T) {
	archive := func(names []string, stamp int64, data string, mode int64, link string) []byte {
		t.Helper()
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, name := range names {
			h := &tar.Header{Name: name, Mode: mode, ModTime: time.Unix(stamp, 0), Typeflag: tar.TypeReg, Size: int64(len(data))}
			if name == "link" {
				h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, link, 0
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if h.Size > 0 {
				if _, err := tw.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	digest := func(b []byte) string { return preparedDigest(bytes.NewReader(b)) }
	names := []string{"tool", "link"}
	base := archive(names, 1, "original", 0755, "tool")
	want := digest(base)
	if !imageDigest.MatchString(want) || want != digest(archive([]string{"link", "tool"}, 2, "original", 0755, "tool")) {
		t.Fatal("order and timestamps should not change the measurement", want)
	}
	for _, changed := range [][]byte{
		archive(names, 1, "modified", 0755, "tool"),
		archive(names, 1, "original", 0644, "tool"),
		archive(names, 1, "original", 0755, "other"),
		archive([]string{"other", "link"}, 1, "original", 0755, "tool"),
	} {
		if got := digest(changed); got == "" || got == want {
			t.Fatal("missed file change", got)
		}
	}
	for _, invalid := range [][]byte{nil, base[:513], base[:len(base)-512], append(base, 1), archive([]string{"tool", "tool"}, 1, "x", 0755, "")} {
		if got := digest(invalid); got != "" {
			t.Fatal("accepted ambiguous or incomplete export", got)
		}
	}
}

func TestFailedExportDropsFingerprint(t *testing.T) {
	dir := t.TempDir()
	archive := sourceArchive(t, map[string]string{"installed": "data"})
	script := "#!/bin/sh\ncat \"$FIXTURE\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE", archive)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := (runtime{}).preparedFiles(t.Context(), "stopped"); got != "" {
		t.Fatal("accepted export from failed command", got)
	}
}

func TestPreparedRuntime(t *testing.T) {
	const raw = `{"Cmd":["prepare"],"Entrypoint":["sh"],"Env":["MODE=a"],"Labels":{"commitkin.execution":"first","team":"library"}}`
	digest := func(data, label string) string {
		t.Helper()
		return (runtime{label: label}).preparedRuntime(jsontext.Value(data))
	}
	want := digest(raw, "first")
	desktop := strings.Replace(raw, `"first"`, `"second","desktop.docker.io/binds/0/Source":"/tmp/run","desktop.docker.io/binds/0/Target":"/inputs/source.tar","desktop.docker.io/ports.scheme":"v2"`, 1)
	if !imageDigest.MatchString(want) || digest(desktop, "second") != want || digest(raw, "other") != "" || digest("{}", "first") != "" {
		t.Fatal("unexpected execution metadata", want)
	}
	first := strings.Replace(raw, `"Env"`, `"Healthcheck":{"Interval":9007199254740992,"Retries":1},"Env"`, 1)
	reordered := strings.Replace(raw, `"Env"`, `"Healthcheck":{"Retries":1,"Interval":9007199254740992},"Env"`, 1)
	changed := strings.Replace(first, "9007199254740992", "9007199254740993", 1)
	if digest(first, "first") != digest(reordered, "first") || digest(first, "first") == digest(changed, "first") {
		t.Fatal("expected stable object ordering and precise durations")
	}
	for _, field := range []string{"MODE=a", "library", "sh", "prepare"} {
		if got := digest(strings.Replace(raw, field, "changed", 1), "first"); got == "" || got == want {
			t.Fatal("missed runtime change", field)
		}
	}
}

func TestPreparedComparison(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum, Tests: 1}
	fail := pass
	fail.Status, fail.Failure = "fail", "original failure"
	env := environment{Image: rubyIndex, ImageConfig: rubyConfig, Platform: buildPlatform, PreparedImage: rubyManifest, PreparedConfig: rubyConfig, PreparedPlatform: buildPlatform, PreparedRuntime: rubyIndex, PreparedFiles: rubyManifest}
	ci := evidence{Environment: &env, Base: []attempt{pass}, Candidate: []attempt{fail, fail}}
	for _, tc := range []struct {
		name   string
		change func(*environment)
		want   preparedComparison
		note   string
	}{
		{"metadata", func(*environment) {}, preparedComparison{"changed", "match", "match", "match"}, "Measured files"},
		{"files", func(e *environment) { e.PreparedFiles = rubyIndex }, preparedComparison{"changed", "match", "changed", "match"}, "Prepared files changed"},
		{"runtime", func(e *environment) { e.PreparedRuntime = rubyManifest }, preparedComparison{"changed", "match", "match", "changed"}, "runtime settings changed"},
		{"both", func(e *environment) { e.PreparedRuntime = rubyManifest; e.PreparedFiles = rubyIndex }, preparedComparison{"changed", "match", "changed", "changed"}, "files and runtime"},
		{"architecture", func(e *environment) { e.PreparedPlatform = "linux/arm64" }, preparedComparison{"changed", "changed", "match", "match"}, "architecture"},
		{"legacy", func(e *environment) { e.PreparedFiles = ""; e.PreparedRuntime = "" }, preparedComparison{"changed", "match", "unknown", "unknown"}, "missing"},
		{"malformed", func(e *environment) { e.PreparedFiles = "invalid" }, preparedComparison{"changed", "match", "unknown", "match"}, "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := env
			other.PreparedConfig, other.PreparedImage = rubyManifest, rubyIndex
			tc.change(&other)
			local := ci
			local.Environment = &other
			local.Patched = []attempt{pass}
			v := verify(ci, local, patch{failure: fail.Failure, archive: "consumer"}, "npm")
			if v.Outcome != "verified_local" || v.exitCode() != 0 || !slices.Equal(v.Differences, []string{"prepared_image_changed"}) || v.Prepared == nil || *v.Prepared != tc.want || !strings.Contains(v.Note, tc.note) {
				t.Fatal(v, v.Prepared)
			}
		})
	}
	if p := (&environment{}).comparePreparation(nil); p != nil {
		t.Fatal("no separate preparation", p)
	}
	if p := env.comparePreparation(nil); p.difference() != "prepared_image_unknown" {
		t.Fatal("missing evidence", p)
	}
	same := env.comparePreparation(&env)
	if same.Config != "match" || same.difference() != "" {
		t.Fatal(same)
	}
	conflict := env
	conflict.PreparedFiles = rubyIndex
	if got := env.comparePreparation(&conflict).difference(); got != "prepared_image_unknown" {
		t.Fatal(got)
	}
}

func TestPreparationInDocker(t *testing.T) {
	id := os.Getenv("COMMITKIN_PREPARE_IMAGE")
	if id == "" {
		t.Skip("set COMMITKIN_PREPARE_IMAGE to a local Alpine image ID")
	}
	if !imageDigest.MatchString(id) {
		t.Fatal("expected immutable ID")
	}
	prepare := func(content string) environment {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("cat /inputs/source.tar > /installed"), 0600); err != nil {
			t.Fatal(err)
		}
		input := filepath.Join(t.TempDir(), "input")
		if err := os.WriteFile(input, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		r := runtime{config: inputs{packageFields: packageFields{Ecosystem: "go"}, Lockfile: "go.mod"}, image: id, label: randomName(), suite: dir, platform: buildPlatform}
		tag := r.label + ":prepared"
		defer cleanupDocker("image", "rm", "--no-prune", tag)
		var env environment
		if err := r.prepare(t.Context(), input, tag, &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	first, second, changed := prepare("a"), prepare("a"), prepare("b")
	if p := first.comparePreparation(&second); *p != (preparedComparison{"changed", "match", "match", "match"}) {
		t.Fatal(p)
	}
	if p := first.comparePreparation(&changed); *p != (preparedComparison{"changed", "match", "changed", "match"}) {
		t.Fatal(p)
	}
}
