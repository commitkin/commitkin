package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCombinedPHPWorkflows(t *testing.T) {
	for _, tc := range []struct{ name, repo, pin, stamp string }{
		{"doctrine-orm", "demo-zenstruck-filesystem", "20c633417aec25bde92573625e6393f8586939d0", "202611160000"},
		{"laravel-framework", "demo-laravel-mongodb", "783508fb60a2c723c751e8a3ddd1d8e6de3cbbb3", "202612070000"},
		{"monolog", "demo-lephare-import", "62c6af72bf2213b6811996fc723cedb92c0a1125", "202611160000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := []byte(stdinFixture(t, tc.name+".yml"))
			if _, err := workflowSettings(doc, "php"); err == nil || !strings.Contains(err.Error(), "--build-image") || !strings.Contains(err.Error(), tc.pin) {
				t.Fatal(err)
			}
			s, err := parseWorkflow(doc, "php", true)
			if err != nil || s.Prepared || s.Image != "" || s.Postgres != "" || s.Setup != "sh demo/setup.sh" || s.BuildSetup != "find . -exec touch -t "+tc.stamp+" {} +" {
				t.Fatal(s, err)
			}
			b := s.Build
			if b == nil || b.Repository != "commitkin/"+tc.repo || b.Revision != tc.pin || b.ContextType != "empty" || b.Context != "" || b.Platform != "linux/amd64" || b.Dockerfile != "demo/Dockerfile" || len(b.Skipped) != 0 {
				t.Fatal(b)
			}
			b.stdin = stdinFixture(t, tc.name+".Dockerfile")
			if b.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(b.stdin))) || !b.supportedStdin() {
				t.Fatal("unexpected Dockerfile or checksum", b)
			}
		})
	}
}

func TestRejectUnsupportedCombinedPHP(t *testing.T) {
	doc := stdinFixture(t, "monolog.yml")
	if _, err := parseWorkflow([]byte(doc), "rust", true); err == nil {
		t.Fatal("wrong ecosystem")
	}
	for before, after := range map[string]string{
		"bash":                      "sh",
		"pipefail":                  "pipefail\n          echo extra",
		"dfabe0":                    "000",
		"chmod +x":                  "chmod -x",
		"raw.githubusercontent.com": "elsewhere",
		"62c6af72bf2213b6811996fc723cedb92c0a1125": "main",
		"demo/Dockerfile":                          "../Dockerfile",
		"-o Dockerfile":                            "-o $(cmd)",
		"5940e8":                                   "123",
		"Dockerfile\" | sha256sum --check":         "Dockerfile\" | cat",
		"docker build":                             "docker build --secret id=token",
		"--iidfile image-id":                       "--iidfile Dockerfile",
		" - < ":                                    " . < ",
		"cat image-id":                             "cat other",
		"export COMMITKIN_PHP_IMAGE":               "export COMMITKIN_GO_IMAGE",
		"./commitkin ci":                           "./commitkin ci && echo ok",
		"    env:":                                 "    env:\n      DOCKER_DEFAULT_PLATFORM: linux/arm64",
		"      COMMITKIN_PHP_PREPARED":             "      COMMITKIN_PHP_IMAGE: image\n      COMMITKIN_PHP_PREPARED",
		`PHP_PREPARED: "false"`:                    `PHP_PREPARED: "true"`,
		`PHP_POSTGRES: ""`:                         "PHP_POSTGRES: db",
		"sh demo/setup.sh":                         "sh ../setup.sh",
		"demo/setup.sh":                            "demo/setup.sh && true",
		"202611160000":                             "202614990000",
		"{} +":                                     "{} +; exit",
		"        run:":                             "        if: success()\n        run:",
	} {
		bad := strings.Replace(doc, before, after, 1)
		if _, err := parseWorkflow([]byte(bad), "php", true); err == nil || bad == doc {
			t.Errorf("accepted %q", after)
		}
	}
	for _, line := range []string{
		"RUN --mount=type=secret cmd", "ENV FOO=1 \\\n bar", "RUN cmd \\\n# comment", "RUN \\\n --mount=type=ssh cmd", "RUN cmd \\\nRUN other", "RUN cmd \\", "COPY --from=x /a /b", "ADD . /app", "FROM mutable",
	} {
		b := imageBuild{Revision: strings.Repeat("a", 40), stdin: testBase + line}
		if b.supportedStdin() {
			t.Errorf("accepted %q", line)
		}
	}
}

