"""One stage per disposable container. Only dependency preparation has a network."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile

sys.path.insert(0, "/adapter")
ROOT = Path("/tmp/consumer")
DEPS = Path("/tmp/deps")
SOURCE = Path("/tmp/producer")
CHANGE = Path("/inputs/change.tar")
CONFIG = json.loads(os.environ["COMMITKIN_INPUT"])
NAME = CONFIG["package"]
TESTS = CONFIG["tests"]


def require(condition, message):
    if not condition:
        raise ValueError(message)


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def digest(file):
    with file.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def fingerprint(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def tree(root, skip=()):
    return fingerprint([(str(f.relative_to(root)), os.readlink(f) if f.is_symlink() else digest(f))
                        for f in sorted(root.rglob("*")) if (f.is_symlink() or f.is_file())
                        and not any(f.is_relative_to(excluded) for excluded in skip)])


def unpack(archive):
    # GNU tar in the full bookworm images. No generated archive is opened on the host.
    run("tar", "-xf", archive, "--no-same-owner", "-C", "/tmp")


def preserve():
    with tarfile.open("/inputs/consumer.tar") as archive:
        for entry in archive:
            path = Path("/tmp") / entry.name
            if entry.issym():
                require(path.is_symlink() and os.readlink(path) == entry.linkname, "Changed link")
            else:
                require(path.resolve() == path and path.is_file() and
                        digest(path) == hashlib.file_digest(archive.extractfile(entry), "sha256").hexdigest(),
                        "Changed consumer file: " + entry.name)


def archive(output, root):
    with tarfile.open(fileobj=output, mode="w|") as tar:
        tar.add(root, arcname=root.name)


def main(stage, output):
    import modules
    import packages
    import gems
    import crates
    adapter = dict(npm=packages, go=modules, rust=crates, ruby=gems)[CONFIG["ecosystem"]]
    runtime = adapter.configure(stage)
    require((runtime + ".").startswith(CONFIG["runtime"] + "."), "Image runtime mismatch: " + runtime)
    if stage in ("backends", "build"):
        unpack("/inputs/producer.tar")
        os.chdir(SOURCE)
        if stage == "backends":
            DEPS.mkdir()
            adapter.prepare_build()
            archive(output, DEPS)
        else:
            if Path("/inputs/backends.tar").exists():
                unpack("/inputs/backends.tar")
            with adapter.build().open("rb") as file:
                shutil.copyfileobj(file, output)
        return
    unpack("/inputs/consumer.tar")
    work = ROOT / CONFIG["workdir"]
    require(work.resolve() == work, "Expected a regular consumer directory")
    os.chdir(work)
    if stage == "prepare":
        DEPS.mkdir()
        version, release = adapter.prepare()
        require(version and (not CONFIG["release"] or version == CONFIG["release"]),
                f"Wrong upstream release: installed {version}, expected {CONFIG['release']}")
        preserve()
        (DEPS / "selected.json").write_text(json.dumps([version, release]))
        archive(output, DEPS)
        return
    unpack("/inputs/prepared.tar")
    version, release = json.loads((DEPS / "selected.json").read_text())
    artifact = digest(CHANGE) if CHANGE.exists() else release
    record = adapter.test(version)
    preserve()
    passed, skipped, failed = (record.pop(key) for key in ("passed", "skipped", "failed"))
    failures = record.get("failures", [])
    require(len(failures) == len(failed), "Missing named failure evidence")
    # A Node parent that only propagated a child failure still ran.
    completed = passed + failed + record.pop("propagated", [])
    errors = record.pop("errors", 0)
    record.update(runtime=runtime, selected_version=version, release_sha256=release,
                  artifact=artifact, passed=len(passed), skipped=len(skipped), failed=len(failed),
                  errors=errors, code=2 if errors else int(bool(failed)),
                  tests_sha256=fingerprint([sorted(completed), sorted(skipped)]))
    output.write(json.dumps(record).encode())


if __name__ == "__main__":
    sys.modules["run"] = sys.modules[__name__]
    with os.fdopen(os.dup(1), "wb") as output:
        os.dup2(2, 1)
        main(sys.argv[1], output)
