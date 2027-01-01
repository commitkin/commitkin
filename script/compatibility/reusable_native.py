"""Run the anonymous CLI against disposable invoice projects and synthetic producer files.

The tiny implementations use real registry identities solely to exercise substitution.
They only implement the one behavior the fictional consumer calls. Never publish them.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile

from reusable_python import git, commit

LOCKS = Path(__file__).parent / "downstream"


def npm():
    name, version = "is-number", "7.0.0"
    manifest = dict(name="example-invoices", version="1.0.0", type="module",
                    dependencies={name: version}, scripts={"test": "node --test"})
    app = {"package.json": json.dumps(manifest), "package-lock.json": (LOCKS / "package-lock.json").read_text()}
    pkg = dict(name=name, version=version, main="dist/index.js", files=["dist"],
               devDependencies={"typescript": "5.9.3"}, scripts={"build": "tsc index.ts --outDir dist --skipLibCheck"})
    producer = {"package.json": json.dumps(pkg), "package-lock.json": (LOCKS / "producer-lock.json").read_text(),
                "dist/index.js": "throw new Error('stale output')"}
    app["support/quantity.ts"] = """import {test} from 'node:test';
import assert from 'node:assert/strict';
import isNumber from 'is-number';
test('invoice', async t => {
  await t.test('quantity', () => {
    const units: number = 3;
    assert.equal(isNumber(units), true);
  });
});
"""
    test = "import '../support/quantity.ts';"
    return (name, version, app, producer, "index.ts", "export = (value: unknown) => typeof value === 'number';",
            "export = () => false;", "test/quantity.test.ts", test,
            "import {test} from 'node:test'; test.skip('quantity', () => {});")


def go():
    name, version = "golang.org/x/mod", "v0.44.0"
    app = {"go.mod": f"module example.org/invoices\n\ngo 1.27.5\n\nrequire {name} {version}\n",
           "go.sum": (LOCKS / "go.sum").read_text()}
    producer = {"go.mod": f"module {name}\n\ngo 1.27.5\n\nrequire golang.org/x/tools v0.53.0\n"}
    test = """package invoices
import (
    "testing"
    "golang.org/x/mod/semver"
)
func TestVersion(t *testing.T) {
    if !semver.IsValid("v1.2.3") { t.Error("invalid invoice version") }
}
"""
    return (name, version, app, producer, "semver/version.go",
            'package semver\nfunc IsValid(s string) bool { return s == "v1.2.3" }\n',
            "package semver\nfunc IsValid(s string) bool { return false }\n",
            "version_test.go", test, 'package invoices\nimport "testing"\nfunc TestVersion(t *testing.T) {t.Skip()}\n')


def rust():
    name, version = "semver", "1.0.27"
    app = {"Cargo.toml": f'[package]\nname="example-invoices"\nversion="1.0.0"\nedition="2021"\n'
                         f'[dependencies]\nsemver="={version}"\n', "Cargo.lock": (LOCKS / "Cargo.lock").read_text()}
    producer = {"Cargo.toml": f'[package]\nname="{name}"\nversion="{version}"\nedition="2021"\n'}
    test = """#[test]
fn version() {
    assert!(semver::Version::parse("1.2.3").is_ok());
}
"""
    source = """pub struct Version;
impl Version {
    #[inline(never)]
    pub fn parse(text: &str) -> Result<Self, ()> {
        if text == "1.2.3" { Ok(Self) } else { Err(()) }
    }
}
"""
    return (name, version, app, producer, "src/lib.rs", source, source.replace("1.2.3", "4.5.6"),
            "tests/semver.rs", test, "#[test]\n#[ignore]\nfn version() {}\n")


def ruby():
    name, version = "rake", "13.3.1"
    app = {"Gemfile": f'source "https://rubygems.org"\ngem "rake", "{version}", require: false\ngem "minitest", "5.26.2"\ngem "rspec-core", "3.13.8"\n',
           "Gemfile.lock": (LOCKS / "Gemfile.lock").read_text()}
    producer = {"rake.gemspec": f"""Gem::Specification.new do |s|
  s.name = "rake"
  s.version = "{version}"
  s.summary = "Disposable invoice fixture"
  s.authors = ["Example"]
  s.files = ["lib/rake.rb", "lib/rake/version.rb"]
