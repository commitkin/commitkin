package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPythonFrameworksInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_PYTHON_DOCKER") != "1" {
		t.Skip("set COMMITKIN_PYTHON_DOCKER=1 to run wheel comparisons")
	}
	ctx := t.Context()
	const image = "ghcr.io/astral-sh/uv:python3.14-bookworm-slim"
	directory := t.TempDir()
	manifest := `[project]
name = "consumer"
version = "1.0"
requires-python = ">=3.13"
dependencies = ["six==1.17.0 ; sys_platform == 'linux'"]
[dependency-groups]
dev = ["pytest==8.3.5"]
`
	if err := os.WriteFile(filepath.Join(directory, "pyproject.toml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := docker(ctx, "run", "--rm", "-v", directory+":/app", "-w", "/app", image, "sh", "-ec", "uv lock && uv export --locked --no-emit-project --no-header --no-annotate -o requirements.txt >/dev/null"); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"app/pyproject.toml": manifest, "app/test_six.py": `import unittest
from unittest.mock import MagicMock, ThreadingMock
import six

class Answers(unittest.TestCase):
    def test_answer(self):
        if six.answer != 42:
            source = MagicMock(name="<lambda>", spec_set=dict)
            raise ValueError(f"{source!r} and {ThreadingMock()!r} returned {six.answer}, expected 42")
`}
	for _, file := range []string{"uv.lock", "requirements.txt"} {
		data, err := os.ReadFile(filepath.Join(directory, file))
		if err != nil {
			t.Fatal(err)
		}
		files["app/"+file] = string(data)
	}
	consumer := sourceArchive(t, files)
	pack := func(source string) string {
		return sourceArchive(t, map[string]string{"pkg/pyproject.toml": `[build-system]
requires = ["setuptools>=68"]
build-backend = "setuptools.build_meta"
[project]
name = "six"
version = "1.17.0"
[tool.setuptools]
py-modules = ["six"]
`, "pkg/six.py": source})
	}
	base, candidate := pack("answer = 42\n"), pack("answer = 17\n")
	// Removing the name breaks consumer test modules that import it.
	removed := pack("total = 42\n")
	config := inputs{packageFields: packageFields{Ecosystem: "python", Package: "six", Manifest: "pkg/pyproject.toml"}, Lockfile: "app/uv.lock"}
	script := filepath.Join(directory, "suite.py")
	if err := os.WriteFile(script, PythonSuite, 0600); err != nil {
		t.Fatal(err)
	}
	tag := randomName()
	defer cleanupDocker("image", "rm", tag)
	rt := runtime{config: config, image: image, label: randomName(), suite: script}
	if err := rt.prepare(ctx, consumer, tag, &environment{}); err != nil {
		t.Fatal(err)
	}
	id, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", tag).Output()
	if err != nil {
		t.Fatal(err)
	}
	settings := settings{Image: strings.TrimSpace(string(id)), Prepared: true}
	for _, lock := range []string{"uv.lock", "requirements.txt"} {
		for _, framework := range []string{"pytest", "unittest"} {
			t.Run(lock+"/"+framework, func(t *testing.T) {
				c := config
				c.Lockfile = "app/" + lock
				c.Framework = framework
				c.Command = []string{"python", "-m", framework, "test_six.py"}
				evidence, err := compare(ctx, c, settings, sources{base, candidate, consumer})
				if verdict, reason := evidence.verdict(); err != nil || verdict != "regression" {
					t.Fatalf("%s %s: %v; %+v", verdict, reason, err, evidence)
				}
				if !strings.Contains(evidence.Candidate[0].Failure, "<MagicMock name='<lambda>' spec_set='dict' id='<id>'> and <ThreadingMock id='<id>'> returned 17, expected 42") {
					t.Fatalf("failure lost its cause: %s", evidence.Candidate[0].Failure)
				}
			})
		}
	}
	xmlFiles := maps.Clone(files)
	xmlFiles["app/test_six.py"] = `import time
import unittest
import six

class Invoices(unittest.TestCase):
    def test_invoice(self):
        if six.answer != 42:
            raise ValueError(f"missing element <Mock kind='invoice' id='{time.time_ns()}'>")
`
	xmlApp := sourceArchive(t, xmlFiles)
	xmlElement := regexp.MustCompile(`<Mock kind='invoice' id='[0-9]+'>`)
	for _, framework := range []string{"pytest", "unittest"} {
		t.Run(framework+" distinguishes different XML IDs on retry", func(t *testing.T) {
			c := config
			c.Framework = framework
			c.Command = []string{"python", "-m", framework, "test_six.py"}
			e, err := compareWithPatch(ctx, c, settings, sources{base, candidate, xmlApp}, patch{failure: "recorded diagnostic"})
			if verdict, reason := e.verdict(); err != nil || verdict != "flaky" || reason != "unstable_failure" {
				t.Fatalf("distinct IDs produced %s (%s): %v; %+v", verdict, reason, err, e)
			}
			first := xmlElement.FindString(e.Candidate[0].Failure)
			retry := xmlElement.FindString(e.Candidate[1].Failure)
			if first == "" || retry == "" || first == retry {
				t.Fatalf("expected distinct XML IDs in both failures: %q, %q", first, retry)
			}
		})
	}
	// Reuse the prepared wheel cache, but feed each verification a fresh app snapshot.
	c := config
	c.Verify = true
	c.Framework = "unittest"
	c.Command = []string{"python", "-m", "unittest", "discover"}
	for _, fixture := range []struct{ name, file, value, lock, reason string }{
		{"stale lock", "pyproject.toml", strings.Replace(manifest, "six==1.17.0", "six==1.15.0", 1), "uv.lock", "setup_failed"},
		{"incorrect hash", "requirements.txt", "six==1.17.0 --hash=sha256:" + strings.Repeat("0", 64), "requirements.txt", "setup_failed"},
		{"skipped only", "test_six.py", "import unittest\nclass Empty(unittest.TestCase):\n @unittest.skip('later')\n def test_future(self): pass\n", "requirements.txt", "unrecognized_output"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			copyFiles := map[string]string{}
			for key, value := range files {
				copyFiles[key] = value
			}
			copyFiles["app/"+fixture.file] = fixture.value
			c.Lockfile = "app/" + fixture.lock
			_, err := compare(ctx, c, settings, sources{base, base, sourceArchive(t, copyFiles)})
			if err == nil || errorCode(err) != fixture.reason {
				t.Fatalf("expected %s, got %v", fixture.reason, err)
			}
		})
	}
	importing := map[string]string{}
	for key, value := range files {
		importing[key] = value
	}
	importing["app/test_six.py"] = "import unittest\nfrom six import answer\nclass Answers(unittest.TestCase):\n def test_answer(self): self.assertEqual(answer,42)\n"
	for _, framework := range []string{"pytest", "unittest"} {
		t.Run(framework+" test module that cannot import", func(t *testing.T) {
			c := config
			c.Lockfile = "app/requirements.txt"
			c.Framework = framework
			c.Command = []string{"python", "-m", framework, "test_six.py"}
			e, err := compare(ctx, c, settings, sources{base, removed, sourceArchive(t, importing)})
			if verdict, reason := e.verdict(); err != nil || verdict != "regression" {
				t.Fatalf("%s %s: %v; %+v", verdict, reason, err, e)
			}
			if failure := e.Candidate[0].Failure; !strings.Contains(failure, "ImportError") || !strings.Contains(failure, "answer") {
				t.Fatalf("import failure lacks its cause: %s", failure)
			}
		})
	}
	t.Run("setup shadows the target", func(t *testing.T) {
		shadowed := c
		shadowed.Lockfile = "app/requirements.txt"
		modified := settings
		// A package directory wins over the packaged six.py in the same sys.path entry.
		modified.Setup = `site=$(python -c 'import sysconfig; print(sysconfig.get_path("purelib"))') && mkdir "$site/six" && echo 'answer = 42' > "$site/six/__init__.py"`
		e, err := compare(ctx, shadowed, modified, sources{base, candidate, consumer})
		if err == nil {
			verdict, _ := e.verdict()
			t.Fatalf("setup shadowed the installed target without failing verification: %s", verdict)
		}
	})
	t.Run("setup edits a dependency differently each attempt", func(t *testing.T) {
		c := config
		c.Framework = "unittest"
		c.Lockfile = "app/requirements.txt"
		c.Command = []string{"python", "-m", "unittest", "discover"}
		modified := settings
		modified.Setup = `echo "# $(date +%s%N)" >> "$(python -c 'import os, pytest; print(os.path.dirname(pytest.__file__))')/__init__.py"`
		e, err := compare(ctx, c, modified, sources{base, base, consumer})
		if verdict, reason := e.verdict(); err != nil || verdict != "incomplete" || reason != "dependencies_changed" {
			t.Fatalf("expected changed installed distributions, got %s (%s): %v", verdict, reason, err)
		}
	})
	t.Run("dependency drift", func(t *testing.T) {
		c := config
		c.Framework = "unittest"
		c.Lockfile = "app/requirements.txt"
		c.Command = []string{"python", "-m", "unittest", "discover"}
		modified := settings
		modified.Setup = `if python -c 'import six, sys; sys.exit(six.answer != 17)'; then python -m pip install --no-index --find-links /opt/commitkin/wheels wheel; fi`
		e, err := compare(ctx, c, modified, sources{base, candidate, consumer})
		if verdict, reason := e.verdict(); err != nil || verdict != "incomplete" || reason != "dependencies_changed" {
			t.Fatalf("expected changed installed distributions, got %s (%s): %v", verdict, reason, err)
		}
	})
}
