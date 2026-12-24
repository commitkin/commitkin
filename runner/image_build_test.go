package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func buildWorkflow(wrapped bool) string {
	doc := string(Workflow)
	start := strings.Index(doc, "COMMITKIN_PYTHON_IMAGE: ")
	end := strings.IndexByte(doc[start:], '\n')
	doc = doc[:start] + `COMMITKIN_PYTHON_IMAGE: ""` + doc[start+end:]
	doc = strings.Replace(doc, `COMMITKIN_PYTHON_PREPARED: "false"`, `COMMITKIN_PYTHON_PREPARED: "true"`, 1)
	doc = strings.Replace(doc, `COMMITKIN_PYTHON_SETUP: ""`, `COMMITKIN_PYTHON_SETUP: "python inspect_install.py"`, 1)
	doc = strings.Replace(doc, `COMMITKIN_PYTHON_BUILD_SETUP: ""`, `COMMITKIN_PYTHON_BUILD_SETUP: "python /opt/prepare.py"`, 1)
	order := `--iidfile "$RUNNER_TEMP/iid" -f ci/Buildfile`
	if wrapped {
		order = `-f ci/Buildfile --iidfile "$RUNNER_TEMP/iid"`
		doc = strings.Replace(doc, "./commitkin ci", `export TMPDIR="$RUNNER_TEMP/jobs"
          mkdir "$TMPDIR"
          python "$GITHUB_WORKSPACE/tools/save.py" ./commitkin ci
      - name: Compare with fix
        if: always()
        run: |
          if test -f "$RUNNER_TEMP/candidate.whl"; then
            docker run --rm --network none -v "$GITHUB_WORKSPACE:/consumer:ro" \
              -v "$RUNNER_TEMP/candidate.whl:/inputs/change.whl:ro" \
              "$COMMITKIN_PYTHON_IMAGE" python /consumer/tools/check.py
          fi`, 1)
	}
	return strings.Replace(doc, "    steps:", `    steps:
      - uses: actions/checkout@1234567890123456789012345678901234567890
        with:
          persist-credentials: false
      - name: Assemble image
        run: |
          docker build `+order+` .
          echo "COMMITKIN_PYTHON_IMAGE=$(cat "$RUNNER_TEMP/iid")" >> "$GITHUB_ENV"`, 1)
}

func TestReviewedBuildWorkflows(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		data := []byte(buildWorkflow(wrapped))
		if _, err := workflowSettings(data, "python"); err == nil || !strings.Contains(err.Error(), "--build-image") {
			t.Fatal("missing review gate", err)
		}
		s, err := parseWorkflow(data, "python", true)
		if err != nil || !s.Prepared || s.Image != "" || s.Setup != "python inspect_install.py" || s.BuildSetup != "python /opt/prepare.py" || s.Build == nil || s.Build.Dockerfile != "ci/Buildfile" {
			t.Fatal(s, err)
		}
		var want []string
		if wrapped {
			want = []string{"tools/save.py", "tools/check.py"}
		}
		if !slices.Equal(s.Build.Skipped, want) {
			t.Fatal(s.Build)
		}
	}
	if _, err := parseWorkflow(Workflow, "python", true); err == nil {
		t.Fatal("silently ignored build approval")
	}
	if s, err := workflowSettings(Workflow, "python"); err != nil || s.Image == "" || s.Build != nil {
		t.Fatal(s, err)
	}
}

func TestRejectUnsupportedBuilds(t *testing.T) {
	doc := buildWorkflow(true)
	for before, after := range map[string]string{
		"persist-credentials: false": "persist-credentials: true",
		"checkout@":                  "checkout@v",
		"jobs:":                      "defaults: {run: {working-directory: elsewhere}}\njobs:",
		"ubuntu-latest":              "self-hosted",
		"docker build":               "docker build --secret id=key",
		"-f ci/Buildfile":            "-f ../Dockerfile",
		"ci/Buildfile":               "$(command)",
		"iid\" .":                    "iid\" elsewhere",
		"cat \"$RUNNER_TEMP/iid":     "cat \"$RUNNER_TEMP/other",
		"COMMITKIN_PYTHON_IMAGE=$":   "COMMITKIN_NPM_IMAGE=$",
		"python inspect_install.py":  "${{ secrets.SETUP }}",
		"PREPARED: \"true\"":         "PREPARED: \"false\"",
		"tools/save.py":              "tools/save.py && touch file",
		"always()":                   "success()",
		"--network none":             "--network host",
		"tools/check.py":             "tools/check.py\n            echo extra",
		"      - name: Assemble":     "      - run: prepare\n      - name: Assemble",
	} {
		bad := strings.Replace(doc, before, after, 1)
		if _, err := parseWorkflow([]byte(bad), "python", true); err == nil || bad == doc {
			t.Errorf("accepted %q", after)
		}
	}
}

