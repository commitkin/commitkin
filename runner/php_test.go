package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The replay supplies the original Guzzle app, its locked dev dependencies and the PSR-7 source.
func TestPHPUnitEvidenceInDocker(t *testing.T) {
	dir := os.Getenv("COMMITKIN_PHP_REPLAY_DIR")
	if dir == "" {
		t.Skip("use script/compatibility/php_acceptance.py")
	}
	config := inputs{packageFields: packageFields{Ecosystem: "php", Package: "guzzlehttp/psr7", Manifest: "composer.json"},
		Lockfile: "composer.lock", Verify: true, Command: []string{"php", "vendor/bin/phpunit", "ProbeTest.php"}}
	work := t.TempDir()
	suite := filepath.Join(work, "suite.php")
	if err := os.WriteFile(suite, ComposerSuite, 0600); err != nil {
		t.Fatal(err)
	}
	image, err := resolveImage(t.Context(), os.Getenv("COMMITKIN_PHP_IMAGE"))
	if err != nil {
		t.Fatal(err)
	}
	r := runtime{work: work, suite: suite, image: image, label: randomName(), config: config}
	app := filepath.Join(dir, "guzzle.tar")
	base := filepath.Join(dir, "base.tar")
	prepared := r.label + ":prepared"
	defer cleanupDocker("image", "rm", "--no-prune", prepared)
	if err := r.prepare(t.Context(), app, prepared, &environment{}); err != nil {
		t.Fatal(err)
	}
	r.image = prepared
	for _, test := range []struct{ name, body, reason string }{
		{"unloaded", "self::assertTrue(true);", "must load the target"},
		{"skipped", "class_exists(\\GuzzleHttp\\Psr7\\Utils::class); self::markTestSkipped();", "No conclusive PHPUnit result"},
		{"bootstrap", "", "fresh JUnit report"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r.settings.Setup = "cat >ProbeTest.php <<'PHP'\n<?php\nclass ProbeTest extends PHPUnit\\Framework\\TestCase { public function testProbe(): void {" + test.body + "} }\nPHP"
			if test.name == "bootstrap" {
				r.settings.Setup += "\nprintf '%s' '<?php throw new RuntimeException(\"bootstrap failed\");' > bootstrap.php\nprintf '%s' '<phpunit bootstrap=\"bootstrap.php\"/>' > phpunit.xml"
			}
			if _, err := r.side(t.Context(), test.name, base, app); err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("expected %q, got %v", test.reason, err)
			}
		})
	}
	r.settings.Setup = ""
	r.settings.BuildSetup = `php -r '$p = json_decode(file_get_contents("composer.json")); $p->version = "2.7.1"; file_put_contents("composer.json", json_encode($p));'`
	r.config.Command = []string{"php", "vendor/bin/phpunit", "--filter=testAddsTransferEncodingWhenNoContentLength", "tests/PrepareBodyMiddlewareTest.php"}
	result, err := r.side(t.Context(), "declared-version", base, app)
	if err != nil || len(result) != 1 || result[0].SelectedVersion != "2.7.1" || result[0].Status != "pass" {
		t.Fatalf("explicit producer version: %v, %v", result, err)
	}
	r.settings.Setup = "echo changed >> vendor/guzzlehttp/promises/README.md"
	changed, err := r.side(t.Context(), "other-dependency", base, app)
	if err != nil {
		t.Fatal(err)
	}
	comparison := evidence{Base: result, Candidate: changed}
	if verdict, reason := comparison.verdict(); verdict != "incomplete" || reason != "dependencies_changed" {
		t.Fatalf("dependency drift: %s, %s", verdict, reason)
	}
	r.settings.Setup = "echo changed >> vendor/guzzlehttp/psr7/src/Utils.php"
	if _, err := r.side(t.Context(), "altered-target", base, app); err == nil || !strings.Contains(err.Error(), "differs from the producer archive") {
		t.Fatalf("installed target integrity: %v", err)
	}

}