func TestCombinedPHPPins(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	g := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, dir, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const repo = "owner/app"
	g("init", "-q")
	write("Dockerfile", "FROM mutable\n")
	g("add", ".")
	g("commit", "-qm", "different file")
	different := g("rev-parse", "HEAD")
	write("Dockerfile", testBase)
	g("commit", "-qam", "image source")
	pin := g("rev-parse", "HEAD")
	write("setup.sh", "exit 0\n")
	if err := os.MkdirAll(filepath.Join(dir, ".github/workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	doc := strings.NewReplacer(
		"commitkin/demo-lephare-import", repo,
		"62c6af72bf2213b6811996fc723cedb92c0a1125", pin,
		"5940e810c9836cffc2af31ace80051531eac656cb927ec9e305234da29691c92", fmt.Sprintf("%x", sha256.Sum256([]byte(testBase))),
		"demo/Dockerfile", "Dockerfile", "demo/setup.sh", "setup.sh",
	).Replace(stdinFixture(t, "monolog.yml"))
	write(".github/workflows/commitkin-compatibility.yml", doc)
	g("add", ".")
	g("commit", "-qm", "consumer")
	app := pinnedRevision{dir, repo, g("rev-parse", "HEAD")}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+dir+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", repoURL(repo, false))
	app.dir = t.TempDir()
	if err := fetchRevision(ctx, app.dir, repo, app.sha, false); err != nil {
		t.Fatal(err)
	}
	env := &environment{Platform: "linux/amd64"}
	b := imageBuild{ContextType: "empty", Platform: buildPlatform, Repository: repo, Revision: pin, Dockerfile: "Dockerfile", Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(testBase)))}
	for _, tc := range []struct {
		repo, sha, digest string
		env               *environment
	}{
		{"other/app", pin, b.Digest, env}, {repo, pin, strings.Repeat("a", 64), env}, {repo, different, b.Digest, env},
		{repo, pin, b.Digest, nil}, {repo, pin, b.Digest, &environment{Platform: "linux/arm64"}},
	} {
		bad := b
		bad.Repository, bad.Revision, bad.Digest = tc.repo, tc.sha, tc.digest
		if err := bad.pinSource(ctx, app, tc.env, false); err == nil || bad.stdin != "" {
			t.Fatal("invalid pin", tc)
		}
	}
	if err := b.pinSource(ctx, app, env, false); err != nil || b.stdin != testBase || b.prefix != archivePrefix(repo, app.sha) {
		t.Fatal(err, b)
	}
	archive := filepath.Join(t.TempDir(), "app.tar")
	if err := app.archive(ctx, app.sha, archive); err != nil {
		t.Fatal(err)
	}
	if err := app.checkSetup(ctx, "setup.sh", archive); err != nil {
		t.Fatal(err)
	}
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum}
	fail := failedAttempt(pass, []string{"failure"})
	entry := investigationEntry{
		Repository: repo, Revision: app.sha, Verdict: "regression",
		Command: []string{"vendor/bin/phpunit"}, Lockfile: "composer.lock",
		PackageInputs: &packageFields{Ecosystem: "php", Package: "owner/lib", Manifest: "composer.json"},
		evidence:      evidence{Environment: env, Base: []attempt{pass}, Candidate: []attempt{fail, fail}},
	}
	d := investigation{Producer: repo, Base: pin, Candidate: app.sha, Consumers: []investigationEntry{entry}}
	write("setup.diff", "--- a/setup.sh\n+++ b/setup.sh\n@@ -1 +1 @@\n-exit 0\n+exit 1\n")
	for approval, reason := range map[string]string{"": "--build-image", pin: "must match", app.sha: "archived PHP setup script differs"} {
		opts := investigationOptions{buildImage: approval, consumerPatch: filepath.Join(dir, "setup.diff")}
		if err := d.retrieve(ctx, opts); err == nil || !strings.Contains(err.Error(), reason) || d.Local != nil {
			t.Fatal(approval, err, d.Local)
		}
	}
}

func TestPHPUnitCounts(t *testing.T) {
	sum := strings.Repeat("a", 64)
	prefix := fmt.Sprintf("COMMITKIN_PACKAGE {\"artifact\":%q,\"installed\":%q,\"dependencies\":%q}\nCOMMITKIN_TEST_START\nCOMMITKIN_RESULTS ", sum, sum, sum)
	if _, err := parseStructuredResult(prefix+`{"passed":1}`, 0, sum, true); err == nil {
		t.Fatal("missing replay counts")
	}
	log := prefix + `{"passed":1,"phpunit":{"assertions":4,"skipped":2}}`
	if a, err := parseStructuredResult(log, 0, sum, true); err != nil || a.Tests != 3 || a.Skipped != 2 || a.Assertions != 4 {
		t.Fatal(a, err)
	}
	if a, err := structuredResult(log, 0, sum); err != nil || a.Tests != 1 || a.Skipped != 0 || a.Assertions != 0 {
		t.Fatal(a, err)
	}
}

func TestCombinedPHPInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_PHP_DOCKER") != "1" {
		t.Skip("set COMMITKIN_PHP_DOCKER=1 for the combined PHP build comparison")
	}
	t.Setenv("COMMITKIN_TOKEN", "fixture")
	t.Setenv("DOCKER_DEFAULT_PLATFORM", "linux/arm64")
	ctx := t.Context()
	// Reuse the Guzzle acceptance fixture's locked PHPUnit installation.
	const revision = "d281ed313b989f213357e3be1a179f02196ac99b"
	dir := t.TempDir()
	if err := fetchRevision(ctx, dir, "guzzle/guzzle", revision, false); err != nil {
		t.Fatal(err)
	}
	manifest, truncated, err := gitText(ctx, dir, "cat-file", "blob", revision+":composer.json")
	if err != nil || truncated {
		t.Fatal(err)
	}
	lock, err := os.ReadFile("../script/compatibility/guzzle-composer.lock")
	if err != nil {
		t.Fatal(err)
	}
	pack := func(value string) string {
		return sourceArchive(t, map[string]string{
			"composer.json": `{"name":"psr/log","autoload":{"files":["answer.php"]}}`,
			"answer.php":    "<?php function answer() {return " + value + ";}",
		})
	}
	app := func(offset string) string {
		return sourceArchive(t, map[string]string{
			"composer.json": manifest, "composer.lock": string(lock),
			"src/functions_include.php": "<?php",
			"demo/setup.sh": `set -eu
test -z "${COMMITKIN_TOKEN-}${COMMITKIN_BUILD_SETUP-}"
test "$COMPOSER_DISABLE_NETWORK" = 1
test -f vendor/psr/log/answer.php
test ! -e /sys/class/net/eth0
php -r '$z = new ZipArchive(); $z->open("/inputs/change.zip"); exit(gmdate("YmdHi", $z->statName("answer.php")["mtime"]) === "202611160000" ? 0 : 1);'
touch /tmp/setup-complete
`,
			"app.php": "<?php function total() {return answer() + " + offset + ";}",
			"AnswerTest.php": `<?php
require 'app.php';
class AnswerTest extends PHPUnit\Framework\TestCase {
	public function testAnswer(): void {
		self::assertFileExists('/tmp/setup-complete');
		self::assertSame(42, total());
	}
}`,
		})
	}
	doc := `FROM composer:2.11.3@sha256:5b2137f112f939a92788ceb5e55f54859d9dbf467a44037cf7760bdda949f365
RUN test -z "$COMMITKIN_TOKEN" \
 && test "$(uname -m)" = x86_64
`
	s, err := parseWorkflow([]byte(stdinFixture(t, "monolog.yml")), "php", true)
	if err != nil {
		t.Fatal(err)
	}
	s.Build.stdin = doc
	s.Build.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
	c := inputs{packageFields: packageFields{Ecosystem: "php", Package: "psr/log", Manifest: "composer.json"}, Lockfile: "composer.lock", Command: []string{"vendor/bin/phpunit", "AnswerTest.php"}}
	src := sources{pack("42"), pack("17"), app("0")}
	replay, err := compare(ctx, c, s, src)
	if verdict, _ := replay.verdict(); err != nil || verdict != "regression" || replay.Environment.Platform != "linux/amd64" || !strings.Contains(replay.Candidate[0].Failure, "AnswerTest::testAnswer") {
		t.Fatal(err, replay)
	}
	fix := patch{archive: app("25"), failure: replay.Candidate[0].Failure}
	local, err := compareWithPatch(ctx, c, s, src, fix)
	if err != nil || !imageDigest.MatchString(s.Build.PreparedImage) {
		t.Fatal(err, local)
	}
	v := verify(replay, local, fix, "php")
	if v.Outcome != "verified_local" || local.Patched[0].Artifact != replay.Candidate[0].Artifact || local.Base[0].Artifact != replay.Base[0].Artifact {
		t.Fatal(v)
	}
	for _, a := range []attempt{local.Base[0], local.Candidate[0], local.Candidate[1], local.Patched[0]} {
		if a.Tests != 1 || a.Skipped != 0 || a.Assertions != 2 || a.SelectedVersion != "3.0.2" || a.Dependencies != replay.Base[0].Dependencies {
			t.Fatal(a)
		}
	}
}