func TestBuildApproval(t *testing.T) {
	for _, args := range [][]string{{"--build-image", "latest", "--reproduce"}, {"--build-image", strings.Repeat("a", 40), "--diff"}} {
		code, out, _ := investigationOutput(t, args...)
		var d investigation
		if code != 2 || json.Unmarshal([]byte(out), &d) != nil || !strings.Contains(d.Error, "--build-image") {
			t.Fatal(code, out)
		}
	}
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	fail := failedAttempt(pass, []string{"failed"})
	d := investigation{Consumers: []investigationEntry{{Revision: strings.Repeat("b", 40), Verdict: "regression", Command: []string{"pytest"}, Lockfile: "requirements.txt", PackageInputs: &packageFields{}, evidence: evidence{Base: []attempt{pass}, Candidate: []attempt{fail, fail}}}}}
	if err := d.retrieve(t.Context(), investigationOptions{reproduce: true, buildImage: strings.Repeat("c", 40)}); err == nil || !strings.Contains(err.Error(), "must match") {
		t.Fatal(err)
	}
}

const testBase = "FROM python:3.13.18-bookworm@sha256:24350ce1cdf71fde4eb3d42047cb2e822b461d9ec32308138e0fec7d450c4135\n"

const consumerPrefix = "Owner-App-1234567/"

