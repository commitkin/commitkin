import os
from pathlib import Path
import re
import shutil
import sys

from run import CHANGE, DEPS, NAME, ROOT, TESTS, digest, require, run, tree

sys.path.insert(0, "/")
BUILD_APP = Path("/tmp/build-app")


def configure(stage):
    os.environ.update(CARGO_HOME=str(DEPS / "cargo"), RUSTUP_AUTO_INSTALL="0",
                      CARGO_TARGET_DIR="/tmp/target", CARGO_BUILD_JOBS="2",
                      CARGO_NET_OFFLINE="false" if stage == "prepare" else "true")
    return run("rustc", "-V").split()[1]


def build():
    import cargo_suite as cargo
    output = Path("/tmp/change.crate")
    cargo.build(NAME, output)
    return output


def selection():
    import cargo_suite as cargo
    host = re.search(r"^host: (.+)$", run("rustc", "-vV"), re.M)[1]
    tests, features, harness = cargo.selection([a for a in TESTS if a != "--locked"])
    graph = cargo.metadata("--frozen", "--filter-platform", host, *features)
    matches = [pkg for pkg in graph["packages"] if pkg["name"] == NAME]
    require(len(matches) == 1, "Expected one locked version of " + NAME)
    target = matches[0]
    require(target["source"] == cargo.REGISTRY, "Expected one registry crate")
    return host, tests, features, harness, graph, target


def prepare():
    import cargo_suite as cargo
    cargo.standalone()
    cargo.cargo("fetch", "--locked")
    *_, target = selection()
    locks = [p for p in cargo.toml(Path("Cargo.lock"))["package"] if p["name"] == NAME]
    require(len(locks) == 1, "Expected one Cargo.lock entry for " + NAME)
    lock = locks[0]
    version = target["version"]
    archive, = (DEPS / "cargo/registry/cache").glob(f"*/{NAME}-{version}.crate")
    require(lock["checksum"] == digest(archive), "Unexpected registry archive")
    return version, lock["checksum"]


def test(selected):
    import cargo_suite as cargo
    # Cargo may rewrite its lock when selecting the patch. Keep the original snapshot separate.
    copy = BUILD_APP
    shutil.copytree(ROOT, copy, symlinks=True)
    os.chdir(copy / Path.cwd().relative_to(ROOT))
    host, tests, features, harness, graph, target = selection()
    require(target["version"] == selected, "Wrong locked version")
    patch = []
    root = Path(target["manifest_path"]).parent
    if CHANGE.exists():
        cargo.ARCHIVE = CHANGE
        patch, host, record = cargo.prepare_test(NAME, features)
        root = cargo.TARGET
        version, dependencies = record["selected_version"], record["dependencies"]
    else:
        cargo.TARGET = root
        dependencies, version = cargo.graph_evidence(graph, NAME, graph["resolve"]["root"])
    locked = [(pkg["name"], pkg["version"], pkg["source"]) for pkg in graph["packages"] if pkg["name"] != NAME]
    active = cargo.metadata("--frozen", *patch, "--filter-platform", host, *features)
    require(sorted(locked) == sorted((p["name"], p["version"], p["source"]) for p in active["packages"]
                                    if p["name"] != NAME), "Unrelated Cargo dependencies changed")
    installed = tree(root)
    source = tree(copy)
    passed, failed, skipped, loaded = [], [], [], set()
    libs = [t["name"] for t in target["targets"] if "lib" in t["kind"] or "rlib" in t["kind"]]
    require(len(libs) == 1, "Expected a Rust library crate (proc-macro crates are unsupported)")
    lib = libs[0].replace("-", "_")
    symbol = re.compile(r"(?<![:\w])" + re.escape(lib) + "::")

    def links_target(binary):
        # An integration test may have the same crate name. Require a definition
        # whose debug location belongs to the selected dependency's source tree.
        for line in run("nm", "-C", "--defined-only", "--line-numbers", binary).splitlines():
            name, _, location = line.partition("\t")
            if location and symbol.search(name):
                source = Path(location.rsplit(":", 1)[0])
                if source.resolve().is_relative_to(root) and source.is_file():
                    return True
        return False

    def observe(unit, binary, eligible, names, output, ignored):
        prefix = unit["name"] + "::"
        skips = re.findall(r"^test (\S+) \.\.\. ignored\b", output, re.M)
        require(len(skips) == ignored, "Incomplete skip evidence")
        skipped.extend(prefix + name for name in skips)
        # Cargo may supply --extern even when the binary never links the crate.
        linked = eligible and names and links_target(binary)
        if linked:
            loaded.add(str(root) + " -> " + unit["name"])
        for name, status in names:
            if status == "FAILED":
                require(linked, "Failure in an unrelated target")
                failed.append(prefix + name)
            else:
                passed.append(prefix + name)

    report = cargo.run_tests(host, patch, tests, harness, migration_target=root, observe=observe)
    if report["failures"] and not failed:
        raise ValueError("Downstream compilation failed: " + "; ".join(report["failures"]))
    require(installed == tree(root) and source == tree(copy), "Cargo sources changed during testing")
    require(cargo.graph_evidence(active, NAME, active["resolve"]["root"])[0] == dependencies,
            "Cargo dependencies changed during testing")
    return dict(version=version, installed=installed, dependencies=dependencies, loaded=sorted(loaded),
                passed=passed, failed=failed, skipped=skipped, failures=report["failures"])
