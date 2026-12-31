"""Build, install and test one Python distribution inside the runner's containers."""
import base64
import csv
import fnmatch
import hashlib
import importlib.metadata as metadata
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import sysconfig
import tarfile
import tempfile
import tomllib
import traceback
import unittest
import zipfile
from email.parser import BytesParser

WHEELS = Path("/opt/commitkin/wheels")
PYTHON = Path("/tmp/commitkin-venv/bin/python")
NAME = r"[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?"


def normalized(name):
    return re.sub(r"[-_.]+", "-", name).lower()


def run(*args):
    subprocess.run(args, check=True)


def digest(file):
    with file.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def manifest(directory):
    file = directory / "pyproject.toml"
    return tomllib.loads(file.read_text()) if file.is_file() else {}


def glob_match(parts, patterns):
    # uv workspace globs match one path segment per wildcard, unlike fnmatch's "*".
    if not patterns:
        return not parts
    if patterns[0] == "**":
        return any(glob_match(parts[index:], patterns[1:]) for index in range(len(parts) + 1))
    return bool(parts) and fnmatch.fnmatchcase(parts[0], patterns[0]) and glob_match(parts[1:], patterns[1:])


def glob_parts(pattern):
    # A workspace glob may start with ./ or end with /.
    return [part for part in pattern.split("/") if part not in ("", ".")]


def standalone(directory):
    if "workspace" in manifest(directory).get("tool", {}).get("uv", {}):
        raise ValueError("Choose a standalone project; uv workspaces share their lockfile")
    for parent in directory.parents:
        if not parent.is_relative_to("/work"):
            break
        workspace = manifest(parent).get("tool", {}).get("uv", {}).get("workspace", {})
        relative = directory.relative_to(parent).parts
        if any(glob_match(relative, glob_parts(pattern)) for pattern in workspace.get("members", [])) and not any(
            glob_match(relative, glob_parts(pattern)) for pattern in workspace.get("exclude", [])
        ):
            raise ValueError("This project is a uv workspace member")


def requirements(lock):
    if lock == "uv.lock":
        text = subprocess.check_output(["uv", "export", "--locked", "--format", "requirements-txt",
                                        "--no-emit-project", "--no-header", "--no-annotate"], text=True)
    else:
        text = Path(lock).read_text()
    lines = []
    for line in re.sub(r"\\\r?\n", " ", text).splitlines():
        line = re.sub(r"(?:^|\s)#.*", "", line).strip()
        if not line:
            continue
        requirement, *hashes = re.split(r"\s+--hash=", line)
        if not re.fullmatch(NAME + r"(?:\[[\w., -]+\])?\s*==\s*[\w.+!-]+(?:\s*;[^@\\]+)?", requirement) or not hashes or not all(
            re.fullmatch(r"sha256:[0-9a-fA-F]{64}", value) for value in hashes
        ):
            raise ValueError("Use registry dependencies with exact versions and SHA-256 hashes")
        lines.append(line)
    pins = Path("/tmp/commitkin-pins.txt")
    pins.write_text("\n".join(lines) + "\n")
    return pins


def prepare(lock):
    pins = requirements(lock)
    WHEELS.mkdir(parents=True, exist_ok=True)
    run(sys.executable, "-m", "pip", "download", "--only-binary=:all:", "--require-hashes", "-r", pins, "-d", WHEELS)
    # Common offline build backends. An owner can supply extra backend wheels in the reviewed image.
    run(sys.executable, "-m", "pip", "download", "--only-binary=:all:", "-d", WHEELS, "setuptools", "wheel", "hatchling", "flit-core", "uv-build")


def build(name, wheels=WHEELS, output="/output/change.whl"):
    if normalized(manifest(Path.cwd())["project"]["name"]) != name:
        raise ValueError("Producer manifest has a different distribution name")
    if command := os.environ.get("COMMITKIN_BUILD_SETUP"):
        run("sh", "-ec", command)
    with tempfile.TemporaryDirectory() as folder:
        run(sys.executable, "-m", "pip", "wheel", "--no-deps", "--no-index", "--find-links", wheels, "-w", folder, ".")
        wheel, = Path(folder).glob("*.whl")
        shutil.copyfile(wheel, output)


