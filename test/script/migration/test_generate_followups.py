import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


GENERATOR = Path(__file__).resolve().parents[3] / "script/migration/generate_followups.py"


class GenerationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.app = self.root / "app"
        (self.app / "node_modules").mkdir(parents=True)
        self.tests = self.app / "tests/characterization"
        self.tests.mkdir(parents=True)
        (self.tests / "original.test.ts").write_text("original")
        self.baseline = self.root / "baseline.json"
        self.baseline.write_text(json.dumps({"save": {
            "inputs": {}, "outputs": {"document": "private result"},
            "calls": [{"boundary": "db", "operation": "insert", "value": {}}]
        }}))
        self.output = self.root / "output"

    def generate(self, action, repeat=None):
        fake = self.root / "codex"
        fake.write_text("""#!/bin/sh
set -eu
test "$1" = exec
test -f tests/characterization/original.test.ts
grep -q 'db/insert'
""" + action + "\n")
        fake.chmod(0o700)
        return subprocess.run(
            [sys.executable, GENERATOR, self.app, self.baseline, repeat or self.baseline,
             self.output, "--model", "test"],
            env={**os.environ, "PATH": f"{self.root}:{os.environ['PATH']}"},
            capture_output=True, text=True
        )

    def test_only_exports_new_files(self):
        result = self.generate("printf test > tests/characterization/next.test.ts")
        self.assertEqual(result.returncode, 0, result.stderr)
        path = "tests/characterization/next.test.ts"
        self.assertEqual(json.loads((self.output / "files.json").read_text()),
                         {path: hashlib.sha256(b"test").hexdigest()})
        self.assertEqual((self.output / "additions" / path).read_text(), "test")
        self.assertNotIn("private result", (self.output / "prompt.txt").read_text())
        self.assertFalse((self.app / path).exists())

    def test_rejects_existing_edits(self):
        result = self.generate("echo edit > tests/characterization/original.test.ts")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("modified existing", result.stderr)
        self.assertEqual((self.tests / "original.test.ts").read_text(), "original")
        self.assertFalse((self.output / "additions").exists())

    def test_rejects_extraneous_files(self):
        result = self.generate("touch tests/characterization/next.test.ts unrelated")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("outside the characterization directory", result.stderr)
        self.assertFalse((self.output / "additions").exists())

    def test_incomplete_recordings_stop_before_invocation(self):
        empty = self.root / "repeat.json"
        empty.write_text("{}")
        result = self.generate("exit 0", empty)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unstable baseline", result.stderr)
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
