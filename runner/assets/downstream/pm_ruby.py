"""Shared stateless package-manager helpers for Ruby / Bundler.

Supports pure Ruby gems, multi-gemspec producer families, custom Gemfiles,
and compiled native C/C++ extensions with verified loaded binary provenance.
Never schedules work or owns a comparison loop.
"""

import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile

from commands import run_command_list


def require(cond, msg):
    if not cond:
        raise RuntimeError(msg)


def file_sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def fingerprint(obj) -> str:
    return hashlib.sha256(json.dumps(obj, sort_keys=True).encode()).hexdigest()


def tree_digest(root: Path) -> str:
    entries = []
    for p in sorted(root.rglob("*")):
        rel = p.relative_to(root)
        if ".git" in rel.parts:
            continue
        if p.name in ("gem_make.out", "mkmf.log"):
            entries.append([rel.as_posix(), "build_log"])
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


def toolchain_info() -> dict:
    rb_script = r'''
require "json"
require "rbconfig"
puts JSON.generate({
  ruby: RUBY_VERSION,
  ruby_abi: RbConfig::CONFIG["ruby_version"],
  arch: RbConfig::CONFIG["arch"],
  cc: RbConfig::CONFIG["CC"],
  dlext: RbConfig::CONFIG["DLEXT"],
})
'''
    info = json.loads(run_cmd(["ruby", "-e", rb_script], capture=True))
    try:
        info["bundler"] = run_cmd(["bundle", "--version"], capture=True)
    except Exception:
        pass
    try:
        cc = info.get("cc") or "cc"
        info["compiler_version"] = run_cmd([cc.split()[0], "--version"], capture=True).splitlines()[0]
    except Exception:
        pass
    return {k: v for k, v in info.items() if v}


def runtime_abi(tc: dict) -> str:
    return f"ruby-{tc.get('ruby_abi', tc.get('ruby', '0'))}-{tc.get('arch', 'unknown')}"


def detect_gemfile(workdir: Path, cfg: dict) -> Path:
    if cfg.get("gemfile"):
        return (workdir / cfg["gemfile"]).resolve()
    for name in ("Gemfile", "gems.rb"):
        p = workdir / name
        if p.is_file():
            return p.resolve()
    return (workdir / "Gemfile").resolve()


def detect_lockfile(gemfile: Path) -> Path:
    if gemfile.name == "gems.rb":
        return gemfile.parent / "gems.locked"
    return Path(str(gemfile) + ".lock")


def base_ruby_env(bundle_dir: Path, workdir: Path, cfg: dict) -> dict:
    gemfile = detect_gemfile(workdir, cfg)
    env = {
        "BUNDLE_PATH": str(bundle_dir),
        "BUNDLE_JOBS": "2",
        "BUNDLE_APP_CONFIG": "/tmp/commitkin-bundle-config",
        "BUNDLE_USER_HOME": "/tmp/commitkin-bundler-home",
        "GEM_HOME": "/tmp/commitkin-gem-home",
        "RAILS_ENV": "test",
        "BUNDLE_GEMFILE": str(gemfile),
    }
    return env


def discover_gemspecs(source_dir: Path, explicit: list) -> list:
    if explicit:
        out = []
        for item in explicit:
            rel = item.get("path") or "."
            pdir = source_dir / rel
            specs = sorted(pdir.glob("*.gemspec"))
            require(len(specs) >= 1, f"no gemspec found in {rel}")
            name = item.get("name")
            chosen = None
            if name:
                for s in specs:
                    if s.stem == name:
                        chosen = s
                        break
            if chosen is None:
                chosen = specs[0]
            out.append((chosen.stem, rel, chosen.name))
        return out

    specs = sorted(source_dir.glob("*.gemspec"))
    if not specs:
        # Look one level down for multi-gem repos (e.g., gems/*/*.gemspec)
        specs = sorted(source_dir.glob("*/*.gemspec")) + sorted(source_dir.glob("gems/*/*.gemspec"))
    require(len(specs) > 0, "no .gemspec found in Ruby producer")
    return [(s.stem, s.parent.relative_to(source_dir).as_posix(), s.name) for s in specs]


def producer_prepare(source_dir: Path, deps_dir: Path, cfg: dict):
    deps_dir.mkdir(parents=True, exist_ok=True)
    if not cfg.get("producer_build"):
        return
    if (source_dir / "Gemfile").is_file():
        env = base_ruby_env(deps_dir / "bundle", source_dir, cfg)
        env.update(cfg.get("env") or {})
        run_cmd(["bundle", "install"], cwd=source_dir, env=env)