def wheel_identity(archive, name):
    with zipfile.ZipFile(archive) as wheel:
        info, = [f[:-len("/METADATA")] for f in wheel.namelist() if re.fullmatch(r"[^/]+\.dist-info/METADATA", f)]
        meta = BytesParser().parsebytes(wheel.read(info + "/METADATA"))
        if normalized(meta["Name"]) != name:
            raise ValueError("Wheel contains a different distribution")
        tags = [tag.split("-") for tag in BytesParser().parsebytes(wheel.read(info + "/WHEEL")).get_all("Tag")]
    # A universal wheel lists py2-none-any and py3-none-any; its filename compresses them to py2.py3-none-any.
    compressed = "-".join(".".join(dict.fromkeys(tag[part] for tag in tags)) for part in range(3))
    return info.removesuffix(".dist-info") + "-" + compressed + ".whl"


def install(lock, name):
    pins = requirements(lock)
    run(sys.executable, "-m", "venv", PYTHON.parents[1])
    os.environ.update(VIRTUAL_ENV=str(PYTHON.parents[1]), PATH=str(PYTHON.parent) + ":" + os.environ["PATH"])
    pip = [PYTHON, "-m", "pip", "install", "--no-index", "--find-links", WHEELS]
    report = Path("/tmp/commitkin-install.json")
    run(*pip, "--ignore-installed", "--report", report, "--only-binary=:all:", "--require-hashes", "-r", pins)
    selected = {normalized(row["metadata"]["name"]) for row in json.loads(report.read_text())["install"]}
    if name not in selected:
        raise ValueError("The target is not selected by the lockfile for this environment")
    project = manifest(Path.cwd())
    if "build-system" in project and project.get("tool", {}).get("uv", {}).get("package") is not False:
        run(*pip, "--no-deps", ".")
    archive = Path("/inputs/change.whl")
    with tempfile.TemporaryDirectory() as folder:
        wheel = Path(folder) / wheel_identity(archive, name)
        wheel.symlink_to(archive)
        run(*pip, "--no-deps", "--force-reinstall", wheel)
        snapshot = [PYTHON, "-I", "/suite.py", "snapshot", name]
        before = subprocess.check_output(snapshot)
        if command := os.environ.get("COMMITKIN_SETUP"):
            run("sh", "-ec", command)
        if subprocess.check_output(snapshot) != before:
            raise ValueError("Setup changed files the target's imports resolve against")
        run(PYTHON, "-m", "pip", "check")
        if lock == "uv.lock":
            check_project_requirements(project)

        run(PYTHON, "-I", "/suite.py", "verify", name)


def check_project_requirements(project):
    # A virtual uv project isn't installed, so pip check cannot see its version constraints.
    requirements = list(project.get("project", {}).get("dependencies", []))
    uv = project.get("tool", {}).get("uv", {})
    requirements.extend(uv.get("dev-dependencies", []))
    groups = project.get("dependency-groups", {})
    selected = uv.get("default-groups", ["dev"])
    pending = list(groups if selected == "all" else selected)
    visited = set()
    while pending:
        group = pending.pop()
        if group in visited:
            continue
        visited.add(group)
        for requirement in groups.get(group, []):
            if isinstance(requirement, str):
                requirements.append(requirement)
            else:
                pending.append(requirement["include-group"])
    if requirements:
        report = Path("/tmp/commitkin-project.json")
        run(PYTHON, "-m", "pip", "install", "--dry-run", "--report", report, "--no-index", "--only-binary=:all:", *requirements)
        if json.loads(report.read_text())["install"]:
            raise ValueError("The tested wheel or its dependencies do not satisfy the app's declared requirements")


def unowned_files(name):
    # Files no other distribution records: the target's own, plus any a setup step added that could
    # shadow them. Packages setup installs are recorded and show up in the dependency evidence instead.
    def real(path):
        return Path(path).parent.resolve() / Path(path).name
    owned = {real(dist.locate_file(file)) for dist in metadata.distributions()
             if normalized(dist.metadata["Name"]) != name for file in dist.files or []}
    roots = {Path(sysconfig.get_path(scheme)).resolve(): Path(sysconfig.get_path(scheme)) for scheme in ("platlib", "purelib")}
    entries = []
    for root in roots.values():
        for path in root.rglob("*"):
            if "__pycache__" in path.relative_to(root).parts or (path.is_dir() and not path.is_symlink()) or real(path) in owned:
                continue
            entries.append((str(path.relative_to(root)), os.readlink(path) if path.is_symlink() else digest(path)))
    return hashlib.sha256(json.dumps(sorted(entries)).encode()).hexdigest()