end
""", "lib/rake.rb": 'require_relative "rake/version"\n'}
    test = f"""require "minitest/autorun"
require "rake/version"

class InvoiceTest < Minitest::Test
  def test_version
    assert_equal "{version}", Rake::VERSION
  end
end
"""
    source = f'module Rake\n  VERSION = "{version}"\nend\n'
    return (name, version, app, producer, "lib/rake/version.rb", source, source.replace(version, "0.0.0"),
            "test/invoice_test.rb", test, test.replace("assert_equal", "skip\n    assert_equal"))


def demo(binary, root, fixture):
    eco = fixture.__name__
    name, version, app, producer, source, good, bad, path, test, empty = fixture()
    consumer, library = root / "consumer", root / "producer"
    app[path], producer[source] = test, good
    for directory, files in ((consumer, app), (library, producer)):
        directory.mkdir()
        git(directory, "init", "-q")
        for file, text in files.items():
            target = directory / file
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(text)
    commit(consumer, "Invoice tests")
    base = commit(library, "Working fixture")
    init_args = ["--ecosystem", eco, "--dir", str(consumer), "--package", name]
    target_args = [str(consumer), "--ecosystem", eco, "--package", name]
    execution = ["--allow-setup", "--release", version, "--cache-dir", str(root / "cache")]

    def check(expected, *args):
        result = subprocess.run([binary, *args], cwd=library, text=True, stdout=subprocess.PIPE)
        print(result.stdout.strip(), flush=True)
        report = json.loads(result.stdout)
        code = {"pass": 0, "discovered": 0, "written": 0, "preview": 0, "regression": 1}.get(expected, 2)
        if report["verdict"] != expected or result.returncode != code:
            raise RuntimeError(f"{eco}: expected {expected}, got {report['verdict']}")
        return report

    preview = check("preview", "init", *init_args)
    assert check("written", "init", "--write", *init_args)["preview"] == preview["preview"]
    commit(consumer, "Offer invoice tests")
    discovered = check("discovered", "discover", "--local", str(root), "--ecosystem", eco, "--package", name)
    execution += ["--expect-config", discovered["consumers"][0]["config_sha256"]]
    check("pass", "verify", *target_args, *execution)
    compare = ["check", *target_args, *execution]
    (library / source).write_text(good + "\n")
    check("pass", *compare)
    (library / source).write_text(bad)
    head = commit(library, "Deliberate incompatibility")
    regression = check("regression", *compare, "--offline-setup", "--base", base, "--head", head)
    assert [a["status"] for a in regression["execution"]["attempts"]] == ["pass", "fail", "fail", "pass"]
    assert not git(consumer, "status", "--porcelain")
    (consumer / path).write_text(empty)
    missing = check("setup_error", "verify", *target_args, "--offline-setup", *execution)
    assert "no matching cached" in missing["error"]
    check("skipped", "verify", *target_args, *execution)
    unused = {
        "npm": "import {test} from 'node:test'; test('unrelated', () => {});",
        "ruby": 'Bundler.require\nclass InvoiceTest < Minitest::Test\n  def test_one\n    assert true\n  end\nend\n',
        "go": 'package invoices\nimport "testing"\nfunc TestVersion(t *testing.T) {}\n',
        "rust": "#[test]\nfn version() {}\n",
    }
    (consumer / path).write_text(unused[eco])
    check("unverified_load", "verify", *target_args, *execution)
    if eco == "ruby":
        check("unverified_load", *compare)
        gemfile = consumer / "Gemfile"
        gemfile.write_text(app["Gemfile"].replace("require: false", "group: :tools"))
        check("unverified_load", *compare)
        gemfile.write_text(app["Gemfile"].replace("require: false", 'require: "rake/version"'))
        (consumer / path).write_text(test.replace('require "rake/version"', "Bundler.require"))
        check("pass", *compare, "--base", base, "--head", base)
        gemfile.write_text(app["Gemfile"])
    if eco == "npm":
        # A skipped entry cannot supply load evidence for another entry's tests.
        skipped = consumer / "test/skipped.test.js"
        skipped.write_text("import 'is-number';\n" + empty)
        check("unverified_load", "verify", *target_args, *execution)
        skipped.unlink()

        # npm ci can leave no node_modules when only the root package is locked.
        pkg = dict(name=name, version=version, main="index.js", files=["index.js"])
        (library / source).unlink()
        (library / "package.json").write_text(json.dumps(pkg))
        (library / "package-lock.json").write_text(json.dumps(dict(
            name=name, version=version, lockfileVersion=3, packages={"": dict(name=name, version=version)})))
        (library / "index.js").write_text("module.exports = () => true;")
        commit(library, "Standalone JavaScript fixture")
        (library / "index.js").write_text("module.exports = () => false;")
        (consumer / path).write_text("""import {before, describe, it} from 'node:test';
