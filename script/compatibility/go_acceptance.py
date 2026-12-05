"""Replay a compatible Go change and a removed YAML API against Commitkin's own runner tests."""
import argparse
import json
import subprocess
import tempfile
from pathlib import Path

from acceptance import ROOT, archive_git, mirror_repository, verify

YAML = "c3552c15f996075a7634df5159d9161c67bf3d76"
CONSUMER = "2eb2f81993948014da5114bb565a7e831479f4fc"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, required=True)
    cache = parser.parse_args().cache.resolve()
    cache.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        producer = work / "yaml"
        mirror = mirror_repository("yaml/go-yaml", cache)
        subprocess.run(["git", "-C", mirror, "fetch", "-q", "origin", "tag", "v3.0.4"], check=True)
        subprocess.run(["git", "clone", "-q", mirror, producer], check=True)

        def git(*args):
            return subprocess.check_output(["git", "-C", producer, *args], text=True).strip()

        git("checkout", "-q", "--detach", YAML)
        source = work / "consumer.tar"
        archive_git(ROOT, CONSUMER, source)
        changes = []
        for name, role in [("comment", "control"), ("removed-unmarshal", "incident")]:
            file = producer / "yaml.go"
            text = file.read_text()
            if role == "control":
                file.write_text(text + "\n// Compatibility replay.\n")
            else:
                if "func Unmarshal(" not in text:
                    raise ValueError("The YAML producer no longer defines Unmarshal")
                file.write_text(text.replace("func Unmarshal(", "func replayUnmarshal("))
            git("-c", "user.name=Replay", "-c", "user.email=replay@localhost", "commit", "-qam", name)
            changes.append(dict(pr=name, role=role, base=YAML, candidate=git("rev-parse", "HEAD")))
        verify(work, producer, [("commitkin", source)], changes, "golang:1.27.4-bookworm",
               package=dict(ecosystem="go", package="go.yaml.in/yaml/v3", manifest="go.mod"),
               suite=dict(lockfile="runner/go.mod", command=["go", "test", "-run", "^TestWorkflowSettings$", "."]),
               regression_consumer="commitkin")
        report = json.loads((work / "go-removed-unmarshal/ci-reports.json").read_text())["commitkin"]
        if not all("Downstream build failed" in a["failure"] and "undefined: yaml.Unmarshal" in a["failure"]
                   for a in report["candidate"]):
            raise ValueError("The downstream build failed for a different reason")
        if report["base"][0]["selected_version"] != "v3.0.4":
            raise ValueError("Go selected an unexpected YAML version")


if __name__ == "__main__":
    main()
