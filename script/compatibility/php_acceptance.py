"""Run Guzzle's HTTP body middleware test against packaged PSR-7 revisions."""
import argparse
import json
import os
import subprocess
import tarfile
import tempfile
from pathlib import Path

from acceptance import HERE, ROOT, add, archive_git, mirror_repository, verify

PSR7 = "a70f5c95fb43bc83f07c9c948baa0dc1829bf201"
GUZZLE = "d281ed313b989f213357e3be1a179f02196ac99b"
IMAGE = "composer:2.8.12@sha256:5248900ab8b5f7f880c2d62180e40960cd87f60149ec9a1abfd62ac72a02577c"
TEST = "tests/PrepareBodyMiddlewareTest.php"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    cache = parser.parse_args().cache.resolve()
    cache.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        producer = work / "psr7"
        mirror = mirror_repository("guzzle/psr7", cache)
        consumer = mirror_repository("guzzle/guzzle", cache)
        for repo, tag in [(mirror, "2.7.0"), (consumer, "7.9.2")]:
            subprocess.run(["git", "-C", repo, "fetch", "-q", "origin", "tag", tag], check=True)
        subprocess.run(["git", "clone", "-q", mirror, producer], check=True)

        def git(*args):
            return subprocess.check_output(["git", "-C", producer, *args], text=True).strip()

        source = work / "consumer.tar"
        archive_git(consumer, GUZZLE, source)
        with tarfile.open(source, "a") as archive:
            # Guzzle excludes its tests from distribution archives. Restore the upstream test verbatim.
            add(archive, TEST, subprocess.check_output(["git", "-C", consumer, "show", f"{GUZZLE}:{TEST}"]))
            add(archive, "composer.lock", (HERE / "guzzle-composer.lock").read_bytes())
        changes = []
        for name, role in [("comment", "control"), ("removed-stream-for", "incident")]:
            git("checkout", "-q", "--detach", PSR7)
            path = producer / "src/Utils.php"
            text = path.read_text()
            method = "public static function streamFor("
            if text.count(method) != 1:
                raise ValueError("Expected one Utils::streamFor definition")
            path.write_text(text + "\n// Replay control.\n" if role == "control" else text.replace(method, "public static function removedStreamFor("))
            git("-c", "user.name=Replay", "-c", "user.email=replay@localhost", "commit", "-qam", name)
            changes.append(dict(pr=name, role=role, base=PSR7, candidate=git("rev-parse", "HEAD")))
        verify(work, producer, [("guzzle", source)], changes, IMAGE,
               package=dict(ecosystem="php", package="guzzlehttp/psr7", manifest="composer.json"),
               suite=dict(lockfile="composer.lock", command=["vendor/bin/phpunit", "--filter", "testAddsTransferEncodingWhenNoContentLength", TEST]),
               regression_consumer="guzzle")
        report = json.loads((work / "go-removed-stream-for/ci-reports.json").read_text())["guzzle"]
        if len(report["candidate"]) != 2:
            raise ValueError("Expected two candidate attempts")
        if not all("undefined method" in run["failure"] and "Utils::streamFor" in run["failure"] for run in report["candidate"]):
            raise ValueError("The downstream test failed for a different reason")

        subprocess.run(["go", "test", "-count=1", "-v", "-run", "^TestPHPUnitEvidenceInDocker$"], cwd=ROOT / "runner",
                       env={**os.environ, "COMMITKIN_PHP_REPLAY_DIR": str(work / "go-comment"), "COMMITKIN_PHP_IMAGE": IMAGE}, check=True)


if __name__ == "__main__":
    main()
