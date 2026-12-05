"""Run serde_json's integer serialization test against packaged itoa revisions."""
import argparse
import json
import subprocess
import tarfile
import tempfile
from pathlib import Path

from acceptance import HERE, add, archive_git, mirror_repository, verify

ITOA = "e2766b868e4ac1ae2bf5bea1ac43d4c0da23b899"
SERDE_JSON = "efa66e3a1d61459ab2d325f92ebe3acbd6ca18b1"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    cache = parser.parse_args().cache.resolve()
    cache.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        producer = work / "itoa"
        mirror = mirror_repository("dtolnay/itoa", cache)
        consumer = mirror_repository("serde-rs/json", cache)
        for repo, tag in [(mirror, "1.0.15"), (consumer, "v1.0.145")]:
            subprocess.run(["git", "-C", repo, "fetch", "-q", "origin", "tag", tag], check=True)
        subprocess.run(["git", "clone", "-q", mirror, producer], check=True)

        def git(*args):
            return subprocess.check_output(["git", "-C", producer, *args], text=True).strip()

        git("checkout", "-q", "--detach", ITOA)
        source = work / "consumer.tar"
        archive_git(consumer, SERDE_JSON, source)
        with tarfile.open(source, "a") as archive:
            add(archive, "Cargo.lock", (HERE / "serde-json-Cargo.lock").read_bytes())
        changes = []
        for name, role in [("comment", "control"), ("removed-format", "incident")]:
            path = producer / "src/lib.rs"
            text = path.read_text()
            if "pub fn format<" not in text:
                raise ValueError("The itoa producer no longer defines format")
            path.write_text(text + "\n// Replay control.\n" if role == "control" else text.replace("pub fn format<", "pub fn replay_format<"))
            git("-c", "user.name=Replay", "-c", "user.email=replay@localhost", "commit", "-qam", name)
            changes.append(dict(pr=name, role=role, base=ITOA, candidate=git("rev-parse", "HEAD")))
        verify(work, producer, [("serde-json", source)], changes, "rust:1.100.1-bookworm",
               package=dict(ecosystem="rust", package="itoa", manifest="Cargo.toml"),
               suite=dict(lockfile="Cargo.lock", command=["cargo", "test", "--test", "test", "test_write_u64", "--", "--exact"]),
               regression_consumer="serde-json")
        report = json.loads((work / "go-removed-format/ci-reports.json").read_text())["serde-json"]
        if len(report["candidate"]) != 2:
            raise ValueError("Expected two candidate attempts")
        if not all("Downstream build failed" in a["failure"] and "E0599" in a["failure"] and "format" in a["failure"] for a in report["candidate"]):
            raise ValueError("The downstream build failed for a different reason")


if __name__ == "__main__":
    main()