import isNumber from 'is-number';
describe('invoice', () => {
  before(() => { if (!isNumber(3)) throw new Error('fixture setup failed'); });
  it('quantity', () => {});
});
""")
        baseline, candidate = check("inconclusive", *compare)["execution"]["attempts"]
        assert baseline["status"] == "pass" and candidate["errors"] and not candidate["failed"]
        (consumer / path).write_text("""import {describe, it} from 'node:test';
import isNumber from 'is-number';
for (const label of ['units', 'price']) {
  describe(label, () => it('quantity', {skip: isNumber(3) === (label === 'units')}, () => {}));
}
""")
        baseline, candidate = check("inconclusive", *compare)["execution"]["attempts"]
        assert baseline["tests_sha256"] != candidate["tests_sha256"]
        assert all(a["passed"] == a["skipped"] == 1 for a in (baseline, candidate))
    (consumer / path).write_text(test)
    wrong = list(execution)
    wrong[wrong.index(version)] = "v0.0.1" if eco == "go" else "0.0.1"
    assert "Wrong upstream release" in check("setup_error", "verify", *target_args, *wrong)["error"]
    assert not git(consumer, "status", "--porcelain")
    if eco == "ruby":
        (consumer / "bin").mkdir()
        binstub = consumer / "bin/rspec"
        binstub.write_text("""#!/usr/bin/env ruby
require "bundler/setup"
ENV["INVOICE_SETUP"] = "1"
load Gem.bin_path("rspec-core", "rspec")
""")
        binstub.chmod(0o755)
        (consumer / "spec").mkdir()
        (consumer / "spec/spec_helper.rb").write_text('require "rake/version"\n')
        spec = consumer / "spec/invoice_spec.rb"
        spec.write_text(f"""RSpec.describe "invoice" do
  it("loads the selected release") {{ raise unless ENV["INVOICE_SETUP"] == "1" && Rake::VERSION == "{version}" }}
end
""")
        options = consumer / ".rspec"
        options.write_text("--require spec_helper\n")
        (consumer / ".commitkin.yml").write_text("""version: 1
ecosystem: ruby
setup:
  - bundle install
dependencies:
  rake: bin/rspec spec/*_spec.rb
  rspec-core: bundle exec rspec
""")
        verify = ["verify", *target_args, "--allow-setup", "--release", version]
        check("pass", *verify)
        spec.write_text('RSpec.describe("invoice") { it("runs") { raise unless Rake::VERSION } }\n')
        framework = ["verify", str(consumer), "--package", "rspec-core", "--allow-setup"]
        check("unverified_load", *framework)
        (consumer / "spec/spec_helper.rb").write_text('require "rspec/core"\nrequire "rake/version"\n')
        check("pass", *framework)
        options.write_text("--require spec_helper\n--dry-run\n")
        spec.write_text('RSpec.describe("invoice") { it("fails") { raise "failure" } }\n')
        dry = check("inconclusive", *verify)
        assert "RSpec dry runs" in dry["error"]


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    fixtures = {f.__name__: f for f in (npm, go, rust, ruby)}
    parser.add_argument("--ecosystem", choices=fixtures)
    args = parser.parse_args()
    os.environ.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
    for eco in ([args.ecosystem] if args.ecosystem else fixtures):
        with tempfile.TemporaryDirectory() as work:
            demo(args.binary.resolve(), Path(work), fixtures[eco])
