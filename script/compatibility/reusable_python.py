"""Exercise anonymous Python checks in two disposable Git repositories."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile


def git(directory, *args):
    return subprocess.check_output(
        ["git", "-c", "user.name=Example", "-c", "user.email=example@example.invalid",
         "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", *args],
        cwd=directory, text=True,
    ).strip()


def commit(directory, message):
    git(directory, "add", ".")
    git(directory, "commit", "-qm", message)
    return git(directory, "rev-parse", "HEAD")


def package(directory, module, value):
    directory.mkdir(parents=True, exist_ok=True)
    (directory / "pyproject.toml").write_text(f"""[build-system]
requires = ["setuptools==84.2.1", "wheel==0.48.0"]
build-backend = "setuptools.build_meta"
[project]
name = "example-{module}"
version = "1.0"
[tool.setuptools]
py-modules = ["{module}"]
""")
    (directory / f"{module}.py").write_text(f"units = {value}\n")


def demo(binary, work, image, edge_cases):
    app = work / "consumer"
    library = work / "producer"
    package(library, "measures", 2)
    package(app / "fixtures/measures", "measures", 2)
    package(app / "fixtures/rates", "rates", 3)
    (app / "pyproject.toml").write_text("""[project]
name = "example-invoices"
version = "1.0"
dependencies = ["example-measures==1.0", "example-rates==1.0"]
""")
    for directory in (app, library):
        git(directory, "init", "-q")
    base = commit(library, "Initial release")
    config_text = """version: 1
ecosystem: python
runtime: "3.13"
setup:
  - pip install pytest==9.0.2 setuptools==84.2.1 wheel==0.48.0
  - pip install --no-build-isolation ./fixtures/measures ./fixtures/rates
dependencies:
  example-measures: pytest -q
  example-rates: python -m pytest -q test_invoice.py::test_invoice
"""
    (app / "test_invoice.py").write_text("""import measures
import rates


def test_invoice():
    assert measures.units * rates.units == 6
""")
    commit(app, "Existing consumer tests")
    target_args = [str(app), "--ecosystem", "python"]
    execution = ["--allow-setup", "--cache-dir", str(work / "cache")]
    if image:
        execution += ["--image", image]

    def check(expected, *args):
        result = subprocess.run([binary, *args], cwd=library, text=True, stdout=subprocess.PIPE)
        print(result.stdout.strip(), flush=True)
        report = json.loads(result.stdout)
        if (report["verdict"] != expected or
                result.returncode != {"pass": 0, "preview": 0, "written": 0, "discovered": 0, "regression": 1}.get(expected, 2)):
            raise RuntimeError(f"Expected {expected}")
        return report

    init = ["init", "--ecosystem", "python", "--dir", str(app), "--package", "example-measures", "--package", "example-rates"]
    preview = check("preview", *init)
    if check("written", *init, "--write")["preview"] != preview["preview"]:
        raise RuntimeError("Preview differs from written config")
    config = app / ".commitkin.yml"
    config.write_text(config_text)
    commit(app, "Offer selected tests for both dependencies")
    discovered = check("discovered", "discover", "--local", str(work), "--ecosystem", "python", "--package", "example-measures")
    consumer, = discovered["consumers"]
    manifest = consumer["config_sha256"]
    for name in ("example-measures", "example-rates"):
        check("pass", "verify", *target_args, "--package", name, *execution)
    check("pass", "check", *target_args, *execution, "--expect-config", manifest)
    # Change only a fictional producer. All four attempts use the same consumer tests.
    package(library, "measures", 4)
    head = commit(library, "Deliberate fixture incompatibility")
    tested = check("regression", "check", *target_args, "--base", base, "--head", head,
                   *execution, "--offline-setup")
    attempts = tested["execution"]["attempts"]
    if [a["status"] for a in attempts] != ["pass", "fail", "fail", "pass"]:
        raise RuntimeError("Missing repeat or rollback")
    if edge_cases:
        package(library, "measures", 2)
        project = library / "pyproject.toml"
        project.write_text(project.read_text().replace("wheel==0.48.0", "wheel==0.45.1"))
        changed = commit(library, "Change only the build dependency pin")
        compare = ["check", *target_args, "--base", base, "--head", changed, *execution]
        producer = check("pass", *compare)["producer"]
        if producer["base"]["backends_sha256"] == producer["candidate"]["backends_sha256"]:
            raise RuntimeError("Distinct build requirements used the same archive")
        if check("pass", *compare, "--offline-setup")["producer"] != producer:
            raise RuntimeError("Offline build inputs changed")
    if git(app, "status", "--porcelain"):
        raise RuntimeError("Consumer checkout changed")
    # Deliberately change the config after verification. No setup should run.
    config.write_text(config.read_text() + "# Edited\n")
    check("incomplete", "verify", *target_args, "--package", "example-measures", "--expect-config", manifest)
    config.write_text("version: 2\n")
    check("incomplete", "verify", *target_args, "--package", "example-measures")
    if edge_cases:
        verify = ["verify", *target_args, "--package", "example-measures", *execution]
        config.write_text("""version: 1
