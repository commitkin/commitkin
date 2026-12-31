import json
import os
from pathlib import Path
import shutil
import subprocess

from run import CHANGE, CONFIG, DEPS, NAME, SOURCE, TESTS, digest, fingerprint, require, run, tree, unpack

MODFILE = Path("/tmp/application.mod")


def configure(stage):
    os.environ.update(GOPATH="/tmp/go", GOMODCACHE=str(DEPS / "modules"), GOCACHE="/tmp/build-cache", GOWORK="off",
                      GOTOOLCHAIN="local", GOENV="off", GOFLAGS="-p=2", GOMAXPROCS="2",
                      GOPROXY="https://proxy.golang.org" if stage == "prepare" else "off")
    return run("go", "env", "GOVERSION").removeprefix("go")


def build():
    require(json.loads(run("go", "mod", "edit", "-json"))["Module"]["Path"] == NAME, "Wrong module")
    return Path("/inputs/producer.tar")


def graph():
    text = run("go", "list", "-mod=readonly", "-modfile=" + str(MODFILE), "-m", "-json", "all")
    decoder = json.JSONDecoder()
    modules = {}
    while text:
        item, size = decoder.raw_decode(text)
        text = text[size:].lstrip()
        if not item.get("Main"):
            modules[item["Path"]] = item
    return modules


def copy_manifest():
    require(not Path("vendor").exists() and not Path("go.work").exists(), "Use one unvendored module")
    shutil.copyfile("go.mod", MODFILE)
    shutil.copyfile("go.sum", MODFILE.with_suffix(".sum"))


def prepare():
    copy_manifest()
    module = json.loads(run("go", "mod", "edit", "-json"))
    require(not module.get("Replace"), "Existing module replacements are unsupported")
    require(not module["Module"]["Path"].startswith(NAME + "/"), "Ambiguous consumer module prefix")
    # Older Go versions omit checksums for unused transitive packages.
    # Any supplemental checksums go only into the disposable modfile pair.
    flag = "-modfile=" + str(MODFILE)
    run("go", "mod", "download", flag, *CONFIG["setup"][0][3:])
    run("go", "mod", "verify", flag)
    selected = graph()[NAME]
    artifact = json.loads(run("go", "mod", "download", "-json", flag, NAME + "@" + selected["Version"]))
    require(artifact["Sum"] and artifact["GoModSum"], "Missing module checksums")
    pin = NAME + " " + selected["Version"] + " " + artifact["Sum"]
    require(pin in Path("go.sum").read_text().splitlines(), "Expected a checksummed Go dependency")
    require(MODFILE.read_bytes() == Path("go.mod").read_bytes(), "Incomplete go.mod")
    shutil.copyfile(MODFILE.with_suffix(".sum"), DEPS / "prepared.sum")
    return selected["Version"], digest(Path(artifact["Zip"]))


def test(selected):
    copy_manifest()
    shutil.copyfile(DEPS / "prepared.sum", MODFILE.with_suffix(".sum"))
    original = graph()
    if CHANGE.exists():
        unpack(CHANGE)
        run("go", "mod", "edit", "-replace=" + NAME + "=" + str(SOURCE), MODFILE)
    modules = graph()
    target = modules.pop(NAME)
    root = Path(target["Dir"])
    require(target["Version"] == selected and root == (SOURCE if CHANGE.exists() else Path(original[NAME]["Dir"])),
            "Go selected the wrong replacement or version")
    deps = []
    for name, module in sorted(modules.items()):
        require(not name.startswith(NAME + "/"), "Nested target modules are unsupported")
        require(name in original and original[name]["Version"] == module["Version"] and "Replace" not in module,
                "Unrelated Go module changed")
        deps.append((name, module["Version"], module.get("Sum"), module.get("GoModSum")))
    require(len(modules) == len(original) - 1, "Module graph changed")
    installed = tree(root)
    args = [a for a in TESTS[2:] if a != "-count=1"]
    flags = ["-mod=readonly", "-modfile=" + str(MODFILE)]
    profile = Path("/tmp/coverage")
    result = subprocess.run(["go", "test", *flags, "-count=1", "-json", "-coverpkg=" + NAME + "/...",
                             "-coverprofile=" + str(profile), *args], stdout=subprocess.PIPE, text=True)
    passed, skipped, failed, failures, output = [], [], [], [], {}
    package_errors = set()
    for line in result.stdout.splitlines():
        event = json.loads(line)
        action, package = event["Action"], event.get("Package")
        if not event.get("Test"):
            if action in ("fail", "build-fail"):
                package_errors.add(package)
            continue
        key = package + "." + event["Test"]
        if action == "output":
            msg = event["Output"].strip()
            if not msg.startswith(("===", "---")):
                output.setdefault(key, []).append(msg)
        elif action == "pass":
            passed.append(key)
        elif action == "skip":
            skipped.append(key)
        elif action == "fail":
            failed.append(key)
            failures.append(key + " " + " ".join(output.get(key, [])))
    require(result.returncode == int(bool(failed)) and
            all(pkg and any(key.startswith(pkg + ".") for key in failed) for pkg in package_errors),
            "Incomplete Go test or build failure")
    # A module in the graph is insufficient. The coverage profile must show executed statements.
    loaded = set()
    for line in profile.read_text().splitlines()[1:]:
        file = line.split(":")[0]
        if file.startswith(NAME + "/") and int(line.split()[-1]) > 0:
            source = root / file.removeprefix(NAME + "/")
            if source.is_file() and source.resolve().is_relative_to(root):
                loaded.add(str(source))
    run("go", "mod", "verify", flags[1])
    require(tree(root) == installed, "Selected Go files changed")
    return dict(version=selected, installed=installed, dependencies=fingerprint(deps), loaded=sorted(loaded)[:3],
                passed=passed, skipped=skipped, failed=failed, failures=failures)
