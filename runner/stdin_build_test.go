package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func stdinFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/stdin/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func stdinWorkflow(t *testing.T, name string) string {
	doc := strings.Replace(string(Workflow), "    steps:\n", stdinFixture(t, name+".yml"), 1)
	start := strings.Index(doc, "COMMITKIN_RUST_IMAGE: ")
	end := strings.IndexByte(doc[start:], '\n')
	return doc[:start] + "COMMITKIN_RUST_IMAGE: built-in-previous-step" + doc[start+end:]
}

func TestStdinBuildWorkflows(t *testing.T) {
	for _, name := range []string{"mesa", "ios", "scalar"} {
		t.Run(name, func(t *testing.T) {
			doc := stdinWorkflow(t, name)
			if _, err := workflowSettings([]byte(doc), "rust"); err == nil || !strings.Contains(err.Error(), "--build-image") || !strings.Contains(err.Error(), "replay/Dockerfile") {
				t.Fatal(err)
			}
			s, err := parseWorkflow([]byte(doc), "rust", true)
			if err != nil || s.Prepared || s.Image != "" || s.Build == nil || s.Build.Dockerfile != "replay/Dockerfile" || s.Build.ContextType != "empty" || s.Build.Platform != "linux/amd64" || len(s.Build.Skipped) != 0 {
				t.Fatal(s, err)
			}
			if !supportedStdinDockerfile(stdinFixture(t, name+".Dockerfile")) {
				t.Fatal("unsupported pinned Dockerfile")
			}
		})
	}
	other := strings.NewReplacer("mesa.", "tool.", "replay/Dockerfile", "env/Buildfile").Replace(stdinWorkflow(t, "mesa"))
	if s, err := parseWorkflow([]byte(other), "rust", true); err != nil || s.Build.Dockerfile != "env/Buildfile" {
		t.Fatal(s, err)
	}
}

func TestRejectUnsupportedStdinWorkflows(t *testing.T) {
	doc := stdinWorkflow(t, "ios")
	for before, after := range map[string]string{
		"set -eu\n":                 "set -eu\n          echo extra\n",
		"curl -fsSL":                "curl -fsSL -H token",
		"raw.githubusercontent.com": "another.host",
		"$GITHUB_REPOSITORY":        "owner/app",
		"$GITHUB_SHA":               "main",
		"replay/Dockerfile":         "../Dockerfile",
		"replay/":                   "$(cmd)/",
		" -o ":                      " -o ../",
		"ios.iid":                   "ios.Dockerfile",
		"linux/amd64":               "linux/arm64",
		"--iidfile":                 "--secret id=private --iidfile",
		" - < ":                     " . < ",
		" - < \"$RUNNER_TEMP/ios":   " - < \"$RUNNER_TEMP/other",
		"cat \"$RUNNER_TEMP/ios":    "cat \"$RUNNER_TEMP/other",
		"COMMITKIN_RUST_IMAGE=$":    "COMMITKIN_GO_IMAGE=$",
		"built-in-previous-step":    "different:latest",
		"RUST_PREPARED: \"false\"":  "RUST_PREPARED: \"true\"",
		"RUST_SETUP: \"\"":          "RUST_SETUP: run",
		"RUST_BUILD_SETUP: \"\"":    "RUST_BUILD_SETUP: run",
		"RUST_POSTGRES: \"\"":       "RUST_POSTGRES: db",
		"    env:":                  "    env:\n      DOCKER_HOST: tcp://other",
		"        run: |":            "        if: success()\n        run: |",
		"./commitkin ci":            "./commitkin ci && echo extra",
		"    steps:":                "    steps:\n      - run: extra",
	} {
		bad := strings.Replace(doc, before, after, 1)
		if _, err := parseWorkflow([]byte(bad), "rust", true); err == nil || bad == doc {
			t.Errorf("accepted %q", after)
		}
	}
}

