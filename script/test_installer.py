"""Exercise the shell installer against a local GoReleaser snapshot."""

import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "tmp/cli-release"


class InstallerTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        work = Path(self.temp.name)
        self.bin_dir = work / "install directory"
        self.binary = self.bin_dir / "commitkin"
        self.assets = work / "assets"
        self.assets.mkdir()
        for artifact in json.loads((DIST / "artifacts.json").read_text()):
            if artifact["name"].startswith("commitkin-"):
                (self.assets / artifact["name"]).symlink_to(ROOT / artifact["path"])
        shutil.copy(DIST / "checksums.txt", self.assets)

        self.env = dict(os.environ, PATH=f"{work}:{os.environ['PATH']}",
                        COMMITKIN_INSTALL_DIR=str(self.bin_dir), TEST_ASSETS=str(self.assets),
                        TEST_TAG="v" + (ROOT / "runner/VERSION").read_text().strip())
        scripts = {
            "uname": 'case "$1" in -s) echo "$TEST_OS";; -m) echo "$TEST_ARCH";; esac',
            "curl": """
while [ "$#" -gt 1 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -w|--proto|--proto-redir|--retry|--connect-timeout|--max-time) shift 2 ;;
    -fsSL|--retry-connrefused) shift ;;
    *) exit 1 ;;
  esac
done
base=https://github.com/commitkin/commitkin/releases
case "$1" in
  "$base/latest") [ -z "${COMMITKIN_INSTALL_VERSION:-}" ] || exit 1; printf '%s/tag/%s' "$base" "$TEST_TAG" ;;
  "$base/download/$TEST_TAG/"*) cp "$TEST_ASSETS/${1##*/}" "$out" ;;
  *) exit 1 ;;
esac
""",
        }
        for name, body in scripts.items():
            tool = work / name
            tool.write_text("#!/bin/sh\nset -eu\n" + body + "\n")
            tool.chmod(0o755)

    def install(self, system=None, machine=None):
        env = dict(self.env, TEST_OS=system or platform.system(),
                   TEST_ARCH=machine or platform.machine())
        return subprocess.run(["sh", ROOT / "script/install.sh"], env=env,
                              capture_output=True, text=True)

    def test_platform_mapping(self):
        for system, machine, asset in [
            ("Darwin", "arm64", "darwin-arm64"), ("Darwin", "x86_64", "darwin-amd64"),
            ("Linux", "aarch64", "linux-arm64"), ("Linux", "x86_64", "linux-amd64"),
        ]:
            with self.subTest(asset=asset):
                result = self.install(system, machine)
                self.assertEqual(0, result.returncode, result.stderr)
                self.assertEqual(self.binary.read_bytes(), (self.assets / f"commitkin-{asset}").read_bytes())

    def test_pinned_release(self):
        self.env["COMMITKIN_INSTALL_VERSION"] = self.env["TEST_TAG"]
        result = self.install("Linux", "amd64")
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertEqual((self.assets / "commitkin-linux-amd64").read_bytes(), self.binary.read_bytes())
        (self.assets / "checksums.txt").write_text("bad  commitkin-linux-amd64\n")
        self.assertNotEqual(0, self.install("Linux", "amd64").returncode)

    def test_native_binary(self):
        result = self.install()
        self.assertEqual(0, result.returncode, result.stderr)
        version = json.loads((DIST / "metadata.json").read_text())["version"]
        self.assertEqual(f"commitkin {version}\n",
                         subprocess.check_output([self.binary, "--version"], text=True))

    def test_bundled_skill(self):
        result = self.install()
        self.assertEqual(0, result.returncode, result.stderr)
        for agent, config in [("codex", ".agents"), ("claude", ".claude"), ("cursor", ".cursor")]:
            with self.subTest(agent=agent), tempfile.TemporaryDirectory() as home:
                subprocess.run([self.binary, "skills", "install", agent], check=True,
                               cwd=home, env={"HOME": home, "PATH": ""}, capture_output=True)
                expected = {
                    Path(config, "skills/commitkin-check/SKILL.md"): (ROOT / ".agents/skills/commitkin-check/SKILL.md").read_bytes()
                }
                installed = {
                    path.relative_to(home): path.read_bytes() for path in Path(home).rglob("*") if path.is_file()
                }
                self.assertEqual(expected, installed)

    def test_failed_installs_preserve_existing_binary(self):
        self.bin_dir.mkdir()
        self.binary.write_bytes(b"previous")
        self.assertNotEqual(0, self.install("Windows", "amd64").returncode)
        self.assertNotEqual(0, self.install("Linux", "riscv64").returncode)
        asset = self.assets / "commitkin-linux-amd64"
        asset.unlink()
        self.assertNotEqual(0, self.install("Linux", "amd64").returncode)
        asset.write_bytes(b"truncated download")
        self.assertNotEqual(0, self.install("Linux", "amd64").returncode)
        self.assertEqual(b"previous", self.binary.read_bytes())
        self.assertEqual([self.binary], list(self.bin_dir.iterdir()))


if __name__ == "__main__":
    unittest.main()
