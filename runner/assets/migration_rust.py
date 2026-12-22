"""Verify one crates.io upgrade against a standalone package's integration tests."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

from cargo_suite import REGISTRY, SetupError, cargo, digest, metadata, run_tests, standalone, toml

STORE = Path("/opt/commitkin")
VENDOR = STORE / "vendor"


def install(name):
    # Cargo sees only reviewed dependency inputs and an empty package target here.
    standalone()
    config = cargo("vendor", "--locked", "--versioned-dirs", str(VENDOR))
    (STORE / "config.toml").write_bytes(config)
    packages = toml(Path("Cargo.lock"))["package"]
    fingerprint = hashlib.sha256()
    for package in sorted(packages, key=lambda p: (p["name"], p["version"])):
        if "source" not in package:
            continue
        directory = VENDOR / f"{package['name']}-{package['version']}"
        checks = json.loads((directory / ".cargo-checksum.json").read_bytes())
        if package["source"] != REGISTRY or checks["package"] != package["checksum"]:
            raise SetupError("Vendored crate differs from Cargo.lock")
        for path, expected in sorted(checks["files"].items()):
            file = directory / path
            if not file.resolve().is_relative_to(directory) or digest(file) != expected:
                raise SetupError("Vendored file differs from the registry source")
            fingerprint.update(json.dumps([directory.name, path, expected]).encode())
    target, = [p for p in packages if p["name"] == name]
    entry = f"{name}-{target['version']}"
    (STORE / "target").write_text(entry)
    return dict(version=target["version"], integrity=target["checksum"], files=fingerprint.hexdigest(),
                entry=str(VENDOR / entry),
                rust=subprocess.check_output(["rustc", "--version"], text=True).split()[1],
                cargo=cargo("--version").decode().split()[1])


def verify(mode, paths):
    os.environ.update(CARGO_HOME=str(STORE), CARGO_NET_OFFLINE="true")
    target = VENDOR / (STORE / "target").read_text()
    host = next(line.split()[1] for line in subprocess.check_output(["rustc", "-vV"], text=True).splitlines()
                if line.startswith("host:"))
    graph = metadata("--frozen", "--filter-platform", host)
    if not any(Path(p["manifest_path"]).parent == target and p["source"] == REGISTRY for p in graph["packages"]):
        raise SetupError("Cargo did not select the verified crate")
    root = next(p for p in graph["packages"] if p["id"] == graph["resolve"]["root"])
    tests = []
    for path in paths:
        file = Path(path)
        if not any(t["kind"] == ["test"] and t["name"] == file.stem and
                   Path(t["src_path"]) == file.absolute() for t in root["targets"]):
            raise SetupError(f"Missing integration test target {path}")
        tests.extend(["--test", file.stem])
    report = run_tests(host, [], tests, [], migration_target=target)
    if mode == "probe":
        if report["failures"] or report["skipped"]:
            raise SetupError("The protected Cargo probe did not fully pass")
        return json.loads(Path("/tmp/observations.json").read_bytes())
    return report


if __name__ == "__main__":
    mode, *args = sys.argv[1:]
    print(json.dumps(install(*args) if mode == "install" else verify(mode, args)))