func TestRejectUnsupportedStdinDockerfiles(t *testing.T) {
	doc := stdinFixture(t, "mesa.Dockerfile")
	for before, after := range map[string]string{
		"FROM rust":        "# syntax=other\nFROM rust",
		" AS rust":         " AS $stage",
		"FROM silkeh":      "FROM latest\nFROM silkeh",
		"@sha256:ba59":     "",
		"COPY --from=rust": "COPY --from=other",
		"COPY ":            "COPY --link ",
		"/opt/rust\n":      "$DEST\n",
		"RUN rustc":        "RUN --mount=type=secret rustc",
		"ENTRYPOINT []":    "ENTRYPOINT [\"cmd\"]",
	} {
		bad := strings.Replace(doc, before, after, 1)
		if supportedStdinDockerfile(bad) || bad == doc {
			t.Errorf("accepted %q", after)
		}
	}
	for _, line := range []string{"ADD https://example.com /file", "COPY . /data", "COPY --from=external /a /b", "RUN <<EOF", "RUN echo \\\nRUN --mount=type=secret command", "ARG SOURCE", "FROM mutable"} {
		if supportedStdinDockerfile(testBase + line) {
			t.Errorf("accepted %q", line)
		}
	}
	b := &imageBuild{ContextType: "empty", stdin: doc, Digest: strings.Repeat("a", 64)}
	r := runtime{settings: settings{Build: b}}
	t.Setenv("PATH", t.TempDir())
	if err := r.buildImage(t.Context(), "", ""); err == nil || !strings.Contains(err.Error(), "differs from the pinned source") {
		t.Fatal(err)
	}
}

func TestStdinPinnedSource(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, root, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q")
	const file = "replay/Dockerfile"
	const doc = "FROM mutable:latest\n"
	for name, data := range map[string]string{file: doc, ".github/workflows/commitkin-compatibility.yml": stdinWorkflow(t, "ios")} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g("add", ".")
	g("commit", "-qm", "pinned")
	sha := g("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(root, file), []byte(testBase), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+root+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/owner/app.git")
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	failure := failedAttempt(pass, []string{"failed"})
	entry := investigationEntry{Repository: "owner/app", Revision: sha, Verdict: "regression", Command: []string{"cargo", "test"}, Lockfile: "Cargo.lock", PackageInputs: &packageFields{Ecosystem: "rust", Package: "itoa", Manifest: "Cargo.toml"}, evidence: evidence{Base: []attempt{pass}, Candidate: []attempt{failure, failure}}}
	d := investigation{Producer: entry.Repository, Base: sha, Candidate: sha, Consumers: []investigationEntry{entry}}
	if err := d.retrieve(ctx, investigationOptions{source: "consumer:" + file}); err != nil || d.Source != doc || d.Local != nil {
		t.Fatal(d, err)
	}
	if err := d.retrieve(ctx, investigationOptions{reproduce: true}); err == nil || !strings.Contains(err.Error(), "--build-image") || d.Local != nil {
		t.Fatal(d, err)
	}
	opts := investigationOptions{reproduce: true, buildImage: sha}
	d.Consumers[0].Environment = &environment{Platform: "linux/arm64"}
	if err := d.retrieve(ctx, opts); err == nil || !strings.Contains(err.Error(), "recorded platform") || d.Local != nil {
		t.Fatal(d, err)
	}
	d.Consumers[0].Environment = nil
	if err := d.retrieve(ctx, opts); err == nil || !strings.Contains(err.Error(), "digest-pinned") || d.Local == nil || d.Local.Build.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(doc))) || d.Local.Outcome != "incomplete" {
		t.Fatal(d.Local, err)
	}
}

func TestStdinImageInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_RUST_DOCKER") != "1" {
		t.Skip("set COMMITKIN_RUST_DOCKER=1 to run the stdin build comparison")
	}
	t.Setenv("COMMITKIN_TEST_SECRET", "fixture")
	s, err := parseWorkflow([]byte(stdinWorkflow(t, "mesa")), "rust", true)
	if err != nil {
		t.Fatal(err)
	}
	base, _, _ := strings.Cut(stdinFixture(t, "ios.Dockerfile"), "\n")
	doc := base + " AS tools\n" + base + "\nCOPY --from=tools /usr/bin/true /check\nRUN /check && test -z \"$COMMITKIN_TEST_SECRET\"\nENV FIXTURE=" + randomName() + "\nENTRYPOINT []\n"
	s.Build.stdin = doc
	s.Build.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
	pack := func(value string) string {
		return sourceArchive(t, map[string]string{"Cargo.toml": "[package]\nname='itoa'\nversion='1.0.15'\nedition='2021'", "src/lib.rs": "pub fn total() -> u8 { " + value + " }"})
	}
	app := func(want string) string {
		return sourceArchive(t, map[string]string{
			"Cargo.toml": "[package]\nname='shop'\nversion='0.1.0'\nedition='2021'\n[dependencies]\nitoa='1'",
			"Cargo.lock": `version = 4
[[package]]
name = "shop"
version = "0.1.0"
dependencies = ["itoa"]
[[package]]
name = "itoa"
version = "1.0.15"
source = "registry+https://github.com/rust-lang/crates.io-index"
checksum = "4a5f13b858c8d314ee3e8f639011f7ccefe71f97f96e50151fb991f267928e2c"
`,
			"tests/shop.rs":     "#[test] fn checkout() { assert_eq!(itoa::total(), " + want + "); }\n",
			"replay/Dockerfile": "FROM must-not-build:latest\n",
		})
	}
	c := inputs{packageFields: packageFields{Ecosystem: "rust", Package: "itoa", Manifest: "Cargo.toml"}, Lockfile: "Cargo.lock", Command: []string{"cargo", "test", "--test", "shop"}}
	src := sources{pack("42"), pack("17"), app("42")}
	ctx := t.Context()
	replay, err := compare(ctx, c, s, src)
	if verdict, _ := replay.verdict(); err != nil || verdict != "regression" || replay.Environment.Platform != "linux/amd64" || !strings.Contains(replay.Candidate[0].Failure, "shop::checkout") {
		t.Fatal(err, replay)
	}
	if !imageDigest.MatchString(replay.Environment.PreparedFiles) || !imageDigest.MatchString(replay.Environment.PreparedRuntime) {
		t.Fatal("missing preparation measurements", replay.Environment)
	}
	for _, fix := range []patch{{archive: pack("40 + 2"), producer: true}, {archive: app("17"), review: true}} {
		fix.failure = replay.Candidate[0].Failure
		local, err := compareWithPatch(ctx, c, s, src, fix)
		want := "verified_local"
		if !fix.producer {
			want = "review_required"
		}
		if v := verify(replay, local, fix, "rust"); err != nil || v.Outcome != want || len(local.Patched) != 1 || local.Patched[0].Status != "pass" {
			t.Fatal(err, v)
		}
	}
	checkRemoved := func(image string) {
		t.Helper()
		if exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil {
			t.Fatal("temporary image leaked", image)
		}
	}
	checkRemoved(replay.Environment.Image)
	if !imageDigest.MatchString(s.Build.PreparedImage) {
		t.Fatal("missing prepared image ID")
	}
	checkRemoved(s.Build.PreparedImage)
	if e, err := compare(ctx, c, s, sources{Consumer: sourceArchive(t, map[string]string{"missing": "manifest"})}); errorCode(err) != "prepare_failed" || e.Environment == nil || len(e.Base) != 0 {
		t.Fatal(err, e)
	} else {
		checkRemoved(e.Environment.Image)
	}
	s.Build.stdin = base + "\nRUN exit 1\n"
	s.Build.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(s.Build.stdin)))
	if e, err := compare(ctx, c, s, src); errorCode(err) != "image_build_failed" || e.Environment != nil || len(e.Base) != 0 {
		t.Fatal(err, e)
	}
}
