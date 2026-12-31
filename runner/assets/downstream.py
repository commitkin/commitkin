"""Anonymous Python adapter. Only Docker invokes this file, once per stage."""
import builtins
from contextlib import contextmanager
import hashlib
import importlib.metadata as metadata
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import sys
import tarfile

sys.path.insert(0, "/")
import suite

ROOT = Path("/tmp/consumer")
VENV = Path("/tmp/venv")
PYTHON = VENV / "bin/python"
ARCHIVE = Path("/inputs/change.whl")
OPTIONS = json.loads(os.environ["COMMITKIN_INPUT"])
NAME = OPTIONS["package"]


def checksum(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def unpack(name):
    with tarfile.open("/inputs/" + name) as archive:
        archive.extractall("/tmp", filter="data")


def preserve_source():
    # Compare every original file with the read-only input, including test data
    # and locks. Editable installs may add generated files such as egg-info.
    with tarfile.open("/inputs/consumer.tar") as archive:
        for entry in archive:
            file = Path("/tmp") / entry.name
            if entry.issym() and file.is_symlink() and os.readlink(file) == entry.linkname:
                continue
            if (not file.is_file() or file.is_symlink() or not file.resolve().is_relative_to(ROOT)
                    or suite.digest(file) != hashlib.file_digest(archive.extractfile(entry), "sha256").hexdigest()):
                raise ValueError("Consumer file changed: " + entry.name)


def activate():
    os.environ.update(VIRTUAL_ENV=str(VENV), PATH=str(PYTHON.parent) + ":" + os.environ["PATH"])
    os.chdir(ROOT / OPTIONS["workdir"])


def prepare():
    unpack("consumer.tar")
    suite.run(sys.executable, "-I", "-m", "venv", "--copies", VENV)
    activate()
    report = Path("/tmp/report.json")
    upstream = None
    for args in OPTIONS["setup"]:
        suite.run(PYTHON, "-I", "-m", "pip", "install", "--no-compile", "--report", report, *args)
        for item in json.loads(report.read_text())["install"]:
            if suite.normalized(item["metadata"]["name"]) == NAME:
                upstream = item
    if not upstream:
        raise ValueError("Setup did not install " + NAME)
    info = upstream["download_info"]
    version = upstream["metadata"]["version"]
    if OPTIONS["release"]:
        if version != OPTIONS["release"]:
            raise ValueError(f"Wrong upstream release: installed {version}, expected {OPTIONS['release']}")
        if upstream["is_direct"] or not info["url"].startswith("https://files.pythonhosted.org/"):
            raise ValueError("Expected a registry release of " + NAME)
    Path("/tmp/selected.json").write_text(json.dumps({
        "version": version, "hash": info.get("archive_info", {}).get("hashes", {}).get("sha256", ""),
    }))
    suite.run(PYTHON, "-I", "-m", "pip", "check")
    preserve_source()


def install():
    unpack("prepared.tar")
    activate()
    if ARCHIVE.exists():
        wheel = Path("/tmp") / suite.wheel_identity(ARCHIVE, NAME)
        if wheel.parent != Path("/tmp"):
            raise ValueError("Invalid wheel filename")
        wheel.symlink_to(ARCHIVE)
        suite.run(PYTHON, "-I", "-m", "pip", "install", "--no-index", "--no-deps",
                  "--no-compile", "--force-reinstall", wheel)
        suite.run(PYTHON, "-I", "-m", "pip", "check")
    preserve_source()


class Reports(suite.PytestResults):
    def __init__(self):
        super().__init__()
        self.calls = []
        self.skips = []
        self.errors = 0

    def pytest_runtest_logreport(self, report):
        super().pytest_runtest_logreport(report)
        if report.skipped or hasattr(report, "wasxfail"):
            self.skips.append(report.nodeid)
        elif report.when == "call" and (report.passed or report.failed):
            self.calls.append(report.nodeid)
        elif report.failed:
            self.errors += 1

    def pytest_collectreport(self, report):
        super().pytest_collectreport(report)
        if report.skipped:
            self.skips.append(report.nodeid)


def target_modules(files):
    return {name: str(path) for name, module in tuple(sys.modules.items())
            if getattr(module, "__file__", None) and (path := Path(module.__file__).resolve()) in files}


def run_pytest(pytest, reports, files):
    # A module can already be cached by pytest or a deselected test module.
    # Keep explicit consumer imports even when they add nothing to sys.modules.
    runner_files = set(files)
    for dist in metadata.distributions():
        if suite.normalized(dist.name) in {"pytest", "pluggy", "iniconfig", "packaging", "pygments", "colorama"}:
            runner_files.update(Path(dist.locate_file(f)).resolve() for f in dist.files or [])
    collected = {}
    executed = {}

    @contextmanager
    def capture():
        before = set(sys.modules)
        imports = set()
        original = builtins.__import__

        def observe(name, globals=None, locals=None, fromlist=(), level=0):
            module = original(name, globals, locals, fromlist, level)
            if not level and name in before and globals and globals.get("__file__"):
                imports.add((name, globals["__file__"]))
            return module

        builtins.__import__ = observe
        try:
            yield imports
        finally:
            builtins.__import__ = original
            # Include first loads through importlib and other indirect imports.
            imports.update((name, None) for name in sys.modules.keys() - before)

    class Imports:
        @pytest.hookimpl(hookwrapper=True)
        def pytest_make_collect_report(self, collector):
            if isinstance(collector, pytest.Module):
                with capture() as imports:
                    collected[collector.path] = imports
                    yield
            else:
                yield

        @pytest.hookimpl(hookwrapper=True)
        def pytest_runtest_protocol(self, item):
            with capture() as imports:
                executed[item.nodeid] = (item.path, imports)
                yield

    paths = sys.path.copy()
    sys.path.insert(0, os.getcwd())
    try:
        code = pytest.main(OPTIONS["tests"], plugins=[reports, Imports()])
    finally:
        # Collection can add checkout directories containing generated egg-info.
        sys.path[:] = paths
    evidence = set()
    for nodeid in reports.calls:
        path, imports = executed[nodeid]
        evidence.update(collected.get(path, ()))
        evidence.update(imports)
    modules = target_modules(files)
    loaded = set()
    for name, source in evidence:
        if name not in modules:
            continue
        if source:
            caller = Path(source).resolve()
            if not (caller.is_relative_to(ROOT) or (caller.is_relative_to(VENV) and caller not in runner_files)):
                continue
        loaded.add(modules[name])
    return code, sorted(loaded)


def measure():
    import pytest

    target, = [dist for dist in metadata.distributions() if suite.normalized(dist.name) == NAME]
    selected = json.loads(Path("/tmp/selected.json").read_text())
    if ARCHIVE.exists():
        artifact = suite.verify_wheel(NAME)
    else:
        if target.version != selected["version"]:
            raise ValueError("Upstream version changed after preparation")
        artifact = selected["hash"]
    files = {Path(target.locate_file(f)).resolve() for f in target.files or [] if f.hash}
    installed = checksum(suite.installed_contents(target))
    dependencies = suite.dependency_digest(NAME)
    reports = Reports()
    code, loaded = run_pytest(pytest, reports, files)
    if installed != checksum(suite.installed_contents(target)) or dependencies != suite.dependency_digest(NAME):
        raise ValueError("Installed files changed during tests")
    preserve_source()
    return dict(python=platform.python_version(), pip=metadata.version("pip"), pytest=pytest.__version__,
                selected_version=selected["version"], release_sha256=selected["hash"],
                version=target.version, installed=installed, artifact=artifact, dependencies=dependencies,
                loaded=loaded[:3], code=int(code), passed=reports.passed,
                failed=len(reports.calls) - reports.passed, skipped=len(reports.skips),
                failures=reports.failures, errors=reports.errors + int(reports.uncollected),
                tests_sha256=checksum([sorted(reports.calls), sorted(reports.skips)]))


def main():
    mode = sys.argv[1]
    if platform.python_version_tuple()[:2] != tuple(OPTIONS["runtime"].split(".")):
        raise ValueError("Python image does not match the declared runtime")
    # Keep pip, native extensions and test output off the artifact channel.
    with os.fdopen(os.dup(1), "wb") as output:
        os.dup2(2, 1)
        if mode == "prepare":
            prepare()
            with tarfile.open(fileobj=output, mode="w|") as archive:
                for file in (VENV, ROOT, Path("/tmp/selected.json")):
                    archive.add(file, arcname=file.name)
        elif mode == "backends":
            reqs = list(OPTIONS["build"])
            names = {suite.normalized(m.group(0)) for r in reqs if (m := re.match(r"^[A-Za-z0-9._-]+", r.strip()))}
            if "setuptools" in names and "wheel" not in names:
                reqs.insert(0, "wheel")
            suite.run(sys.executable, "-I", "-m", "pip", "download", "--only-binary=:all:",
                      "-d", "/tmp/wheels", *reqs)
            with tarfile.open(fileobj=output, mode="w|") as archive:
                archive.add("/tmp/wheels", arcname="wheels")
        elif mode == "build":
            unpack("producer.tar")
            unpack("backends.tar")
            os.chdir("/tmp/producer")
            suite.build(NAME, "/tmp/wheels", "/tmp/change.whl")
            with open("/tmp/change.whl", "rb") as wheel:
                shutil.copyfileobj(wheel, output)
        elif mode == "test":
            install()
            suite.run(PYTHON, "-I", __file__, "measure")
            output.write(Path("/tmp/result.json").read_bytes())
        elif mode == "measure":
            Path("/tmp/result.json").write_text(json.dumps(measure()))


if __name__ == "__main__":
    main()