func TestReviewedContext(t *testing.T) {
	b := imageBuild{prefix: consumerPrefix, Dockerfile: "ci/Dockerfile"}
	doc := testBase + "COPY wheels /wheels\n"
	var buf bytes.Buffer
	if err := b.writeContext(sourceArchive(t, map[string]string{b.Dockerfile: doc}), io.Discard); err == nil {
		t.Fatal("accepted a different archive root")
	}
	if err := b.writeContext(prefixedArchive(t, consumerPrefix, map[string]string{"ci/Dockerfile": doc, "wheels": "pinned"}), &buf); err != nil {
		t.Fatal(err)
	}
	if b.Context != fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())) || b.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(doc))) {
		t.Fatal(b)
	}
	tr := tar.NewReader(&buf)
	for range 2 {
		h, err := tr.Next()
		if err != nil || h.Name != "wheels" && h.Name != b.Dockerfile {
			t.Fatal(h, err)
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatal(err)
	}
	if err := b.writeContext(prefixedArchive(t, consumerPrefix, map[string]string{b.Dockerfile: testBase + "RUN echo changed\n"}), io.Discard); err == nil {
		t.Fatal("built a modified Dockerfile")
	}
	for _, body := range []string{"FROM mutable:latest", "# syntax=other\n" + doc, testBase + "COPY --from=external /a /b", testBase + "RUN --mount=type=secret command", testBase + "ADD https://example.com/foo /foo", testBase + testBase} {
		if supportedDockerfile([]byte(body)) {
			t.Errorf("accepted %q", body)
		}
	}
	for _, name := range []string{"../outside", "../../other", "dir/../file", "dir\\file"} {
		if err := b.writeContext(prefixedArchive(t, consumerPrefix, map[string]string{b.Dockerfile: doc, name: "bad"}), io.Discard); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestReviewedImageInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_PYTHON_DOCKER") != "1" {
		t.Skip("set COMMITKIN_PYTHON_DOCKER=1 for the reviewed build test")
	}
	ctx := t.Context()
	t.Setenv("COMMITKIN_TEST_SECRET", "fixture")
	s, err := parseWorkflow([]byte(buildWorkflow(false)), "python", true)
	if err != nil {
		t.Fatal(err)
	}
	s.Build.prefix = consumerPrefix
	s.Setup = "test -f /pinned && test -z \"$COMMITKIN_TEST_SECRET\""
	s.BuildSetup = "test -f /pinned"
	pack := func(value string) string {
		return sourceArchive(t, map[string]string{
			"pyproject.toml": `[build-system]
requires = ["setuptools"]
build-backend = "setuptools.build_meta"
[project]
name = "six"
version = "1.17.0"
[tool.setuptools]
py-modules = ["six"]
`, "six.py": "answer = " + value + "\n"})
	}
	app := func(want string) string {
		return prefixedArchive(t, consumerPrefix, map[string]string{
			"requirements.txt": "six==1.17.0 --hash=sha256:4721f391ed90541fddacab5acf947aa0d3dc7d27b2e1e8eda2be8970586c3274\n",
			"fixture":          randomName(),
			"test_value.py":    "import unittest, six\nclass Check(unittest.TestCase):\n    def test_answer(self):\n        self.assertEqual(six.answer, " + want + ")\n",
			"ci/Buildfile": testBase + `RUN python -m pip download --only-binary=:all: -d /opt/commitkin/wheels six==1.17.0 setuptools==80.9.0 wheel packaging
COPY fixture /pinned
COPY test_value.py /test_value.py
RUN grep -q 'answer, 42' /test_value.py
`})
	}
	c := inputs{packageFields: packageFields{Ecosystem: "python", Package: "six", Manifest: "pyproject.toml"}, Lockfile: "requirements.txt", Framework: "unittest", Command: []string{"python", "-m", "unittest", "test_value"}}
	failure := failedAttempt(attempt{}, []string{"test_value.Check.test_answer AssertionError: 17 != 42"})
	fix := patch{archive: app("17"), failure: failure.Failure, review: true}
	src := sources{pack("42"), pack("17"), app("42")}
	e, err := compareWithPatch(ctx, c, s, src, fix)
	if err != nil || len(e.Patched) != 1 || e.Patched[0].Status != "pass" || e.Patched[0].Artifact != e.Candidate[0].Artifact || e.Environment.Platform != "linux/amd64" || verify(e, e, fix, "python").Outcome != "review_required" {
		t.Fatal(err, e)
	}
	if err := exec.CommandContext(ctx, "docker", "image", "inspect", e.Environment.Image).Run(); err == nil {
		t.Fatal("temporary image leaked")
	}
	// Retain a second build for a CI-style comparison and verified reuse.
	r := runtime{work: t.TempDir(), settings: s}
	tag := randomName()
	defer r.cleanupDocker("image", "rm", "--no-prune", tag)
	if err := r.buildImage(ctx, src.Consumer, tag); err != nil {
		t.Fatal(err)
	}
	hosted := s
	hosted.Build, hosted.Image = nil, r.image
	ci, err := compare(ctx, c, hosted, src)
	if err != nil || !ci.Environment.comparable() {
		t.Fatal(err, ci)
	}

	// A different real image must be rejected before any producer code runs.
	other := runtime{work: t.TempDir(), settings: s}
	otherTag := randomName()
	defer other.cleanupDocker("image", "rm", "--no-prune", otherTag)
	if err := other.buildImage(ctx, app("42"), otherTag); err != nil {
		t.Fatal(err)
	}
	if err := s.Build.requestReuse(other.image, ci.Environment); err != nil {
		t.Fatal(err)
	}
	mismatch, err := compare(ctx, c, s, src)
	if err == nil || !strings.Contains(err.Error(), "image_or_platform") || len(mismatch.Base) != 0 || s.Build.Reused {
		t.Fatal(err, mismatch)
	}
	if err := s.Build.requestReuse(r.image, ci.Environment); err != nil {
		t.Fatal(err)
	}
	local, err := compareWithPatch(ctx, c, s, src, fix)
	if err != nil || !s.Build.Reused || local.Environment.Image != r.image || ci.Environment.difference(local.Environment) != "" || verify(ci, local, fix, "python").Outcome != "review_required" {
		t.Fatal(err, local)
	}
	if ci.Environment.hasPreparation() || local.Environment.hasPreparation() {
		t.Fatal("already prepared inputs must not acquire a separate preparation", ci.Environment, local.Environment)
	}
	if _, err := resolveImage(ctx, r.image); err != nil {
		t.Fatal("removed the retained image", err)
	}

	broken := prefixedArchive(t, consumerPrefix, map[string]string{"ci/Buildfile": testBase + "RUN exit 1\n"})
	s.Build = &imageBuild{prefix: consumerPrefix, Dockerfile: "ci/Buildfile", ContextType: "consumer_archive", Platform: buildPlatform}
	e, err = compare(ctx, c, s, sources{Consumer: broken})
	if errorCode(err) != "image_build_failed" || e.Environment != nil || len(e.Base) != 0 {
		t.Fatal("expected build failure before any package attempt", e, err)
	}
}
