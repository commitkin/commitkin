import base64
import json
import os
from pathlib import Path
import re
import shutil
import subprocess

from run import CHANGE, DEPS, NAME, TESTS, digest, require, run, tree

MODULES = Path("node_modules")
TARGET = MODULES / NAME


def configure(stage):
    os.environ.update(npm_config_cache=str(DEPS / "cache"), npm_config_audit="false",
                      npm_config_fund="false", npm_config_update_notifier="false")
    if stage not in ("prepare", "backends"):
        os.environ["npm_config_offline"] = "true"
    return run("node", "-p", "process.versions.node")


def read(path):
    return json.loads(path.read_text())


def install():
    lock = read(Path("package-lock.json"))
    require(lock["lockfileVersion"] in (2, 3) and not read(Path("package.json")).get("workspaces"),
            "Expected standalone npm lockfile v2 or v3")
    for location, dep in lock["packages"].items():
        if location:
            require(dep.get("integrity") and dep.get("resolved", "").startswith("https://registry.npmjs.org/"),
                    "Expected checksummed npm registry dependencies")
    run("npm", "ci", "--include=dev", "--ignore-scripts")
    return lock["packages"]


def prepare_build():
    install()
    shutil.move(MODULES, DEPS / MODULES)
    shutil.rmtree(DEPS / "cache", ignore_errors=True)


def has_typescript_source():
    skip_dirs = {"node_modules", "test", "tests", "__tests__"}
    for file in Path(".").rglob("*"):
        if not file.is_file() or any(part in skip_dirs for part in file.parts):
            continue
        if file.name.endswith((".d.ts", ".d.mts", ".d.cts")) or file.suffix not in (".ts", ".mts", ".cts", ".tsx"):
            continue
        if file.stem.endswith((".test", ".spec", ".config")):
            continue
        return True
    return False


def tsconfig_out_dir():
    cfg = Path("tsconfig.json")
    if not cfg.is_file():
        return None
    try:
        out = (json.loads(cfg.read_text()).get("compilerOptions") or {}).get("outDir")
    except json.JSONDecodeError:
        return None
    if not isinstance(out, str) or not out.strip():
        return None
    target = Path(out)
    cwd = Path.cwd().resolve()
    resolved = target.resolve()
    if target.is_absolute() or resolved == cwd or not resolved.is_relative_to(cwd):
        return None
    return target


def build():
    pkg = read(Path("package.json"))
    require(pkg["name"] == NAME and not pkg.get("workspaces"), "Wrong npm producer")
    typed = has_typescript_source()
    if (DEPS / MODULES).exists():
        shutil.move(DEPS / MODULES, MODULES)
    scripts = pkg.get("scripts", {})
    before = {}
    if "build" in scripts:
        # A build must regenerate tracked output, never fall back to a stale build tree.
        for out_dir in (Path("dist"), tsconfig_out_dir()):
            if out_dir and out_dir.is_dir():
                shutil.rmtree(out_dir)
        before = {
            f.as_posix(): (f.stat().st_mtime_ns, digest(f))
            for f in Path(".").rglob("*")
            if f.is_file() and "node_modules" not in f.parts and f.suffix in (".js", ".mjs", ".cjs")
        }
        run("npm", "run", "build", "--ignore-scripts")
    else:
        require(not typed and not set(scripts).intersection(("prepare", "prepack")), "Use an explicit npm build script")
    file = json.loads(run("npm", "pack", "--json", "--ignore-scripts", "--pack-destination", "/tmp"))[0]
    require(file["name"] == NAME, "Wrong packed package")
    if typed:
        outputs = [f["path"] for f in file["files"] if Path(f["path"]).suffix in (".js", ".mjs", ".cjs")]
        fresh = [
            name for name in outputs
            if (prev := before.get(Path(name).as_posix())) is None
            or (Path(name).is_file() and (Path(name).stat().st_mtime_ns != prev[0] or digest(Path(name)) != prev[1]))
        ]
        require(outputs and len(fresh) == len(outputs),
                "TypeScript packages must build fresh JavaScript outputs")
    return Path("/tmp") / file["filename"]


def prepare():
    entries = install()
    matches = [loc for loc, pkg in entries.items()
               if loc.split("node_modules/")[-1] == NAME or pkg.get("name") == NAME]
    require(matches == [str(TARGET)], "Expected one top-level copy of the selected npm package")
    selected = entries[str(TARGET)]
    pkg = read(TARGET / "package.json")
    require(pkg["name"] == NAME and pkg["version"] == selected["version"], "Wrong npm dependency")
    algorithm, encoded = selected["integrity"].split("-", 1)
    require(algorithm in ("sha512", "sha256"), "Expected strong npm integrity")
    key = base64.b64decode(encoded, validate=True).hex()
    archive = DEPS / "cache/_cacache/content-v2" / algorithm / key[:2] / key[2:4] / key[4:]
    release = digest(archive)
    shutil.move(MODULES, DEPS / MODULES)
    shutil.rmtree(DEPS / "cache", ignore_errors=True)
    return pkg["version"], release


def test(selected):
    shutil.move(DEPS / MODULES, MODULES)
    original = read(TARGET / "package.json")
    require(original["name"] == NAME and original["version"] == selected, "Stale npm preparation")
    if CHANGE.exists():
        require(not (TARGET / MODULES).exists(), "Nested dependencies of the target are unsupported")
        shutil.rmtree(TARGET)
        TARGET.mkdir()
        run("tar", "xf", CHANGE, "--strip-components=1", "-C", TARGET)
    pkg = read(TARGET / "package.json")
    require(pkg["name"] == NAME and not pkg.get("workspaces") and not (TARGET / MODULES).exists(),
            "Unexpected npm artifact")
    for key in ("dependencies", "optionalDependencies", "peerDependencies", "peerDependenciesMeta"):
        require(pkg.get(key, {}) == original.get(key, {}), "Package dependencies changed")
    run("npm", "ls", "--all", "--offline")
    installed, others = tree(TARGET), tree(MODULES, [TARGET])
    args = TESTS
    if args[0] == "npm":
        script = read(Path("package.json"))["scripts"]["test"]
        require(re.fullmatch(r"node --test(?: [a-zA-Z0-9_./*+-]+)*", script) and ".." not in script
                and all(not a.startswith(("-", "/")) for a in script.split()[2:]),
                "Expected a literal node --test script")
        args = [*args, "--ignore-scripts"]
    options = "--import=/adapter/load.mjs --test-reporter=/adapter/reporter.mjs --test-reporter-destination=/tmp/results.json"
    result = subprocess.run(args, env=dict(os.environ, NODE_OPTIONS=options, COMMITKIN_TARGET=str(TARGET.resolve())))
    report = read(Path("/tmp/results.json"))
    require(result.returncode == int(bool(report["failed"])) and not report["errors"],
            "Incomplete Node test run")
    require(installed == tree(TARGET) and others == tree(MODULES, [TARGET]), "Changed node_modules")
    proof = Path("/tmp/imports")
    imports = [json.loads(line) for line in proof.read_text().splitlines()] if proof.exists() else []
    completed = report["passed"] + report["failed"]
    loaded = sorted({file for test, file in imports if any(key.startswith(test + ":") for key in completed)})
    return dict(**report, installed=installed, version=pkg["version"], dependencies=others, loaded=loaded[:3])