def producer_build(source_dir: Path, deps_dir: Path, out_dir: Path, cfg: dict) -> dict:
    out_dir.mkdir(parents=True, exist_ok=True)
    env = base_ruby_env(deps_dir / "bundle", source_dir, cfg)
    if cfg.get("env"):
        env.update(cfg["env"])

    # Many gemspecs call `git ls-files`; initialize a clean local git index in the temp copy
    if not (source_dir / ".git").exists():
        run_cmd(["git", "init", "-q"], cwd=source_dir, env=env)
        run_cmd(["git", "add", "-f", "."], cwd=source_dir, env=env)

    if cfg.get("producer_build"):
        run_command_list(cfg["producer_build"], source_dir / cfg.get("producer_workdir", "."), env, build=True)

    gemspecs = discover_gemspecs(source_dir, cfg.get("producer_packages") or [])
    manifest_pkgs = []

    inspect_gem_rb = r'''
require "json"
require "rubygems/package"
pkg = Gem::Package.new(ARGV[0])
spec = pkg.spec
puts JSON.generate({
  name: spec.name,
  version: spec.version.to_s,
  extensions: spec.extensions,
})
'''

    for idx, (stem, rel, gs_name) in enumerate(gemspecs):
        pdir = source_dir / rel
        dest_name = f"{idx:02d}-{stem}.gem"
        dest_file = out_dir / dest_name
        run_cmd(["gem", "build", gs_name, "--output", str(dest_file)], cwd=pdir, env=env)
        require(dest_file.is_file(), f"gem build did not produce {dest_file}")

        meta = json.loads(run_cmd(["ruby", "-e", inspect_gem_rb, str(dest_file)], capture=True))

        # Compute deterministic files_sha256 directly from data.tar.gz inside the .gem archive
        gem_entries = []
        with tarfile.open(dest_file, "r") as outer:
            data_member = outer.getmember("data.tar.gz")
            raw_data = outer.extractfile(data_member).read()
            with tarfile.open(fileobj=io.BytesIO(raw_data), mode="r:gz") as inner:
                for m in sorted(inner.getmembers(), key=lambda x: x.name):
                    if m.issym():
                        gem_entries.append([m.name, "link", m.linkname])
                    elif m.isfile():
                        content = inner.extractfile(m).read()
                        gem_entries.append([m.name, "file", hashlib.sha256(content).hexdigest()])
        files_digest = fingerprint(gem_entries)

        manifest_pkgs.append({
            "name": meta["name"],
            "version": meta["version"],
            "source_dir": rel,
            "artifact_file": dest_name,
            "artifact_sha256": file_sha256(dest_file),
            "files_sha256": files_digest,
            "native_extensions": len(meta.get("extensions") or []) > 0,
            "extensions": meta.get("extensions") or [],
        })

    tc = toolchain_info()
    manifest = {
        "version": 1,
        "ecosystem": "ruby",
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
    bundle_dir = deps_dir / "bundle"
    env = base_ruby_env(bundle_dir, workdir, cfg)
    if cfg.get("env"):
        env.update(cfg["env"])

    setup_cmds = cfg.get("setup") or []
    if setup_cmds:
        run_command_list(setup_cmds, workdir, env)
    else:
        run_cmd(["bundle", "install"], cwd=workdir, env=env)

    # Preserve lockfile generated during prepare if the consumer had none committed
    lockfile = detect_lockfile(detect_gemfile(workdir, cfg))
    if lockfile.is_file():
        shutil.copy2(lockfile, deps_dir / "prepared.lock")

    return {"package_manager": "bundler", "toolchain": toolchain_info()}


def apply_overrides(workdir: Path, deps_dir: Path, artifacts_dir: Path, manifest: dict, selected_packages: list, cfg: dict) -> dict:
    """Install/compile producer gems (including native C extensions) into an isolated gem home and override Bundler."""
    live_bundle = Path("/tmp/commitkin-bundle")
    if live_bundle.exists():
        shutil.rmtree(live_bundle)
    if (deps_dir / "bundle").exists():
        shutil.copytree(deps_dir / "bundle", live_bundle, symlinks=True)
    else:
        live_bundle.mkdir(parents=True, exist_ok=True)

    env = base_ruby_env(live_bundle, workdir, cfg)
    gemfile_path = detect_gemfile(workdir, cfg)
    lockfile_path = detect_lockfile(gemfile_path)
    if not lockfile_path.is_file() and (deps_dir / "prepared.lock").is_file():
        shutil.copy2(deps_dir / "prepared.lock", lockfile_path)
    require(gemfile_path.is_file(), f"missing consumer Gemfile at {gemfile_path}")

    # Inspect active bundle specs before override to find which producer gems the consumer uses
    list_specs_rb = r'''
require "json"
require "bundler"
specs = Bundler.load.specs.map { |s| { name: s.name, version: s.version.to_s, root: File.realpath(s.full_gem_path) } }
puts JSON.generate(specs)
'''
    pre_specs = json.loads(run_cmd(["bundle", "exec", "ruby", "-e", list_specs_rb], cwd=workdir, env=env, capture=True))
    installed_names = {s["name"] for s in pre_specs}

    manifest_by_name = {p["name"]: p for p in manifest["packages"]}
    if selected_packages:
        missing = [n for n in selected_packages if n not in manifest_by_name]
        require(not missing, f"requested override gems not in producer manifest: {', '.join(missing)}")
        family = [manifest_by_name[n] for n in selected_packages]
    else:
        family = [p for p in manifest["packages"] if p["name"] in installed_names]
        require(len(family) > 0, f"consumer bundle does not include any producer gem ({', '.join(manifest_by_name.keys())})")

    install_dir = Path("/tmp/commitkin-override-gems")
    if install_dir.exists():
        shutil.rmtree(install_dir)
    install_dir.mkdir(parents=True, exist_ok=True)

    installed_info = {}
    native_binaries = {}

    for pkg in family:
        gem_file = artifacts_dir / pkg["artifact_file"]
        require(gem_file.is_file(), f"missing producer gem archive {pkg['artifact_file']}")
        actual_sha = file_sha256(gem_file)
        require(actual_sha == pkg["artifact_sha256"], f"stale or corrupt gem artifact for {pkg['name']}")

        # `gem install --local --ignore-dependencies` extracts AND compiles native C/C++ extensions!
        run_cmd(
            [
                "gem",
                "install",
                "--install-dir",
                str(install_dir),
                "--local",
                "--no-document",
                "--ignore-dependencies",
                str(gem_file),
            ],
            cwd=workdir,
            env=env,
        )

        locate_rb = r'''
require "json"
require "rubygems/package"
require "rbconfig"
require "digest"
install_dir, gem_file = ARGV
pkg = Gem::Package.new(gem_file)
spec = pkg.spec
gem_root = File.join(install_dir, "gems", spec.full_name)
abort "missing installed gem dir #{gem_root}" unless File.directory?(gem_root)
dlext = ".#{RbConfig::CONFIG["DLEXT"] || "so"}"
ext_dirs = Dir.glob(File.join(install_dir, "extensions", "*", "*", spec.full_name)).select { |d| File.directory?(d) }
ext_root = ext_dirs.first
# Copy compiled native binaries into gem_root/lib so Bundler path: source loads the compiled .so directly
binaries = {}
if ext_root
  Dir.glob("**/*#{dlext}", base: ext_root).sort.each do |rel|
    src = File.join(ext_root, rel)
    next unless File.file?(src)
    dst = File.join(gem_root, "lib", rel)
    FileUtils.mkdir_p(File.dirname(dst))
    FileUtils.cp(src, dst)
    binaries[rel] = { path: File.realpath(dst), ext_path: File.realpath(src), sha256: Digest::SHA256.file(dst).hexdigest }
  end
end
Dir.glob("**/*#{dlext}", base: File.join(gem_root, "lib")).sort.each do |rel|
  p = File.join(gem_root, "lib", rel)
  next unless File.file?(p)
  binaries[rel] ||= { path: File.realpath(p), sha256: Digest::SHA256.file(p).hexdigest }
end
# Write gemspec with compiled binaries already placed in lib/ so Bundler path: does not recompile
path_spec = spec.dup
path_spec.extensions = []
binaries.each_key { |rel| path_spec.files << File.join("lib", rel) unless path_spec.files.include?(File.join("lib", rel)) }
File.write(File.join(gem_root, "#{spec.name}.gemspec"), path_spec.to_ruby)
puts JSON.generate({
  name: spec.name,
  version: spec.version.to_s,
  root: File.realpath(gem_root),
  ext_root: ext_root ? File.realpath(ext_root) : nil,
  binaries: binaries,
})
'''
        info = json.loads(
            run_cmd(["ruby", "-rfileutils", "-e", locate_rb, str(install_dir), str(gem_file)], cwd=workdir, env=env, capture=True)
        )
        if pkg.get("native_extensions"):
            require(
                len(info["binaries"]) > 0,
                f"native extension gem {pkg['name']} compiled zero shared binaries",
            )
        installed_info[pkg["name"]] = info
        if info["binaries"]:
            native_binaries[pkg["name"]] = {k: v["sha256"] for k, v in info["binaries"].items()}

    # Build temporary override Gemfile inside the disposable consumer workdir so relative `gemspec` paths match
    override_gemfile = (workdir / ".commitkin.Gemfile").resolve()
    override_lock = Path(str(override_gemfile) + ".lock")
    if lockfile_path.is_file():
        shutil.copy2(lockfile_path, override_lock)

    override_lines = [f"eval_gemfile {json.dumps(str(gemfile_path))}"]
    for idx, pkg in enumerate(family):
        name = pkg["name"]
        root_dir = installed_info[name]["root"]
        override_lines.append(
            f"""
orig_{idx} = dependencies.find {{ |d| d.name == {json.dumps(name)} }}
dependencies.reject! {{ |d| d.name == {json.dumps(name)} }}
opts_{idx} = {{ path: {json.dumps(root_dir)} }}
opts_{idx}[:require] = false if orig_{idx}.nil? || orig_{idx}.autorequire == []
gem {json.dumps(name)}, **opts_{idx}
""".strip()
        )
    override_gemfile.write_text("\n".join(override_lines) + "\n")

    env["BUNDLE_GEMFILE"] = str(override_gemfile)
    env["BUNDLE_FROZEN"] = "false"
    env["BUNDLE_DEPLOYMENT"] = "false"
    # Unlock only the overridden producer gems in the disposable override lockfile, keeping all other gems pinned!
    if override_lock.is_file():
        update_args = ["bundle", "lock", "--local"]
        for pkg in family:
            update_args.extend(["--update", pkg["name"]])
        merged = dict(os.environ)
        merged.update(env)
        res = subprocess.run(update_args, cwd=workdir, env=merged, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        if res.returncode != 0:
            override_lock.unlink(missing_ok=True)
    run_cmd(["bundle", "install", "--local"], cwd=workdir, env=env)
    env["BUNDLE_FROZEN"] = "true"

    return verify_installation(workdir, family, installed_info, native_binaries, env)


def verify_installation(workdir, family, installed_info, native_binaries, env):
    # Verify Bundler selected EVERY overridden gem from our isolated compiled directory & fingerprint unrelated gems
    verify_rb = r'''
require "json"
require "digest"
require "bundler"

expected = JSON.parse(ARGV[0])
specs = Bundler.load.specs
selected = {}
unrelated = []

specs.each do |spec|
  real_root = File.realpath(spec.full_gem_path)
  if expected.key?(spec.name)
    abort "Bundler selected #{real_root} for #{spec.name}, expected #{expected[spec.name]}" unless real_root == expected[spec.name]
    selected[spec.name] = { version: spec.version.to_s, root: real_root }
  else
    rev = spec.source.respond_to?(:revision) ? spec.source.revision : nil
    unrelated << [spec.full_name, spec.source.to_s, rev, real_root]
  end
end

missing = expected.keys - selected.keys
abort "Partial override: Bundler omitted #{missing.join(', ')}" unless missing.empty?

puts JSON.generate({
  selected: selected,
  unrelated: unrelated,
})
'''
    expected_roots = {name: info["root"] for name, info in installed_info.items()}
    verified = json.loads(
        run_cmd(["bundle", "exec", "ruby", "-e", verify_rb, json.dumps(expected_roots)], cwd=workdir, env=env, capture=True)
    )

    verified_roots = []
    installed_records = []
    for pkg in family:
        name = pkg["name"]
        info = installed_info[name]
        root_digest = tree_digest(Path(info["root"]))
        verified_roots.append({
            "name": name,
            "root": info["root"],
            "ext_root": info.get("ext_root"),
        })
        installed_records.append([name, info["version"], root_digest, native_binaries.get(name, {})])

    return {
        "package_manager": "bundler",
        "substituted": [
            {
                "name": p["name"],
                "version": installed_info[p["name"]]["version"],
                "artifact_sha256": p["artifact_sha256"],
                "files_sha256": p["files_sha256"],
                "copies": 1,
                "native_binaries": native_binaries.get(p["name"], {}),
            }
            for p in family
        ],
        "verified_roots": verified_roots,
        "installed_sha256": fingerprint(sorted(installed_records)),
        "dependencies_sha256": fingerprint(sorted([
            [name, source, revision, tree_digest(Path(root))]
            for name, source, revision, root in verified["unrelated"]
        ])),
        "verification_args": (workdir, family, installed_info, native_binaries, env),
        "native_binaries": native_binaries,
        "env": env,
    }