def installed_contents(dist):
    # The files as they are now. RECORD holds what pip wrote at install time, which setup can change since.
    paths = sorted((str(file), Path(dist.locate_file(file))) for file in dist.files or [] if "__pycache__" not in file.parts)
    return [(file, digest(path) if path.is_file() else None) for file, path in paths]


def verify_wheel(name):
    archive = Path("/inputs/change.whl")
    target = metadata.distribution(name)
    installed = json.loads(target.read_text("direct_url.json"))["archive_info"]["hashes"]["sha256"]
    if installed != digest(archive):
        raise ValueError("Installed wheel digest differs from the built wheel")
    with zipfile.ZipFile(archive) as wheel:
        record, = [f for f in wheel.namelist() if re.fullmatch(r"[^/]+\.dist-info/RECORD", f)]
        files = dict((str(f), f) for f in target.files)
        for filename, checksum, _ in csv.reader(io.StringIO(wheel.read(record).decode())):
            if filename == record:
                continue
            algorithm, expected = checksum.split("=", 1)
            installed_file = files.get(filename)
            if installed_file is None:
                # pip spreads wheel .data entries into the environment's installation scheme.
                data_dir, scheme, relative = filename.split("/", 2)
                if not data_dir.endswith(".data") or scheme not in {"purelib", "platlib", "headers", "scripts", "data"}:
                    raise ValueError("Missing installed wheel file: " + filename)
                if scheme == "headers":
                    candidates = [f for f in files.values() if str(f).endswith("/" + relative) and "/include/" in str(f)]
                    installed_file, = candidates
                else:
                    destination = Path(sysconfig.get_path(scheme)) / relative
                    key = os.path.relpath(destination, target.locate_file(""))
                    installed_file = files[key]
                if scheme == "scripts":
                    with wheel.open(filename) as original:
                        shebang = original.readline()
                        if shebang.rstrip() in {b"#!python", b"#!pythonw"}:
                            rewritten = b"#!" + os.fsencode(sys.executable) + b"\n" + original.read()
                            if installed_file.locate().read_bytes() != rewritten:
                                raise ValueError("Installed wheel script differs: " + filename)
                            continue
            with installed_file.locate().open("rb") as source:
                actual = hashlib.file_digest(source, algorithm).digest()
            if base64.urlsafe_b64encode(actual).decode().rstrip("=") != expected:
                raise ValueError("Installed file differs from wheel: " + filename)
    return installed


def dependency_digest(name):
    siblings = sorted((normalized(dist.metadata["Name"]), dist.version, installed_contents(dist)) for dist in metadata.distributions()
                      if normalized(dist.metadata["Name"]) != name)
    return hashlib.sha256(json.dumps(siblings).encode()).hexdigest()


def verify(name):
    archive = Path("/inputs/change.whl")
    installed = verify_wheel(name)
    dependencies = dependency_digest(name)
    print("COMMITKIN_PACKAGE " + json.dumps(dict(installed=installed, artifact=digest(archive), dependencies=dependencies)))


# NonCallableMock.__repr__ quotes the optional name and spec using repr(str).
QUOTED_STRING = r"""(?:'(?:[^'\\\r\n]|\\.)*'|"(?:[^"\\\r\n]|\\.)*")"""
MOCK_REPR = re.compile(
    r"(<(?:Mock|MagicMock|AsyncMock|NonCallableMock|NonCallableMagicMock|PropertyMock|ThreadingMock)"
    rf"(?: name={QUOTED_STRING})?(?: spec(?:_set)?={QUOTED_STRING})? id=')[0-9]+('>)"
)


def cause(message):
    message = re.sub(r"\bat 0x[0-9a-fA-F]+\b", "at <address>", message)
    return MOCK_REPR.sub(r"\g<1><id>\2", message)


