"""Shared stateless package-manager helpers for npm, pnpm, and Yarn.

This module owns package preparation, producer packing, coordinated family
overrides, resolution verification, and unrelated dependency fingerprinting.
It never schedules jobs or runs comparison loops.
"""

import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

from commands import Unsupported, run_command_list


def require(cond, msg):
    if not cond:
        raise RuntimeError(msg)


def file_sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def file_sha512_sri(path: Path) -> str:
    h = hashlib.sha512()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return "sha512-" + base64.b64encode(h.digest()).decode("ascii")


def fingerprint(obj) -> str:
    return hashlib.sha256(json.dumps(obj, sort_keys=True).encode()).hexdigest()


def tree_digest(root: Path, skip_node_modules: bool = True) -> str:
    entries = []
    for p in sorted(root.rglob("*")):
        rel = p.relative_to(root)
        if skip_node_modules and "node_modules" in rel.parts:
            continue
        if ".git" in rel.parts:
            continue
        if p.is_symlink():
            entries.append([rel.as_posix(), "link", os.readlink(p)])
        elif p.is_file():
            entries.append([rel.as_posix(), "file", file_sha256(p)])
    return fingerprint(entries)


def run_cmd(args, cwd=None, env=None, capture=False):
    merged = os.environ.copy()
    if env:
        merged.update(env)
    if capture:
        res = subprocess.run(args, cwd=cwd, env=merged, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        if res.returncode != 0:
            raise RuntimeError(f"command {' '.join(args)} failed (exit {res.returncode}): {(res.stderr or res.stdout).strip()[-1000:]}")
        return res.stdout.strip()
    res = subprocess.run(args, cwd=cwd, env=merged)
    if res.returncode != 0:
        raise RuntimeError(f"command {' '.join(args)} failed with exit code {res.returncode}")
    return ""


def detect_pm(workdir: Path, explicit: str = "") -> str:
    if explicit and explicit != "auto":
        return explicit
    pkg_path = workdir / "package.json"
    if pkg_path.is_file():
        name = json.loads(pkg_path.read_text()).get("packageManager", "").split("@", 1)[0]
        if name in ("pnpm", "yarn", "npm"):
            return name
    if (workdir / "pnpm-lock.yaml").is_file() or (workdir / "pnpm-workspace.yaml").is_file():
        return "pnpm"
    if (workdir / "yarn.lock").is_file():
        return "yarn"
    return "npm"


def tool_version(cmd) -> str:
    try:
        res = subprocess.run(cmd, text=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        if res.returncode == 0:
            return res.stdout.strip().splitlines()[0]
    except Exception:
        pass
    return ""


def toolchain_info(pm, deps_dir) -> dict:
    info = {
        "node": tool_version(["node", "-p", "process.versions.node"]),
        "node_modules_abi": tool_version(["node", "-p", "process.versions.modules"]),
        "arch": tool_version(["node", "-p", "process.arch"]),
        "platform": tool_version(["node", "-p", "process.platform"]),
        "npm": tool_version(["npm", "--version"]),
        "pnpm": tool_version(["pnpm", "--version"]),
        "yarn": tool_version(["yarn", "--version"]),
    }
    saved = deps_dir / "manager-version"
    if saved.is_file():
        info[pm] = saved.read_text()
    return {k: v for k, v in info.items() if v}


def runtime_abi(tc: dict) -> str:
    major = (tc.get("node") or "0").split(".")[0]
    return f"node-v{major}-{tc.get('platform', 'linux')}-{tc.get('arch', 'unknown')}-abi{tc.get('node_modules_abi', '0')}"


def discover_producer_packages(root: Path, explicit: list) -> list:
    """Return list of (name, rel_dir) for standalone or workspace JS/TS producers."""
    if explicit:
        out = []
        for item in explicit:
            rel = item.get("path") or "."
            p = (root / rel).resolve()
            pkg = json.loads((p / "package.json").read_text())
            name = item.get("name") or pkg.get("name")
            require(bool(name), f"missing package name in {rel}/package.json")
            out.append((name, Path(rel).as_posix()))
        return out

    root_pkg_file = root / "package.json"
    require(root_pkg_file.is_file(), "missing producer package.json")
    root_pkg = json.loads(root_pkg_file.read_text())

    patterns = []
    ws = root_pkg.get("workspaces")
    if isinstance(ws, list):
        patterns.extend(ws)
    elif isinstance(ws, dict) and isinstance(ws.get("packages"), list):
        patterns.extend(ws["packages"])

    pnpm_ws = root / "pnpm-workspace.yaml"
    if pnpm_ws.is_file():
        in_packages = False
        for line in pnpm_ws.read_text().splitlines():
            stripped = line.strip()
            if stripped.startswith("packages:"):
                in_packages = True
                continue
            if in_packages:
                if stripped.startswith("- "):
                    pat = stripped[2:].strip().strip("'\"")
                    if pat and not pat.startswith("!"):
                        patterns.append(pat)
                elif stripped and not stripped.startswith("#"):
                    in_packages = False

    found = []
    seen = set()
    if patterns:
        for pat in patterns:
            pat = pat.rstrip("/")
            if pat.startswith("!"):
                continue
            for candidate in sorted(root.glob(pat)):
                if not candidate.is_dir():
                    continue
                pj = candidate / "package.json"
                if not pj.is_file():
                    continue
                try:
                    data = json.loads(pj.read_text())
                except Exception:
                    continue
                if data.get("private") is True:
                    continue
                name = data.get("name")
                if name and name not in seen:
                    seen.add(name)
                    found.append((name, candidate.relative_to(root).as_posix()))
    if not found and root_pkg.get("name") and not root_pkg.get("private"):
        found.append((root_pkg["name"], "."))
    elif not found and root_pkg.get("name"):
        found.append((root_pkg["name"], "."))
    require(len(found) > 0, "could not discover any producer packages in package.json or workspace")
    return found


def strip_jsonc(text: str) -> str:
    no_comments = re.sub(
        r'"(?:\\.|[^"\\])*"|//[^\n]*|/\*.*?\*/',
        lambda m: m.group(0) if m.group(0).startswith('"') else "",
        text,
        flags=re.S,
    )
    return re.sub(r",(\s*[}\]])", r"\1", no_comments)


def tsconfig_out_dirs(pdir: Path) -> set:
    out_dirs = set()
    for name in ("tsconfig.build.json", "tsconfig.json"):
        cfg = pdir / name
        if not cfg.is_file():
            continue
        try:
            data = json.loads(strip_jsonc(cfg.read_text()))
        except Exception:
            continue
        out_dir = (data.get("compilerOptions") or {}).get("outDir")
        if not isinstance(out_dir, str) or not out_dir.strip():
            continue
        resolved = (pdir / out_dir).resolve()
        try:
            rel = resolved.relative_to(pdir.resolve()).as_posix()
        except ValueError:
            continue
        if rel and rel != ".":
            out_dirs.add(rel.rstrip("/"))
    return out_dirs


def is_generated_js_output(pdir: Path, rel_js: str, out_dirs: set) -> bool:
    rel_path = Path(rel_js)
    if rel_path.parts and rel_path.parts[0] in ("dist", "build"):
        return True
    for out_dir in out_dirs:
        if rel_js == out_dir or rel_js.startswith(out_dir + "/"):
            return True
    sibling_exts = {
        ".js": (".ts", ".tsx"),
        ".mjs": (".mts", ".ts"),
        ".cjs": (".cts", ".ts"),
    }.get(rel_path.suffix, ())
    return any((pdir / rel_path.with_suffix(ext)).is_file() for ext in sibling_exts)


def has_typescript_source(pkg_dir: Path) -> bool:
    skip = {"node_modules", "test", "tests", "__tests__", "dist", "build"}
    for f in pkg_dir.rglob("*"):
        if not f.is_file() or any(p in skip for p in f.parts):
            continue
        if f.name.endswith((".d.ts", ".d.mts", ".d.cts")):
            continue
        if f.suffix in (".ts", ".mts", ".cts", ".tsx") and not f.stem.endswith((".test", ".spec", ".config")):
            return True
    return False


def base_pm_env(deps_dir: Path, offline: bool) -> dict:
    env = {
        "npm_config_cache": str(deps_dir / "npm-cache"),
        "npm_config_audit": "false",
        "npm_config_fund": "false",
        "npm_config_update_notifier": "false",
        "PNPM_HOME": str(deps_dir / "pnpm-home"),
        "pnpm_config_store_dir": str(deps_dir / "pnpm-store"),
        "YARN_CACHE_FOLDER": str(deps_dir / "yarn-cache"),
        "YARN_ENABLE_TELEMETRY": "0",
        "COREPACK_ENABLE_DOWNLOAD_PROMPT": "0",
        "COREPACK_HOME": str(deps_dir / "corepack"),
        "COREPACK_DEFAULT_TO_LATEST": "0",
        "PATH": str(deps_dir / "bin") + os.pathsep + os.environ["PATH"],
    }
    if offline:
        env["COREPACK_ENABLE_NETWORK"] = "0"
        env["npm_config_offline"] = "true"
        env["npm_config_prefer_offline"] = "true"
    return env


def prepare_manager(pm, root, deps_dir, env):
    if pm not in ("pnpm", "yarn"):
        return
    manifest = root / "package.json"
    requested = json.loads(manifest.read_text()).get("packageManager", "") if manifest.exists() else ""
    lock = root / "yarn.lock"
    berry = pm == "yarn" and (
        re.match(r"^yarn@(?!1\.)", requested) or
        (lock.exists() and "__metadata:" in lock.read_text()) or (root / ".yarnrc.yml").exists()
    )
    if berry:
        rc = root / ".yarnrc.yml"
        if not rc.exists() or not re.search(r"""(?m)^nodeLinker:\s*["']?node-modules["']?\s*(?:#.*)?$""", rc.read_text()):
            raise Unsupported("Yarn Plug'n'Play is unsupported; use nodeLinker: node-modules")
    if shutil.which("corepack") and (not shutil.which(pm) or requested or berry):
        bin_dir = deps_dir / "bin"
        bin_dir.mkdir(exist_ok=True)
        run_cmd(["corepack", "enable", "--install-directory", str(bin_dir), pm], cwd=root, env=env)
    version = run_cmd([pm, "--version"], cwd=root, env=env, capture=True)
    (deps_dir / "manager-version").write_text(version)


def install_yarn(root, deps_dir, env):
    frozen = (root / "yarn.lock").is_file()
    version = (deps_dir / "manager-version").read_text()
    if version.startswith("1."):
        args = ["--ignore-scripts"]
        if frozen:
            args.append("--frozen-lockfile")
    else:
        env["YARN_ENABLE_SCRIPTS"] = "false"
        args = ["--immutable"] if frozen else []
    run_cmd(["yarn", "install", *args], cwd=root, env=env)


def verify_manager(pm, root, deps_dir, env):
    saved = deps_dir / "manager-version"
    if saved.exists():
        actual = run_cmd([pm, "--version"], cwd=root, env=env, capture=True)
        require(saved.read_text() == actual, f"{pm} version changed since preparation")


def producer_needs_install(source_dir: Path, cfg: dict) -> bool:
    has_build = bool(cfg.get("producer_build"))
    has_deps = False
    for pkg_file in [source_dir / "package.json", *sorted(source_dir.rglob("package.json"))]:
        if not pkg_file.is_file() or "node_modules" in pkg_file.relative_to(source_dir).parts:
            continue
        try:
            data = json.loads(pkg_file.read_text())
        except Exception:
            continue
        if (data.get("scripts") or {}).get("build"):
            has_build = True
        if any(data.get(k) for k in ("dependencies", "devDependencies", "optionalDependencies")):
            has_deps = True
        if has_build and has_deps:
            return True
    return False


def producer_prepare(source_dir: Path, deps_dir: Path, cfg: dict):
    deps_dir.mkdir(parents=True, exist_ok=True)
    pm = detect_pm(source_dir, cfg.get("package_manager", ""))
    env = base_pm_env(deps_dir, offline=False)
    env.update(cfg.get("env") or {})
    prepare_manager(pm, source_dir, deps_dir, env)
    if pm == "pnpm" and (source_dir / "pnpm-lock.yaml").is_file():
        run_cmd(["pnpm", "install", "--frozen-lockfile", "--ignore-scripts"], cwd=source_dir, env=env)
    elif pm == "yarn" and (source_dir / "yarn.lock").is_file():
        install_yarn(source_dir, deps_dir, env)
    elif (source_dir / "package-lock.json").is_file():
        run_cmd(["npm", "ci", "--include=dev", "--ignore-scripts"], cwd=source_dir, env=env)
    elif producer_needs_install(source_dir, cfg):
        if pm == "pnpm":
            run_cmd(["pnpm", "install", "--ignore-scripts"], cwd=source_dir, env=env)
        elif pm == "yarn":
            install_yarn(source_dir, deps_dir, env)
        else:
            run_cmd(["npm", "install", "--include=dev", "--ignore-scripts", "--no-package-lock"], cwd=source_dir, env=env)
    else:
        return
    if (source_dir / "node_modules").exists():
        shutil.move(str(source_dir / "node_modules"), str(deps_dir / "node_modules"))
    # Preserve workspace nested node_modules if present
    nested = []
    for nm in sorted(source_dir.rglob("node_modules")):
        if nm == source_dir / "node_modules":
            continue
        if "node_modules" in nm.relative_to(source_dir).parts[:-1]:
            continue
        rel = nm.relative_to(source_dir).as_posix()
        dst = deps_dir / "nested_nm" / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.move(str(nm), str(dst))
        nested.append(rel)
    if nested:
        (deps_dir / "nested_nm.json").write_text(json.dumps(nested))


def restore_node_modules(deps_dir: Path, target_dir: Path):
    if (deps_dir / "node_modules").exists():
        if (target_dir / "node_modules").exists():
            shutil.rmtree(target_dir / "node_modules")
        shutil.move(str(deps_dir / "node_modules"), str(target_dir / "node_modules"))
    nested_meta = deps_dir / "nested_nm.json"
    if nested_meta.is_file():
        for rel in json.loads(nested_meta.read_text()):
            src = deps_dir / "nested_nm" / rel
            dst = target_dir / rel
            if src.exists():
                if dst.exists():
                    shutil.rmtree(dst)
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.move(str(src), str(dst))


def producer_build(source_dir: Path, deps_dir: Path, out_dir: Path, cfg: dict) -> dict:
    out_dir.mkdir(parents=True, exist_ok=True)
    pm = detect_pm(source_dir, cfg.get("package_manager", ""))
    env = base_pm_env(deps_dir, offline=True)
    if cfg.get("env"):
        env.update(cfg["env"])

    verify_manager(pm, source_dir, deps_dir, env)
    if deps_dir.exists():
        restore_node_modules(deps_dir, source_dir)

    packages = discover_producer_packages(source_dir, cfg.get("producer_packages") or [])
    build_cmds = cfg.get("producer_build") or []

    # Record pre-build JS output hashes to catch stale pre-committed dist files on TS packages
    before_hashes = {}
    for _, rel in packages:
        pdir = source_dir / rel
        if has_typescript_source(pdir):
            before_hashes[rel] = {
                f.relative_to(pdir).as_posix(): (f.stat().st_mtime_ns, file_sha256(f))
                for f in pdir.rglob("*")
                if f.is_file() and "node_modules" not in f.parts and f.suffix in (".js", ".mjs", ".cjs")
            }

    if build_cmds:
        run_command_list(build_cmds, source_dir / cfg.get("producer_workdir", "."), env, build=True)
    else:
        root_pkg = json.loads((source_dir / "package.json").read_text())
        scripts = root_pkg.get("scripts") or {}
        if "build" in scripts:
            run_command_list([{"argv": [pm, "run", "build"]}], source_dir, env, build=True)
        else:
            for name, rel in packages:
                if rel != ".":
                    sub_pkg = json.loads((source_dir / rel / "package.json").read_text())
                    if "build" in (sub_pkg.get("scripts") or {}):
                        run_command_list([{"argv": [pm, "run", "build"]}], source_dir / rel, env, build=True)

    manifest_pkgs = []
    for idx, (name, rel) in enumerate(packages):
        pdir = source_dir / rel
        pkg_meta = json.loads((pdir / "package.json").read_text())
        require(pkg_meta.get("name") == name, f"package name mismatch in {rel}: got {pkg_meta.get('name')}, want {name}")

        pack_tmp = Path(tempfile.mkdtemp(prefix="commitkin-pack-"))
        try:
            if pm == "pnpm":
                run_cmd(["pnpm", "pack", "--pack-destination", str(pack_tmp)], cwd=pdir, env=env)
            else:
                run_cmd(["npm", "pack", "--ignore-scripts", "--pack-destination", str(pack_tmp)], cwd=pdir, env=env)
            tgzs = sorted(pack_tmp.glob("*.tgz"))
            require(len(tgzs) == 1, f"expected one packed tarball for {name}, got {len(tgzs)}")
            safe_name = re.sub(r"[^A-Za-z0-9._-]", "_", name.lstrip("@").replace("/", "-"))
            dest_name = f"{idx:02d}-{safe_name}.tgz"
            dest_file = out_dir / dest_name
            shutil.copy2(tgzs[0], dest_file)

            # Extract to compute deterministic files_sha256 & detect native binaries
            extract_tmp = Path(tempfile.mkdtemp(prefix="commitkin-extract-"))
            try:
                with tarfile.open(dest_file, "r:gz") as tf:
                    tf.extractall(extract_tmp)
                pkg_root = extract_tmp / "package"
                require(pkg_root.is_dir(), f"packed archive for {name} missing package/ root")
                files_digest = tree_digest(pkg_root, skip_node_modules=False)
                native_bins = {}
                for f in sorted(pkg_root.rglob("*")):
                    if f.is_file() and f.suffix in (".node", ".so", ".dylib"):
                        native_bins[f.relative_to(pkg_root).as_posix()] = file_sha256(f)

                if rel in before_hashes:
                    # Ensure TS builds emitted fresh JS outputs without rejecting handwritten JS files
                    js_files = sorted(
                        f.relative_to(pkg_root).as_posix()
                        for f in pkg_root.rglob("*")
                        if f.is_file() and f.suffix in (".js", ".mjs", ".cjs")
                    )
                    require(js_files, f"TypeScript package {name} produced no JavaScript outputs")
                    out_dirs = tsconfig_out_dirs(pdir)
                    fresh = []
                    stale_generated = []
                    for output in js_files:
                        before = before_hashes[rel].get(output)
                        current = pdir / output
                        is_fresh = current.is_file() and before != (current.stat().st_mtime_ns, file_sha256(pkg_root / output))
                        if is_fresh:
                            fresh.append(output)
                        elif is_generated_js_output(pdir, output, out_dirs):
                            stale_generated.append(output)
                    if stale_generated:
                        raise RuntimeError(f"TypeScript package {name} packed stale JavaScript: {stale_generated[0]}")
                    require(fresh,
                            f"TypeScript package {name} packed stale JavaScript: {js_files[0]}")
            finally:
                shutil.rmtree(extract_tmp, ignore_errors=True)

            manifest_pkgs.append({
                "name": name,
                "version": str(pkg_meta.get("version") or "0.0.0"),
                "source_dir": rel,
                "artifact_file": dest_name,
                "artifact_sha256": file_sha256(dest_file),
                "integrity_sha512": file_sha512_sri(dest_file),
                "files_sha256": files_digest,
                "native_extensions": bool(native_bins or pkg_meta.get("gypfile")),
                "native_binaries": native_bins,
            })
        finally:
            shutil.rmtree(pack_tmp, ignore_errors=True)

    tc = toolchain_info(pm, deps_dir)
    manifest = {
        "version": 1,
        "ecosystem": "npm",
        "revision": cfg.get("revision", ""),
        "runtime_abi": runtime_abi(tc),
        "toolchain": tc,
        "packages": manifest_pkgs,
    }
    manifest["manifest_sha256"] = fingerprint(manifest)
    (out_dir / "artifact_manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True))
    return manifest


def consumer_prepare(workdir: Path, deps_dir: Path, cfg: dict) -> dict:
    deps_dir.mkdir(parents=True, exist_ok=True)
    pm = detect_pm(workdir, cfg.get("package_manager", ""))
    env = base_pm_env(deps_dir, offline=False)
    if cfg.get("env"):
        env.update(cfg["env"])

    if not (deps_dir / "manager-version").exists():
        prepare_manager(pm, workdir, deps_dir, env)
    setup_cmds = cfg.get("setup") or []
    if setup_cmds:
        run_command_list(setup_cmds, workdir, env)
    elif pm == "pnpm":
        if (workdir / "pnpm-lock.yaml").is_file():
            run_cmd(["pnpm", "install", "--frozen-lockfile", "--ignore-scripts"], cwd=workdir, env=env)
        else:
            run_cmd(["pnpm", "install", "--ignore-scripts"], cwd=workdir, env=env)
    elif pm == "yarn":
        install_yarn(workdir, deps_dir, env)
    else:
        if (workdir / "package-lock.json").is_file():
            run_cmd(["npm", "ci", "--include=dev", "--ignore-scripts"], cwd=workdir, env=env)
        else:
            run_cmd(["npm", "install", "--include=dev", "--ignore-scripts"], cwd=workdir, env=env)

    if (workdir / ".pnp.cjs").exists() or (workdir / ".pnp.js").exists():
        raise Unsupported("Yarn Plug'n'Play is unsupported; use nodeLinker: node-modules")

    # The prepared consumer archive retains node_modules in place.
    return {"package_manager": pm, "toolchain": toolchain_info(pm, deps_dir)}


def find_installed_package_dirs(workdir: Path) -> list:
    """Walk root and nested node_modules, returning (pkg_name, dir_path, pkg_json_dict)."""
    results = []
    seen_real = set()
    scanned = set()

    def scan_nm(nm_dir: Path):
        if not nm_dir.is_dir() or nm_dir.resolve() in scanned:
            return
        scanned.add(nm_dir.resolve())
        for entry in sorted(nm_dir.iterdir()):
            if entry.name.startswith("."):
                # Handle pnpm virtual store under node_modules/.pnpm/<pkg>@<ver>/node_modules/<pkg>
                if entry.name == ".pnpm" and entry.is_dir():
                    for store_pkg in sorted(entry.iterdir()):
                        inner_nm = store_pkg / "node_modules"
                        if inner_nm.is_dir():
                            scan_nm(inner_nm)
                continue
            if entry.name.startswith("@") and entry.is_dir():
                for scoped in sorted(entry.iterdir()):
                    record_pkg(scoped)
            else:
                record_pkg(entry)

    def record_pkg(pkg_dir: Path):
        pj = pkg_dir / "package.json"
        if not pj.is_file():
            return
        try:
            real = pkg_dir.resolve()
            data = json.loads(pj.read_text())
        except Exception:
            return
        name = data.get("name")
        if name:
            key = (str(pkg_dir), str(real))
            if key not in seen_real:
                seen_real.add(key)
                results.append((name, pkg_dir, real, data))
        # Recurse into nested node_modules inside this package
        nested_nm = pkg_dir / "node_modules"
        if nested_nm.is_dir():
            scan_nm(nested_nm)

    # Scan root node_modules and any workspace node_modules
    for nm in sorted(workdir.rglob("node_modules")):
        rel_parts = nm.relative_to(workdir).parts
        if ".git" in rel_parts:
            continue
        # Only start top-level scans; nested node_modules inside packages are scanned recursively
        if rel_parts.count("node_modules") == 1:
            scan_nm(nm)

    return results


def replace_dir_from_tarball(tarball: Path, target_dir: Path):
    """Replace an installed package directory with the exact packed tarball contents, preserving any nested node_modules."""
    nested_nm = target_dir / "node_modules"
    saved_nm = None
    if nested_nm.exists() and not nested_nm.is_symlink():
        saved_nm = Path(tempfile.mkdtemp(prefix="commitkin-nested-")) / "node_modules"
        shutil.move(str(nested_nm), str(saved_nm))
    if target_dir.is_symlink():
        target_dir.unlink()
    elif target_dir.exists():
        shutil.rmtree(target_dir)
    target_dir.mkdir(parents=True, exist_ok=True)
    with tarfile.open(tarball, "r:gz") as tf:
        for member in tf.getmembers():
            parts = Path(member.name).parts
            if not parts or parts[0] != "package" or len(parts) == 1:
                continue
            rel = Path(*parts[1:])
            if ".." in rel.parts or rel.is_absolute():
                raise RuntimeError(f"unsafe tarball member {member.name}")
            member_copy = tarfile.TarInfo(name=rel.as_posix())
            member_copy.size = member.size
            member_copy.mode = member.mode
            member_copy.type = member.type
            member_copy.linkname = member.linkname
            if member.isdir():
                (target_dir / rel).mkdir(parents=True, exist_ok=True)
            elif member.isfile():
                (target_dir / rel).parent.mkdir(parents=True, exist_ok=True)
                with tf.extractfile(member) as src, (target_dir / rel).open("wb") as dst:
                    shutil.copyfileobj(src, dst)
                os.chmod(target_dir / rel, member.mode & 0o777 or 0o644)
    if saved_nm and saved_nm.exists():
        shutil.move(str(saved_nm), str(target_dir / "node_modules"))
        shutil.rmtree(saved_nm.parent, ignore_errors=True)


def apply_overrides(workdir: Path, deps_dir: Path, artifacts_dir: Path, manifest: dict, selected_packages: list, cfg: dict) -> dict:
    """Apply the coordinated producer package family together and verify EVERY installed copy."""
    pm = detect_pm(workdir, cfg.get("package_manager", ""))
    env = base_pm_env(deps_dir, offline=True)
    verify_manager(pm, workdir, deps_dir, env)

    manifest_by_name = {p["name"]: p for p in manifest["packages"]}
    all_installed = find_installed_package_dirs(workdir)
    installed_names = {name for name, _, _, _ in all_installed}

    if selected_packages:
        missing_in_manifest = [n for n in selected_packages if n not in manifest_by_name]
        require(not missing_in_manifest, f"requested override packages not in producer manifest: {', '.join(missing_in_manifest)}")
        family = [manifest_by_name[n] for n in selected_packages]
    else:
        family = [p for p in manifest["packages"] if p["name"] in installed_names]
        require(len(family) > 0, f"consumer does not install any producer package ({', '.join(manifest_by_name.keys())})")

    family_by_name = {p["name"]: p for p in family}

    tarball_map = {}
    for p in family:
        tb = artifacts_dir / p["artifact_file"]
        require(tb.is_file(), f"missing producer artifact {p['artifact_file']}")
        actual_sha = file_sha256(tb)
        require(actual_sha == p["artifact_sha256"], f"stale or corrupt artifact for {p['name']}: digest mismatch")
        tarball_map[p["name"]] = tb

    # The prepared tree only resolves the published dependency graph. Replacing
    # directories is valid only while the runtime declarations remain identical.
    for name, tb in tarball_map.items():
        with tarfile.open(tb, "r:gz") as tf:
            packed = json.load(tf.extractfile("package/package.json"))
        for installed_name, _, _, installed in all_installed:
            if installed_name != name:
                continue
            for field in ("dependencies", "optionalDependencies", "peerDependencies", "peerDependenciesMeta",
                          "bundledDependencies", "bundleDependencies"):
                if (packed.get(field) or {}) != (installed.get(field) or {}):
                    raise Unsupported(f"changed {field} for {name} requires resolving a new dependency graph")

    # Apply overrides via package manager manifest metadata + coordinated replacement
    root_pj_path = workdir / "package.json"
    if root_pj_path.is_file():
        root_pj = json.loads(root_pj_path.read_text())
        if pm == "pnpm":
            pnpm_cfg = root_pj.setdefault("pnpm", {})
            overrides = pnpm_cfg.setdefault("overrides", {})
            for name, tb in tarball_map.items():
                overrides[name] = f"file:{tb.resolve()}"
            root_pj_path.write_text(json.dumps(root_pj, indent=2))
        elif pm == "yarn":
            resolutions = root_pj.setdefault("resolutions", {})
            for name, tb in tarball_map.items():
                resolutions[name] = f"file:{tb.resolve()}"
            root_pj_path.write_text(json.dumps(root_pj, indent=2))
        else:
            overrides = root_pj.setdefault("overrides", {})
            for name, tb in tarball_map.items():
                overrides[name] = f"file:{tb.resolve()}"
            root_pj_path.write_text(json.dumps(root_pj, indent=2))

    # Replace every distinct physical directory of every matched package in the family together
    # (handles root node_modules, pnpm .pnpm store entries, Yarn hoisted/nested, and workspaces)
    replaced_real_dirs = set()
    for name, pkg_dir, real_dir, _ in all_installed:
        if name not in family_by_name:
            continue
        if str(real_dir) not in replaced_real_dirs:
            replace_dir_from_tarball(tarball_map[name], real_dir)
            replaced_real_dirs.add(str(real_dir))

    return verify_installation(workdir, family, pm, env)


def verify_installation(workdir, family, pm, env):
    family_by_name = {p["name"]: p for p in family}
    # Verify every physical installation against the packed artifact.
    post_installed = find_installed_package_dirs(workdir)
    verified_copies = {name: [] for name in family_by_name}
    verified_roots = []
    locations = []
    seen_roots = set()
    unrelated_records = []

    for name, pkg_dir, real_dir, data in post_installed:
        if name in family_by_name:
            expected = family_by_name[name]
            actual_tree = tree_digest(real_dir, skip_node_modules=True)
            require(
                actual_tree == expected["files_sha256"],
                f"partial or mismatched override for {name} at {pkg_dir}: installed tree {actual_tree[:12]} != artifact {expected['files_sha256'][:12]}",
            )
            require(
                data.get("name") == name and str(data.get("version") or "0.0.0") == expected["version"],
                f"package metadata mismatch for {name} at {pkg_dir}",
            )
            verified_copies[name].append(str(real_dir))
            locations.append((name, str(pkg_dir), str(real_dir), actual_tree))
            if str(real_dir) not in seen_roots:
                seen_roots.add(str(real_dir))
                verified_roots.append({"name": name, "root": str(real_dir)})
        else:
            rel_loc = pkg_dir.relative_to(workdir).as_posix()
            unrelated_records.append([rel_loc, name, str(data.get("version") or ""), tree_digest(real_dir, skip_node_modules=True)])

    missing_copies = [name for name, copies in verified_copies.items() if len(copies) == 0]
    require(
        not missing_copies,
        f"partial override: producer package(s) not resolved in consumer node_modules: {', '.join(missing_copies)}",
    )

    installed_digest = fingerprint(sorted(locations))
    deps_digest = fingerprint(sorted(unrelated_records))

    return {
        "package_manager": pm,
        "verification_args": (workdir, family, pm, env),
        "substituted": [
            {
                "name": p["name"],
                "version": p["version"],
                "artifact_sha256": p["artifact_sha256"],
                "files_sha256": p["files_sha256"],
                "copies": len(set(verified_copies[p["name"]])),
            }
            for p in family
        ],
        "verified_roots": verified_roots,
        "installed_sha256": installed_digest,
        "dependencies_sha256": deps_digest,
        "native_binaries": {p["name"]: p.get("native_binaries") or {} for p in family if p.get("native_binaries")},
        "env": env,
    }
