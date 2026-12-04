"""Replay an ansi-styles change against wrap-ansi's existing Node suite."""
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
    producer = mirror_repository("chalk/ansi-styles", cache)
    consumer = mirror_repository("chalk/wrap-ansi", cache)
    revision = "4e44ec236852ac3ca28a554dbc3b5fc396346f1d"
    change = dict(pr="underline-styles", role="control", base="faf414e7b479435b5a86b15ecb13fe89ecf5bd0e",
                  candidate="af41a9e440211e3e4761658a367575061890d470")
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        source = work / "consumer.tar"
        archive_git(consumer, revision, source)
        manifest = json.loads(subprocess.check_output(["git", "-C", consumer, "show", revision + ":package.json"]))
        # The upstream repository has no lockfile. Freeze its runtime and test dependencies;
        # the linter and declaration checker have separate suites and unrelated ansi-styles copies.
        del manifest["devDependencies"]["xo"], manifest["devDependencies"]["tsd"]
        with tarfile.open(source, "a") as out:
            add(out, "package.json", json.dumps(manifest).encode())
            add(out, "package-lock.json", (HERE / "wrap-ansi-lock.json").read_bytes())
        verify(work, producer, [("wrap-ansi", source)], [change], "node:24-bookworm",
               package=dict(ecosystem="npm", package="ansi-styles", manifest="package.json"),
               suite=dict(lockfile="package-lock.json", framework="node", command=["node", "--test", "test.js"]),
               regression_consumer="wrap-ansi")


if __name__ == "__main__":
    main()
