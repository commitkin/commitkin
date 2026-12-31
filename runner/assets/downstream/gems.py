import json
import os
from pathlib import Path
import subprocess

from run import CHANGE, DEPS, NAME, ROOT, TESTS, digest, require, run, tree

HELPER = "/adapter/gem.rb"


def configure(stage):
    os.environ.update(BUNDLE_PATH=str(DEPS / "bundle"), BUNDLE_FROZEN="true", BUNDLE_JOBS="2",
                      BUNDLE_APP_CONFIG="/tmp/config", BUNDLE_USER_HOME="/tmp/bundler", RAILS_ENV="test")
    return run("ruby", "-e", "print RUBY_VERSION")


def build():
    run("git", "init", "-q")
    run("git", "add", "-f", ".")
    file = Path("/tmp/change.gem")
    run("gem", "build", NAME + ".gemspec", "--output", file)
    return file


def inspect():
    return json.loads(run("bundle", "exec", "ruby", HELPER, "inspect", NAME))


def prepare():
    run("bundle", "install")
    record = inspect()
    require(record["registry"], "Expected a RubyGems release")
    return record["version"], digest(Path(record["cache"]))


def test(selected):
    original = inspect()
    require(original["version"] == selected and original["registry"], "Wrong released gem")
    if CHANGE.exists():
        run("ruby", HELPER, "install", NAME)
        os.environ.update(BUNDLE_GEMFILE="/tmp/Override", BUNDLE_FROZEN="false")
        run("bundle", "install", "--local")
        os.environ["BUNDLE_FROZEN"] = "true"
    active = inspect()
    root = Path(active["root"])
    expected = Path("/tmp/target") if CHANGE.exists() else Path(original["root"])
    require(root == expected and active["dependencies"] == original["dependencies"],
            "Bundler selected a different target or changed other dependencies")
    installed = tree(root)
    args = TESTS[3:]
    flags = [args[0]] if args[0] in ("-Itest", "-Ilib:test") else []
    files = []
    for pattern in args[len(flags):]:
        matches = sorted(Path.cwd().glob(pattern))
        require(matches and all(p.is_file() and p.resolve().is_relative_to(ROOT) for p in matches),
                "Missing or invalid Minitest file")
        files.extend(matches)
    result = subprocess.run(["bundle", "exec", "ruby", *flags, HELPER, "test", NAME, *files],
                            env=dict(os.environ, COMMITKIN_TARGET=str(root)))
    record = json.loads(Path("/tmp/results.json").read_text())
    require(result.returncode == int(bool(record["failed"])), "Incomplete Minitest run")
    require(tree(root) == installed and active == inspect(), "Installed gems changed")
    return dict(**record, version=active["version"], installed=installed, dependencies=active["dependencies"])
