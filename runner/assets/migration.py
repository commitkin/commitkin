"""Install approved wheels and measure selected pytest files in separate containers."""
import contextlib
import hashlib
import importlib.metadata as metadata
import json
from pathlib import Path
import platform
import subprocess
import sys

ROOT = Path(__file__).parent
PACKAGES = ROOT / "packages"
sys.path.insert(0, str(ROOT))
from suite import PytestResults, installed_contents, normalized, requirements


def install(name):
    pins = requirements("requirements.txt")
    report = Path("/tmp/install.json")
    subprocess.run([
        sys.executable, "-I", "-m", "pip", "--isolated", "--disable-pip-version-check",
        "install", "--ignore-installed", "--no-compile", "--only-binary=:all:",
        "--require-hashes", "--target", PACKAGES, "--report", report, "-r", pins,
    ], check=True, stdout=sys.stderr)
    result = json.loads(report.read_text())
    wheels = {normalized(item["metadata"]["name"]): item for item in result["install"]}
    distributions = {normalized(dist.metadata["Name"]): dist
                     for dist in metadata.distributions(path=[str(PACKAGES)])}
    if wheels.keys() != distributions.keys() or len(wheels) != len(result["install"]):
        raise ValueError("Installed distributions differ from the wheel report")
    contents = {}
    for key, dist in distributions.items():
        wheel = wheels[key]
        if wheel["is_direct"] or wheel["metadata"]["version"] != dist.version:
            raise ValueError(f"Unexpected installation for {key}")
        contents[key] = installed_contents(dist)
    digest = hashlib.sha256(json.dumps(contents, sort_keys=True).encode()).hexdigest()
    target = wheels[name]["download_info"]
    return {
        "python": platform.python_version(), "pip": result["pip_version"],
        "version": distributions[name].version, "files": digest,
        "integrity": "sha256:" + target["archive_info"]["hashes"]["sha256"],
        "entry": target["url"].rsplit("/", 1)[-1],
    }


class MigrationResults(PytestResults):
    def __init__(self):
        super().__init__()
        self.identities = []
        self.skipped = 0
        self.files = set()

    def pytest_runtest_logreport(self, report):
        passed = self.passed
        super().pytest_runtest_logreport(report)
        self.files.add(report.nodeid.split("::", 1)[0])
        if self.passed > passed:
            self.identities.append(report.nodeid)
        if report.skipped or (report.passed and hasattr(report, "wasxfail")):
            self.skipped += 1


def measure(mode, paths):
    # Prefer the reviewed wheels to modules of the same name in the application.
    sys.path.insert(0, str(PACKAGES))
    sys.path.append(str(Path.cwd()))
    import pytest

    results = MigrationResults()
    with contextlib.redirect_stdout(sys.stderr):
        code = pytest.main(["-p", "no:cacheprovider", "--import-mode=importlib", *paths],
                           plugins=[results])
    if code == pytest.ExitCode.INTERRUPTED and results.uncollected:
        code = pytest.ExitCode.TESTS_FAILED
    if code not in (pytest.ExitCode.OK, pytest.ExitCode.TESTS_FAILED) or bool(code) != bool(results.failures):
        raise ValueError(f"Unexpected pytest result {code}")
    if not results.failures and results.files != set(paths):
        raise ValueError("Missing or unexpected pytest files")
    if mode == "probe" and (code or not results.passed or results.skipped):
        raise ValueError("Protected pytest probe did not fully pass")
    return {"passed": results.identities, "failures": results.failures, "skipped": results.skipped}


if __name__ == "__main__":
    mode, *args = sys.argv[1:]
    print(json.dumps(install(*args) if mode == "install" else measure(mode, args)))
