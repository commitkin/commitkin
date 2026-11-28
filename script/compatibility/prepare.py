"""Acquire only pinned public inputs before running the offline replay."""

import hashlib
import json
import shutil
import subprocess
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def data(path):
    return json.loads(path.read_text())


def frozen_image(manifest, cache):
    lock = data(HERE / "gems.json")
    fingerprint = hashlib.sha256(
        (HERE / "gems.json").read_bytes()
        + (HERE / "Dockerfile").read_bytes()
        + manifest["platform"].encode()
    ).hexdigest()
    tag = "commitkin-downstream:" + fingerprint[:20]
    context = cache / "image" / fingerprint[:20]
    (context / "packages").mkdir(parents=True, exist_ok=True)

    def fetch(item):
        package, is_seed = item
        filename = f"{package['name']}-{package['version']}.gem"
        path = context / "seed.gem" if is_seed else context / "packages" / filename
        if not path.exists() or digest(path) != package["sha256"]:
            with urllib.request.urlopen(
                "https://rubygems.org/downloads/" + filename, timeout=60
            ) as response:
                blob = response.read()
            if hashlib.sha256(blob).hexdigest() != package["sha256"]:
                raise ValueError("Unexpected RubyGems checksum: " + filename)
            path.write_bytes(blob)

    # A separate build context per dependency lock prevents installing leftovers.
    allowed = {f"{r['name']}-{r['version']}.gem" for r in lock["packages"]}
    if any(p.name not in allowed for p in (context / "packages").iterdir()):
        raise ValueError(f"Unexpected package in {context}; use a fresh cache")
    with ThreadPoolExecutor(max_workers=6) as pool:
        list(pool.map(fetch, [(p, False) for p in lock["packages"]] + [(lock["jar_source"], True)]))
    if subprocess.run(["docker", "image", "inspect", tag], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode:
        shutil.copyfile(HERE / "Dockerfile", context / "Dockerfile")
        subprocess.run(
            [
                "docker",
                "build",
                "--network=none",
                "--platform",
                manifest["platform"],
                "-t",
                tag,
                str(context),
            ],
            check=True,
        )
    return subprocess.check_output(
        ["docker", "image", "inspect", "--format", "{{.Id}}", tag], text=True
    ).strip()


def mirror_repository(repo, cache):
    mirror = cache / (repo.replace("/", "--") + ".git")
    if not mirror.exists():
        subprocess.run(
            ["git", "clone", "--bare", "--single-branch", "https://github.com/" + repo + ".git", mirror],
            check=True,
        )
    return mirror


def prepare(manifest, cache):
    cache.mkdir(parents=True, exist_ok=True)
    revisions = [change[side] for change in manifest["changes"] for side in ("base", "candidate")]
    mirror = mirror_repository(manifest["producer_repository"], cache)
    for change in manifest["changes"]:
        parent = subprocess.check_output(
            ["git", "-C", mirror, "rev-parse", change["candidate"] + "^1"], text=True
        ).strip()
        if parent != change["base"]:
            raise ValueError(f"PR {change['pr']} must use its immediate parent")
    jar_release = "v" + data(HERE / "gems.json")["jar_source"]["version"]
    for revision in [jar_release, *revisions]:
        tree = subprocess.check_output(
            ["git", "-C", mirror, "rev-parse", revision + ":ext/concurrent-ruby"], text=True
        ).strip()
        if tree != manifest["jar_source_tree"]:
            raise ValueError("Vendored JRuby build input has changed at " + revision)
    return mirror, frozen_image(manifest, cache)
