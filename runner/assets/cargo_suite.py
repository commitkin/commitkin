"""Package and test one standalone Cargo library inside Commitkin's containers."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import tomllib

REGISTRY = "registry+https://github.com/rust-lang/crates.io-index"
ARCHIVE = Path("/inputs/change.crate")
TARGET = Path("/tmp/commitkin-crate")
RECORDS = Path("/tmp/commitkin-rust-events")


class SetupError(Exception):
    """A setup or evidence problem reported to the app owner as COMMITKIN_CARGO_ERROR."""


def toml(path):
    with path.open("rb") as stream:
        return tomllib.load(stream)


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def cargo(*args):
    return subprocess.check_output(["cargo", *args])


def metadata(*args):
    return json.loads(cargo("metadata", "--format-version=1", *args))


def standalone():
    manifest = toml(Path("Cargo.toml"))
    graph = metadata("--no-deps")
    if ("package" not in manifest or "workspace" in manifest["package"]
            or Path(graph["workspace_root"]) != Path.cwd() or len(graph["workspace_members"]) != 1):
        raise SetupError("Select a standalone Cargo package outside a shared workspace")
    return manifest


def hook(variable):
    if script := os.environ.get(variable):
        subprocess.run(["sh", "-ec", script], stdout=sys.stderr, check=True)


def build(name, output="/output/change.crate"):
    hook("COMMITKIN_BUILD_SETUP")
    pkg = standalone()["package"]
    if pkg["name"] != name:
        raise SetupError("Registered crate name differs from the package manifest")
    # Consumers resolve this library with their own lockfile. Creating an unused
    # publisher lockfile would require unrelated, potentially uncached dev crates.
    cargo("package", "--offline", "--no-verify", "--allow-dirty", "--exclude-lockfile")
    artifact = Path(os.environ["CARGO_TARGET_DIR"]) / "package" / f"{name}-{pkg['version']}.crate"
    shutil.copyfile(artifact, output)


def selection(args):
    if args[:2] != ["cargo", "test"]:
        raise SetupError("Use cargo test")
    tests, features, harness = [], [], []
    args = iter(args[2:])
    positional = False
    for arg in args:
        if arg == "--":
            harness = list(args)
            if any(a not in {"--exact", "--ignored", "--include-ignored"} for a in harness):
                raise SetupError("Unsupported libtest option")
            break
        flag, sep, val = arg.partition("=")
        if flag in {"--features", "-F", "--test"}:
            value = val if sep else next(args, "")
            if not value or value.startswith("-"):
                raise SetupError("Missing Cargo flag value")
            tests.extend([flag, value])
            if flag != "--test":
                features.extend([flag, value])
        elif arg in {"--all-features", "--no-default-features"}:
            features.append(arg)
            tests.append(arg)
        elif arg in {"--lib", "--tests"}:
            tests.append(arg)
        elif not arg.startswith("-") and not positional:
            positional = True
            tests.append(arg)
        else:
            raise SetupError(f"Unsupported cargo test option: {arg}")
    return tests, features, harness


def unpack(name):
    TARGET.mkdir()
    with tarfile.open(ARCHIVE) as archive:
        roots = set()
        hashes = {}
        for member in archive:
            path = Path(member.name)
            if path.is_absolute() or ".." in path.parts or not path.parts:
                raise SetupError("Invalid path in crate")
            roots.add(path.parts[0])
            relative = Path(*path.parts[1:])
            if member.isdir():
                continue
            if not member.isfile() or relative in hashes:
                raise SetupError("Invalid entry in crate")
            destination = TARGET / relative
            destination.parent.mkdir(parents=True, exist_ok=True)
            with archive.extractfile(member) as source, destination.open("xb") as output:
                checksum = hashlib.sha256()
                while chunk := source.read(65536):
                    checksum.update(chunk)
                    output.write(chunk)
            hashes[relative] = checksum.hexdigest()
    pkg = toml(TARGET / "Cargo.toml")["package"]
    if pkg["name"] != name or roots != {f"{name}-{pkg['version']}"}:
        raise SetupError("Packaged crate identity differs from registration")
    return hashes


def graph_evidence(graph, name, root):
    packages = {p["id"]: p for p in graph["packages"]}
    matches = [p for p in packages.values() if p["name"] == name]
    if len(matches) != 1 or Path(matches[0]["manifest_path"]).parent != TARGET:
        raise SetupError("Cargo did not select the packaged crate")
    target = matches[0]["id"]
    lock = {(p["name"], p["version"], p.get("source")): p for p in toml(Path("Cargo.lock"))["package"]}

    def identity(id):
        return "<target>" if id == target else id

    entries = []
    for node in graph["resolve"]["nodes"]:
        pkg = packages[node["id"]]
        key = pkg["name"], pkg["version"], pkg["source"]
        checksum = lock[key].get("checksum")
        if pkg["source"] == REGISTRY and not checksum:
            raise SetupError("Missing Cargo registry checksum")
        if node["id"] not in {root, target}:
            # Hash each dependency's files, including generated ones, because consumer setup may have
            # changed them. Cargo doesn't check extracted registry or Git sources again.
            base = Path(pkg["manifest_path"]).parent
            files = sorted((str(f.relative_to(base)), digest(f)) for f in base.rglob("*")
                           if f.is_file() and ".git" not in f.relative_to(base).parts)
            checksum = files if pkg["source"] is None else [checksum, files]
        edges = sorted((dep["name"], identity(dep["pkg"]), json.dumps(dep["dep_kinds"], sort_keys=True))
                       for dep in node["deps"])
        entries.append([identity(node["id"]), checksum, sorted(node["features"]), edges])
    encoded = json.dumps(sorted(entries), sort_keys=True).encode()
    return hashlib.sha256(encoded).hexdigest(), matches[0]["version"]


def prepare_test(name, features):
    manifest = standalone()
    rows = [p for p in toml(Path("Cargo.lock"))["package"] if p["name"] == name]
    if len(rows) != 1 or rows[0].get("source") != REGISTRY or not rows[0].get("checksum"):
        raise SetupError("A single checksummed crates.io dependency is required")
    tables = [patch for registry, patch in manifest.get("patch", {}).items()
              if registry in {"crates-io", REGISTRY.removeprefix("registry+"), "sparse+https://index.crates.io/"}]
    tables.append(manifest.get("replace", {}))
    if any(k.split(":")[0] == name or (isinstance(v, dict) and v.get("package") == name)
           for table in tables for k, v in table.items()):
        raise SetupError("The app already overrides the target crate")
    host = re.search(r"^host: (.+)$", subprocess.check_output(["rustc", "-vV"], text=True), re.M)[1]
    options = ["--filter-platform", host, *features]
    original = metadata("--frozen", *options)
    selected = [p for p in original["packages"] if p["name"] == name]
    if len(selected) != 1 or selected[0]["source"] != REGISTRY:
        raise SetupError("The selected features do not resolve the registry target")
    files = unpack(name)
    config = Path("/tmp/commitkin-patch.toml")
    config.write_text(f'[patch.crates-io]\n{json.dumps(name)} = {{ path = "{TARGET}" }}\n')
    # Permit a disposable lockfile update only while selecting the local patch.
    patch = ["--config", str(config)]
    version = toml(TARGET / "Cargo.toml")["package"]["version"]
    try:
        if rows[0]["version"] != version:
            cargo("update", "--offline", *patch, "-p", f"{name}@{rows[0]['version']}", "--precise", version)
        metadata("--offline", *patch, *options)
    except subprocess.CalledProcessError as error:
        raise SetupError("Cargo could not resolve this crate version against the app requirements and offline cache") from error
    hook("COMMITKIN_SETUP")
    graph = metadata("--frozen", *patch, *options)
    dependencies, version = graph_evidence(graph, name, graph["resolve"]["root"])
    installed = {p.relative_to(TARGET): digest(p) for p in TARGET.rglob("*") if p.is_file()}
    if installed != files:
        raise SetupError("Installed source differs from the packaged crate")
    sha = digest(ARCHIVE)
    return patch, host, dict(artifact=sha, installed=sha, dependencies=dependencies, selected_version=version)


def event(data):
    with tempfile.NamedTemporaryFile(dir=RECORDS, mode="w", delete=False) as file:
        json.dump(data, file)


def rustc(args):
    if "--crate-name" not in args or "--out-dir" not in args:
        os.execvp(args[0], args)
    # Capture the actual externs passed to rustc. Cargo metadata alone includes
    # dependencies of targets that may never be built by this test command.
    name = args[args.index("--crate-name") + 1]
    suffix = next((a.split("=", 1)[1] for a in args if a.startswith("extra-filename=")), "")
    out = Path(args[args.index("--out-dir") + 1])
    externs = [args[i+1].split("=", 1)[1] for i, a in enumerate(args[:-1]) if a == "--extern" and "=" in args[i+1]]
    result = subprocess.run(args, stderr=subprocess.PIPE)
    sys.stderr.buffer.write(result.stderr)
    errors = []
    manifest = Path(os.environ["CARGO_MANIFEST_DIR"])
    if result.returncode:
        for line in result.stderr.splitlines():
            if not line.startswith(b"{"):
                continue
            message = json.loads(line)
            code = (message.get("code") or {}).get("code")
            for span in message.get("spans", []):
                source = Path(span["file_name"])
                if (message.get("level") == "error" and code and span["is_primary"] and source.is_file()
                        and source.resolve().is_relative_to(manifest) and not source.resolve().is_relative_to(TARGET)):
                    errors.append(f"{source}:{span['line_start']}:{span['column_start']}: {code} {message['message']}")
    event(dict(kind="compile", key=str(out / (name + suffix)), externs=externs, manifest=str(manifest),
               name=name, test="--test" in args, status=result.returncode, errors=errors))
    return result.returncode


def run_binary(args):
    result = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
    event(dict(kind="test", binary=args[0], status=result.returncode, output=result.stdout))
    return result.returncode


def build_evidence(output):
    scripts, outputs = {}, set()
    for line in output.splitlines():
        if not line.startswith(b"{"):
            continue
        message = json.loads(line)
        reason = message.get("reason")
        if reason == "compiler-artifact" and "custom-build" in message["target"]["kind"]:
            scripts[message["package_id"]] = str(Path(message["manifest_path"]).parent)
        elif reason == "build-script-executed":
            manifest = scripts.get(message["package_id"])
            if manifest and message.get("out_dir"):
                outputs.add((manifest, Path(message["out_dir"])))
        elif reason == "build-finished" and isinstance(message.get("success"), bool):
            return message["success"], outputs
    raise SetupError("Missing Cargo build result")


def evaluate(code, output, *, migration_target=None, observe=None):
    built, script_outputs = build_evidence(output)
    records = [json.loads(p.read_text()) for p in RECORDS.iterdir()]
    compiles = {}
    for e in records:
        if e["kind"] != "compile":
            continue
        # A completed build script can run rustc for feature detection. Its
        # scratch outputs are neither Cargo targets nor proof of linkage.
        if (e["manifest"], Path(e["key"]).parent) in script_outputs:
            if e["test"] or e["status"] not in (0, 1):
                raise SetupError("Unexpected compiler invocation in build script output")
            continue
        if e["key"] in compiles:
            raise SetupError("Ambiguous compiler evidence")
        compiles[e["key"]] = e
    eligible = {key for key, e in compiles.items() if e["manifest"] == str(migration_target or TARGET)}
    def extern_key(path):
        file = Path(path)
        return str(file.parent / file.stem.removeprefix("lib"))
    while True:
        linked = {key for key, e in compiles.items() if any(extern_key(p) in eligible for p in e["externs"])}
        if linked <= eligible:
            break
        eligible.update(linked)
    root = str(Path.cwd())
    failures, passes = [], 0
    passed_ids, skipped = [], 0
    for key, e in compiles.items():
        if e["status"]:
            if built or key not in eligible or not e["errors"] or e["name"] == "build_script_build":
                raise SetupError("Unconfirmed compiler or toolchain failure")
            # A dev dependency can also use the changed crate. Report only an
            # independently observed error in the downstream application's own source.
            if e["manifest"] != root:
                continue
            failures.extend(f"Downstream build failed · {e['name']} · {msg}" for msg in e["errors"])
    for e in (r for r in records if r["kind"] == "test"):
        key = e["binary"]
        unit = compiles.get(key)
        if not built or not unit or not unit["test"] or unit["manifest"] != root:
            raise SetupError("Unsupported test harness")
        output = e["output"]
        summary = re.findall(r"^test result: (ok|FAILED)\. (\d+) passed; (\d+) failed; (\d+) ignored;", output, re.M)
        if len(summary) != 1:
            raise SetupError("Missing standard Rust test summary")
        outcome, passed, failed, ignored = summary[0]
        passed, failed = int(passed), int(failed)
        if (outcome == "FAILED") != bool(failed) or e["status"] != (101 if failed else 0):
            raise SetupError("Inconsistent Rust test result")
        # libtest marks #[should_panic] tests as "test name - should panic ... ok".
        names = re.findall(r"^test (\S+)(?: - should panic)? \.\.\. (ok|FAILED)$", output, re.M)
        if passed != sum(s == "ok" for _, s in names) or failed != sum(s == "FAILED" for _, s in names):
            raise SetupError("Incomplete named test evidence")
        if observe:
            observe(unit, key, key in eligible, names, output, int(ignored))
        if migration_target:
            passed_ids.extend(f"{unit['name']}::{name}" for name, status in names if status == "ok")
            skipped += int(ignored)
        if not failed:
            if key in eligible:
                passes += passed
            continue
        if key not in eligible:
            raise SetupError("Failure outside confirmed Rust coverage")
        for test, status in names:
            if status == "FAILED":
                block = re.search(r"^---- " + re.escape(test) + r" stdout ----\n(.*?)(?=^---- |^failures:|\Z)", output, re.M | re.S)
                if not block:
                    raise SetupError("Missing named test failure")
                cause = re.sub(r"(thread '[^']+') \(\d+\)", r"\1", block[1].strip())
                failures.append(f"{unit['name']}::{test} · {cause}")
    if bool(code) != bool(failures):
        raise SetupError("Cargo did not produce a conclusive result")
    if not observe and not failures and not passes:
        raise SetupError("No named unit or integration test ran in a downstream target linked to the packaged crate")
    if migration_target:
        return dict(passed=sorted(passed_ids), failures=failures, skipped=skipped)
    return dict(passed=passes, failures=failures)


def run_tests(host, patch, tests, harness, *, migration_target=None, observe=None):
    RECORDS.mkdir()
    suite = Path(__file__).resolve()
    for operation, variable in [("rustc", "RUSTC_WRAPPER"), ("binary", "CARGO_TARGET_" + host.upper().replace("-", "_") + "_RUNNER")]:
        wrapper = Path(tempfile.gettempdir()) / ("commitkin-" + operation)
        wrapper.write_text(f'#!/bin/sh\nexec python3 "{suite}" {operation} "$@"\n')
        wrapper.chmod(0o755)
        os.environ[variable] = str(wrapper)
    # Setup hooks may have built uninstrumented artifacts.
    os.environ["CARGO_TARGET_DIR"] = tempfile.mkdtemp(prefix="commitkin-rust-tests-")
    result = subprocess.run(["cargo", "test", "--frozen", "--message-format=json-render-diagnostics", *patch, *tests,
                             "--", *harness, "--format", "pretty", "--color", "never"],
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if result.returncode not in (0, 101):
        raise SetupError(f"Cargo exited with status {result.returncode}")
    if result.returncode:
        for line in result.stderr.decode(errors="replace").splitlines()[-30:]:
            print("cargo |", line, file=sys.stderr)
    return evaluate(result.returncode, result.stdout, migration_target=migration_target, observe=observe)


def main():
    mode, file, *names = sys.argv[1:]
    root = Path("/work")
    root.mkdir(exist_ok=True)
    subprocess.run(["tar", "xf", "/inputs/source.tar", "--strip-components=1", "-C", root], check=True)
    directory = (root / Path(file).parent).resolve()
    if not directory.is_relative_to(root.resolve()):
        raise SetupError("Cargo directory lies outside the repository")
    os.chdir(directory)
    os.environ.update(CARGO_HOME="/opt/commitkin/cargo", RUSTUP_AUTO_INSTALL="0", CARGO_TARGET_DIR="/tmp/commitkin-cargo-build")
    if mode == "prepare":
        standalone()
        cargo("fetch", "--locked")
        return 0
    os.environ["CARGO_NET_OFFLINE"] = "true"
    if mode == "build":
        build(names[0])
        return 0
    tests, features, harness = selection(json.loads(os.environ["COMMITKIN_COMMAND"]))
    patch, host, record = prepare_test(names[0], features)
    print("COMMITKIN_PACKAGE", json.dumps(record), flush=True)
    print("COMMITKIN_TEST_START", flush=True)
    report = run_tests(host, patch, tests, harness)
    print("COMMITKIN_RESULTS", json.dumps(report), flush=True)
    return 1 if report["failures"] else 0


if __name__ == "__main__":
    if sys.argv[1] == "rustc":
        sys.exit(rustc(sys.argv[2:]))
    if sys.argv[1] == "binary":
        sys.exit(run_binary(sys.argv[2:]))
    try:
        sys.exit(main())
    except SetupError as error:
        print("COMMITKIN_CARGO_ERROR", json.dumps(str(error)), file=sys.stderr)
        sys.exit(2)
