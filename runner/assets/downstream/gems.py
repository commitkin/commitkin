import json
import os
from pathlib import Path
import subprocess

from run import CHANGE, DEPS, NAME, ROOT, TESTS, digest, require, run, tree

HELPER = "/adapter/gem.rb"
RAILS_DEFAULT_EXCLUDES = (
    ("test", "system"),
    ("test", "dummy"),
    ("test", "fixtures"),
    ("test", "isolation", "assets", "node_modules"),
)


def parse_test_command(tests):
    if len(tests) >= 2 and tests[0] == "bin/rails":
        rest = list(tests[1:])
        rails = True
    elif len(tests) >= 4 and tests[:3] == ["bundle", "exec", "rails"]:
        rest = list(tests[3:])
        rails = True
    else:
        args = list(tests[3:])
        flags = [args[0]] if args and args[0] in ("-Itest", "-Ilib:test") else []
        return False, False, flags, args[len(flags):]

    prepare_db = False
    if rest and rest[0] in ("db:test:prepare", "db:prepare"):
        prepare_db = True
        rest = rest[1:]
    require(rest and rest[0] == "test", "Unsupported Rails test command")
    return rails, prepare_db, ["-Ilib:test"], rest[1:]


def _excluded_rails_default(rel_parts):
    return any(rel_parts[:len(prefix)] == prefix for prefix in RAILS_DEFAULT_EXCLUDES)


def resolve_test_files(work, root, selectors, rails):
    resolved_root = root.resolve()
    files = []
    seen = set()

    def add_match(path):
        resolved = path.resolve()
        require(path.is_file() and resolved.is_relative_to(resolved_root), "Missing or invalid Minitest file")
        if resolved not in seen:
            seen.add(resolved)
            files.append(resolved)

    if rails and not selectors:
        for path in sorted(work.glob("test/**/*_test.rb")):
            if not path.is_file():
                continue
            rel = path.relative_to(work).parts
            if _excluded_rails_default(rel):
                continue
            add_match(path)
        require(files, "Missing or invalid Minitest file")
        return files

    for selector in selectors:
        direct = work / selector
        if rails and direct.is_dir():
            matches = [p for p in sorted(direct.rglob("*_test.rb")) if p.is_file()]
        else:
            matches = [p for p in sorted(work.glob(selector)) if p.is_file()]
        require(matches, "Missing or invalid Minitest file")
        for path in matches:
            add_match(path)
    require(files, "Missing or invalid Minitest file")
    return files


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


def ensure_git_checkout(root):
    if (root / ".git").exists():
        return
    run("git", "-C", str(root), "init", "-q", "--initial-branch=main")
    run("git", "-C", str(root), "add", "-f", ".")
    run("git", "-C", str(root), "-c", "user.name=Commitkin", "-c", "user.email=commitkin@invalid",
        "-c", "commit.gpgsign=false", "commit", "-q", "-m", "snapshot")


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
    ensure_git_checkout(ROOT)
    rails, prepare_db, flags, selectors = parse_test_command(TESTS)
    if prepare_db:
        run("bundle", "exec", "rails", "db:test:prepare")
    files = resolve_test_files(Path.cwd(), ROOT, selectors, rails)
    result = subprocess.run(["bundle", "exec", "ruby", *flags, HELPER, "test", NAME, *(str(f) for f in files)],
                            env=dict(os.environ, COMMITKIN_TARGET=str(root)))
    record = json.loads(Path("/tmp/results.json").read_text())
    require(result.returncode == int(bool(record["failed"])), "Incomplete Minitest run")
    require(tree(root) == installed and active == inspect(), "Installed gems changed")
    return dict(**record, version=active["version"], installed=installed, dependencies=active["dependencies"])
