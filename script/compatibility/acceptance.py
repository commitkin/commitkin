"""Run the frozen concurrent-ruby incident and controls through the shipping Docker runner."""
import argparse
import io
import json
import os
import re
from pathlib import Path
import subprocess
import tarfile
import tempfile

from prepare import mirror_repository, prepare

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def verify(work, producer, consumers, changes, image, *, package, suite, regression_consumer):
    binary = work / "commitkin"
    subprocess.run(["go", "build", "-o", binary, "."], cwd=ROOT / "runner", check=True)
    remotes = work / "remotes"
    remotes.mkdir()
    author = {**os.environ, "GIT_AUTHOR_NAME": "Replay", "GIT_AUTHOR_EMAIL": "replay@localhost",
              "GIT_COMMITTER_NAME": "Replay", "GIT_COMMITTER_EMAIL": "replay@localhost"}
    entries = []
    ecosystem = package["ecosystem"]
    prefix = "COMMITKIN_" + ecosystem.upper() + "_"
    prepared = "true" if ecosystem == "rubygems" else "false"
    settings = {prefix + "IMAGE": image, prefix + "PREPARED": prepared,
                prefix + "BUILD_SETUP": os.environ.get(prefix + "BUILD_SETUP", "")}
    workflow = (ROOT / "runner/assets/workflow.yml").read_text()
    for key, value in settings.items():
        workflow = re.sub(r"(?m)^(      " + key + r": ).*$", lambda match: match[1] + json.dumps(value), workflow)
    for name, source in consumers:
        repo = remotes / (name + ".git")
        subprocess.run(["git", "init", "-q", "-b", "main", repo], check=True)
        subprocess.run(["tar", "xf", source, "--strip-components=1", "-C", repo], check=True)
        config = repo / ".github/workflows/commitkin-compatibility.yml"
        config.parent.mkdir(parents=True, exist_ok=True)
        config.write_text(workflow)
        subprocess.run(["git", "add", "-f", "."], cwd=repo, check=True)
        subprocess.run(["git", "commit", "-qm", "Frozen consumer"], cwd=repo, env=author, check=True)
        entries.append(dict(repository="replay/" + name, default_branch="main", **suite))

    for change in changes:
        directory = work / f"go-{change['pr']}"
        directory.mkdir()
        clone = directory / "checkout"
        subprocess.run(["git", "clone", "--quiet", "--shared", producer, clone], check=True)
        subprocess.run(["git", "checkout", "-q", "--detach", change["candidate"]], cwd=clone, check=True)
        subprocess.run(["git", "branch", "replay-target", change["base"]], cwd=clone, check=True)
        subprocess.run(["git", "remote", "set-url", "origin", "https://github.com/replay/producer.git"], cwd=clone, check=True)
        gitconfig = directory / "gitconfig"
        for public_url, local in [("https://github.com/replay/producer.git", clone), ("https://github.com/replay/", str(remotes) + "/")]:
            subprocess.run(["git", "config", "--file", gitconfig, f"url.{local}.insteadOf", public_url], check=True)
        for side in ("base", "candidate"):
            archive_git(producer, change[side], directory / (side + ".tar"))
        expected = {}
        for name, _ in consumers:
            archive_git(remotes / (name + ".git"), "HEAD", directory / (name + ".tar"))
            expected[name] = "regression" if change["role"] == "incident" and name == regression_consumer else "pass"
        (directory / "discovery.json").write_text(json.dumps(dict(**package, default_branch="replay-target", consumers=entries)))
        (directory / "expected.json").write_text(json.dumps(expected))
        env = {**author, "GIT_CONFIG_GLOBAL": str(gitconfig), "COMMITKIN_REPLAY_DIR": str(directory),
               "COMMITKIN_REPLAY_BINARY": str(binary), **settings}
        tests = "^Test(HistoricalCommands|DockerLifecycle)$" if ecosystem == "rubygems" and change == changes[0] else "^TestHistoricalCommands$"
        subprocess.run(["go", "test", "-v", "-count=1", "-run", tests], cwd=ROOT / "runner", env=env, check=True)
        verdicts = subprocess.check_output(["bin/rails", "runner",
            "puts JSON.parse(STDIN.read).transform_values { |v| CompatibilityEvidence.new(v).verdict.first }.to_json"],
            cwd=ROOT, env={**env, "RAILS_ENV": "test"}, input=(directory / "ci-reports.json").read_bytes())
        if json.loads(verdicts) != expected:
            raise ValueError(f"Rails verdict mismatch on PR {change['pr']}")
        print(f"Verified Go and Rails on PR {change['pr']}: {expected}", flush=True)


def archive_git(mirror, revision, dest):
    subprocess.run(["git", "-C", mirror, "archive", "--prefix=source/", "-o", dest, revision], check=True)


def add(archive, name, data):
    member = tarfile.TarInfo("source/" + name)
    member.size = len(data)
    archive.addfile(member, io.BytesIO(data))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    manifest = json.loads((HERE / "manifest.json").read_text())
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--platform", default=manifest["platform"],
                        help="Docker platform for the frozen image, such as linux/arm64 on Apple silicon")
    args = parser.parse_args()
    cache = args.cache.resolve()
    manifest["platform"] = args.platform
    producer, image = prepare(manifest, cache)
    os.environ["COMMITKIN_RUBYGEMS_BUILD_SETUP"] = "cp /opt/concurrent_ruby.jar lib/concurrent-ruby/concurrent/concurrent_ruby.jar"
    with tempfile.TemporaryDirectory() as folder:
        work = Path(folder)
        consumers = []
        for check in manifest["consumers"]:
            archive = work / (check["id"] + ".tar")
            if "revision" in check:
                archive_git(mirror_repository(check["repository"], cache), check["revision"], archive)
            else:
                with tarfile.open(archive, "w") as out:
                    add(out, "Gemfile", f'source "https://rubygems.org"\ngem "activesupport", "{check["version"]}"\ngem "rake"\ngem "minitest"\n'.encode())
                    add(out, "Rakefile", b'require "rake/testtask"\nRake::TestTask.new(:test)\n')
                    add(out, "test/test_load.rb", b'require "minitest/autorun"\nclass LoadTest < Minitest::Test\n def test_boot\n assert system(RbConfig.ruby, "-e", "require \'active_support\'")\n end\nend\n')
            # These upstream fixtures predate checked-in application lockfiles. Freeze the
            # consumer once against the historical RubyGems release, before testing either arm.
            lock = subprocess.check_output(["docker", "run", "--rm", "--network", "none",
                "-v", f"{archive}:/source.tar:ro", image, "sh", "-ec",
                "cd /tmp && tar xf /source.tar && cd source && git init -q && git add -f . && bundle lock --local >&2 && cat Gemfile.lock"])
            with tarfile.open(archive, "a") as out:
                add(out, "Gemfile.lock", lock)
            consumers.append((check["id"], archive))

        verify(work, producer, consumers, manifest["changes"], image,
               package=dict(ecosystem="rubygems", package="concurrent-ruby", manifest="concurrent-ruby.gemspec"),
               suite=dict(lockfile="Gemfile.lock", command=["bundle", "exec", "rake", "test"]),
               regression_consumer="activesupport-7.0.8.4")


if __name__ == "__main__":
    main()
