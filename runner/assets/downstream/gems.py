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
    if tests[:1] == ["bin/rspec"]:
        return "rspec", False, tests[:1], tests[1:]
    if tests[:3] == ["bundle", "exec", "rspec"]:
        return "rspec", False, tests[:3], tests[3:]
    if len(tests) >= 2 and tests[0] == "bin/rails":
        rest = list(tests[1:])
        mode = "rails"
    elif len(tests) >= 4 and tests[:3] == ["bundle", "exec", "rails"]:
        rest = list(tests[3:])
        mode = "rails"
    else:
        args = list(tests[3:])
        flags = [args[0]] if args and args[0] in ("-Itest", "-Ilib:test") else []
        return "ruby", False, [*tests[:3], *flags], args[len(flags):]

    prepare_db = False
    if rest and rest[0] in ("db:test:prepare", "db:prepare"):
        prepare_db = True
        rest = rest[1:]
    require(rest and rest[0] == "test", "Unsupported Rails test command")
    return mode, prepare_db, ["bundle", "exec", "ruby", "-Ilib:test"], rest[1:]


def _rails_has_database(work):
    if not (work / "config/application.rb").is_file():
        return False
    return (
        (work / "config/database.yml").is_file()
        or (work / "db/schema.rb").is_file()
        or (work / "db/structure.sql").is_file()
    )


def resolve_rspec_targets(work, root, selectors):
    resolved_root = root.resolve()
    validated = []
    for selector in selectors:
        matches = sorted(work.glob(selector)) if "*" in selector else [work / selector]
        require(matches, "Missing or invalid RSpec target")
        for path in matches:
            relative = str(path.relative_to(work)) if "*" in selector else selector
            require((path.is_file() or path.is_dir()) and path.resolve().is_relative_to(resolved_root)
                    and not relative.startswith("-"), "Missing or invalid RSpec target")
            validated.append(relative)
    return validated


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
    mode, prepare_db, entry, selectors = parse_test_command(TESTS)
    if prepare_db or (mode == "rspec" and _rails_has_database(Path.cwd())):
        run("bundle", "exec", "rails", "db:test:prepare")
    if mode == "rspec":
        rspec_targets = resolve_rspec_targets(Path.cwd(), ROOT, selectors)
        # RSpec reads global options before project .rspec requires, then CLI options.
        result = subprocess.run(
            [*entry, "--format", "CommitkinRSpecFormatter", *rspec_targets],
            env=dict(os.environ, COMMITKIN_TARGET=str(root), COMMITKIN_RSPEC="1", XDG_CONFIG_HOME="/adapter"),
        )
        record = json.loads(Path("/tmp/results.json").read_text())
        require(not record.get("dry_run"), "RSpec dry runs do not execute examples")
        require(result.returncode == int(bool(record["failed"])), "Incomplete RSpec run")
    else:
        files = resolve_test_files(Path.cwd(), ROOT, selectors, mode == "rails")
        result = subprocess.run([*entry, HELPER, "test", NAME, *(str(f) for f in files)],
                                env=dict(os.environ, COMMITKIN_TARGET=str(root)))
        record = json.loads(Path("/tmp/results.json").read_text())
        require(result.returncode == int(bool(record["failed"])), "Incomplete Minitest run")
    require(tree(root) == installed and active == inspect(), "Installed gems changed")
    return dict(**record, version=active["version"], installed=installed, dependencies=active["dependencies"])