ecosystem: python
runtime: "3.13"
setup:
  - pip install pytest==9.0.2
dependencies:
  example-measures: pytest
""")
        missing = check("setup_error", *verify)
        if "did not install" not in missing["error"]:
            raise RuntimeError("Missing dependency went undetected")
        config.write_text(config.read_text().replace("pytest==9.0.2", "pytest==9.0.2 ./fixtures/measures"))
        wrong = check("setup_error", *verify, "--release", "2.0")
        if "Wrong upstream release" not in wrong["error"]:
            raise RuntimeError("Wrong release went undetected")
        for expected, test in [
            ("skipped", "import pytest\nimport measures\ndef test_invoice():\n    pytest.skip()\n"),
            ("unverified_load", "def test_invoice():\n    assert True\n"),
            ("inconclusive", "import measures\n"),
        ]:
            (app / "test_invoice.py").write_text(test)
            check(expected, *verify)
        other = app / "test_other.py"
        other.write_text("import measures\ndef test_other():\n    assert measures.units == 2\n")
        (app / "test_invoice.py").write_text("def test_math():\n    assert 1 + 1 == 2\n")
        config.write_text(config.read_text().replace("example-measures: pytest", "example-measures: pytest -k test_math"))
        check("unverified_load", *verify)
        other.unlink()
        # Pytest imports iniconfig itself, even for a test that never uses it.
        config.write_text("""version: 1
ecosystem: python
runtime: "3.13"
setup:
  - pip install pytest==9.0.2 iniconfig==2.3.1
dependencies:
  iniconfig: pytest -q
""")
        verify = ["verify", *target_args, "--package", "iniconfig", "--release", "2.3.1", *execution]
        test = app / "test_invoice.py"
        test.write_text("def test_invoice():\n    assert True\n")
        check("unverified_load", *verify)
        other.write_text("import iniconfig\nimport pytest\n@pytest.mark.slow\ndef test_other():\n    assert iniconfig\n")
        config.write_text(config.read_text().replace("pytest -q", "pytest -q -k test_invoice"))
        check("unverified_load", *verify)
        config.write_text(config.read_text().replace("-k test_invoice", '-m "not slow"'))
        check("unverified_load", *verify)
        test.write_text("import iniconfig\ndef test_invoice():\n    assert iniconfig\n")
        check("pass", *verify)
        test.write_text("""def test_invoice():
    from iniconfig import IniConfig
    assert IniConfig("invoice.ini", data="[cart]\\nunits=3")["cart"]["units"] == "3"
""")
        miss = check("setup_error", *verify, "--offline-setup")
        if "no matching cached" not in miss["error"]:
            raise RuntimeError("Stale cache was accepted")
        check("pass", *verify)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--image", help="local Python 3.13 image ID")
    parser.add_argument("--edge-cases", action="store_true", help="also check changed build pins, installations and import evidence")
    args = parser.parse_args()
    os.environ.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
    with tempfile.TemporaryDirectory() as tmp:
        demo(args.binary.resolve(), Path(tmp), args.image, args.edge_cases)