class PytestResults:
    def __init__(self):
        self.passed = 0
        self.failures = []
        self.uncollected = False

    # A test module that cannot be imported, for example because the target no longer defines a name.
    def pytest_collectreport(self, report):
        if report.failed:
            self.uncollected = True
            text = str(report.longrepr).strip()
            raised = [line[1:].strip() for line in text.splitlines() if line.startswith("E ")]
            self.failures.append((report.nodeid or "collection") + " collect " + cause(" ".join(raised) or text.splitlines()[-1]))

    def pytest_runtest_logreport(self, report):
        if report.when == "call" and report.passed and not hasattr(report, "wasxfail"):
            self.passed += 1
        if report.failed:
            crash = getattr(report.longrepr, "reprcrash", None)
            self.failures.append(report.nodeid + " " + report.when + " " + cause(crash.message if crash else str(report.longrepr)))


class UnitResults(unittest.TextTestResult):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.passed = 0
        self.causes = []
        self.incomplete = False

    def addSuccess(self, test):
        super().addSuccess(test)
        self.passed += 1

    def record(self, test, err):
        self.causes.append(test.id() + " " + cause("".join(traceback.format_exception_only(*err[:2])).strip()))

    def addError(self, test, err):
        super().addError(test, err)
        if isinstance(test, unittest.loader._FailedTest):
            # A test module that cannot be imported. The loader's message ends with the import's own error.
            self.causes.append(test.id() + " " + cause(str(err[1]).strip().splitlines()[-1]))
        elif not isinstance(test, unittest.TestCase):
            self.incomplete = True
        else:
            self.record(test, err)

    def addFailure(self, test, err):
        super().addFailure(test, err)
        self.record(test, err)

    def addSubTest(self, test, subtest, err):
        super().addSubTest(test, subtest, err)
        if err:
            self.record(subtest, err)


def tests():
    command = json.loads(os.environ["COMMITKIN_COMMAND"])
    framework = os.environ["COMMITKIN_FRAMEWORK"]
    # Match python -m's import path so consumer tests can import their checkout.
    sys.path.insert(0, os.getcwd())
    if framework == "pytest" and (command[:1] == ["pytest"] or command[:3] == ["python", "-m", "pytest"]):
        import pytest
        plugin = PytestResults()
        code = pytest.main(command[1:] if command[0] == "pytest" else command[3:], plugins=[plugin])
        # pytest stops before running any test when a module fails to import.
        if code == pytest.ExitCode.INTERRUPTED and plugin.uncollected:
            code = pytest.ExitCode.TESTS_FAILED
        passed, failures = plugin.passed, plugin.failures
    elif framework == "unittest" and command[:3] == ["python", "-m", "unittest"]:
        class Runner(unittest.TextTestRunner):
            resultclass = UnitResults
        result = unittest.main(module=None, argv=["unittest", *command[3:]], testRunner=Runner, exit=False).result
        passed, failures = result.passed, result.causes
        code = 2 if result.incomplete else int(not result.wasSuccessful())
    else:
        raise ValueError("Test command does not match the selected Python framework")
    print("COMMITKIN_RESULTS " + json.dumps(dict(passed=passed, failures=failures)), flush=True)
    return code


def main():
    mode, *args = sys.argv[1:]
    if mode == "verify":
        verify(args[0])
        return 0
    if mode == "snapshot":
        print(unowned_files(args[0]))
        return 0
    if mode == "run-tests":
        return tests()
    file, *names = args
    root = Path("/work")
    root.mkdir(exist_ok=True)
    with tarfile.open("/inputs/source.tar") as archive:
        # GitHub archives use one top-level directory and may include safe relative symlinks.
        archive.extractall(root, filter="data")
    source, = root.iterdir()
    directory = source / Path(file).parent
    if not directory.resolve().is_relative_to(source.resolve()):
        raise ValueError("Package directory is outside the checkout")
    os.chdir(directory)
    standalone(directory)
    os.environ.update(UV_PYTHON_DOWNLOADS="never", UV_NO_BUILD="1", PIP_DISABLE_PIP_VERSION_CHECK="1")
    if mode == "prepare":
        prepare(Path(file).name)
        return 0
    os.environ.update(PIP_NO_INDEX="1", PIP_FIND_LINKS=str(WHEELS), UV_OFFLINE="1")
    if mode == "build":
        build(names[0])
    else:
        install(Path(file).name, names[0])
        print("COMMITKIN_TEST_START", flush=True)
        return subprocess.run([PYTHON, "/suite.py", "run-tests"]).returncode
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception:
        traceback.print_exc()
        sys.exit(2)
