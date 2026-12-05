"""Run frozen HTTPX wheels against Starlette 0.36.3's original TestClient tests."""
import argparse
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile

from acceptance import HERE, add, archive_git, mirror_repository, verify


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    cache = parser.parse_args().cache.resolve()
    cache.mkdir(parents=True, exist_ok=True)
    producer = mirror_repository("encode/httpx", cache)
    consumer = mirror_repository("Kludex/starlette", cache)
    change = dict(pr="httpx-0.28", role="incident", base="609df7ecc0f7cb10a1c998aa9c269bba77337c5f",
                  candidate="80960fa31918d7663c3f4c3ad61661cf0e80628f")
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        source = work / "consumer.tar"
        archive_git(consumer, "be4f3e110ed1172ec9cb47a6209bd899a0d3a604", source)
        with tarfile.open(source, "a") as out:
            add(out, "requirements.txt", (HERE / "starlette-requirements.txt").read_bytes())
        # HTTPX's build backend needs its readme plugin, even in an offline build.
        dockerfile = """FROM ghcr.io/astral-sh/uv:python3.13-bookworm-slim
RUN python -m pip download --only-binary=:all: -d /opt/commitkin/wheels hatch-fancy-pypi-readme==24.1.0
"""
        image = subprocess.check_output(["docker", "build", "-q", "-"], input=dockerfile, text=True).strip()
        verify(work, producer, [("starlette", source)], [change], image,
               package=dict(ecosystem="python", package="httpx", manifest="pyproject.toml"),
               suite=dict(lockfile="requirements.txt", framework="pytest", command=[
                   "python", "-m", "pytest", "-q", "-W", "ignore:The 'app' shortcut is now deprecated:DeprecationWarning",
                   "tests/test_testclient.py::test_use_testclient_in_endpoint"]), regression_consumer="starlette")
        report = json.loads((work / "go-httpx-0.28/ci-reports.json").read_text())["starlette"]
        message = "Client.__init__() got an unexpected keyword argument 'app'"
        if not all(message in attempt["failure"] for attempt in report["candidate"]):
            raise ValueError("The downstream test failed for a different reason")


if __name__ == "__main__":
    main()
