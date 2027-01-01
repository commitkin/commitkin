"""Unit tests for reusable downstream adapter helpers without Docker."""
import json
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest import mock

ADAPTER_DIR = Path(__file__).resolve().parent / "assets/downstream"
ASSETS_DIR = Path(__file__).resolve().parent / "assets"
sys.path.insert(0, str(ADAPTER_DIR))
sys.path.insert(0, str(ASSETS_DIR))
os.environ.setdefault("COMMITKIN_INPUT", json.dumps({
    "ecosystem": "rust",
    "package": "example-measures",
    "runtime": "1.100.1",
    "workdir": ".",
    "setup": [],
    "tests": ["cargo", "test"],
    "build": [],
    "release": "",
}))

import run as downstream_run  # noqa: E402
sys.modules["run"] = downstream_run
import crates  # noqa: E402
import gems  # noqa: E402
import packages  # noqa: E402


class PackagesHelperTest(unittest.TestCase):
    def test_has_typescript_source_ignores_configs_tests_and_declarations(self):
        with tempfile.TemporaryDirectory() as tmp:
            cwd = Path.cwd()
            os.chdir(tmp)
            try:
                (Path(tmp) / "index.js").write_text("module.exports = 1;\n")
                (Path(tmp) / "index.d.ts").write_text("export default 1;\n")
                (Path(tmp) / "vitest.config.ts").write_text("export default {};\n")
                (Path(tmp) / "test").mkdir()
                (Path(tmp) / "test/basic.test.ts").write_text("export {};\n")
                (Path(tmp) / "foo.spec.ts").write_text("export {};\n")
                self.assertFalse(packages.has_typescript_source())

                (Path(tmp) / "src").mkdir()
                (Path(tmp) / "src/index.ts").write_text("export const x = 1;\n")
                self.assertTrue(packages.has_typescript_source())
            finally:
                os.chdir(cwd)

    def test_tsconfig_out_dir_resolves_safe_relative_paths_only(self):
        with tempfile.TemporaryDirectory() as tmp:
            cwd = Path.cwd()
            os.chdir(tmp)
            try:
                (Path(tmp) / "tsconfig.json").write_text(json.dumps({"compilerOptions": {"outDir": "lib"}}))
                self.assertEqual(packages.tsconfig_out_dir(), Path("lib"))

                for bad in ("../outside", "/tmp/out", "."):
                    (Path(tmp) / "tsconfig.json").write_text(json.dumps({"compilerOptions": {"outDir": bad}}))
                    self.assertIsNone(packages.tsconfig_out_dir())
            finally:
                os.chdir(cwd)


class CratesHelperTest(unittest.TestCase):
    def _run_crates_test(self, target_name, nm_output, report_override=None):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            root = base / "consumer"
            dep_root = base / "crate"
            build_app = base / "build-app"
            root.mkdir()
            dep_root.mkdir()
            (dep_root / "Cargo.toml").write_text(f'[package]\nname="{target_name}"\nversion="1.0.0"\n')
            (dep_root / "src").mkdir()
            (dep_root / "src/lib.rs").write_text("pub fn f() {}\n")
            (root / "Cargo.toml").write_text('[package]\nname="app"\nversion="1.0.0"\n')
            (root / "tests").mkdir()
            (root / "tests/foo_bar.rs").write_text("#[test] fn parse() {}\n")

            graph = {
                "packages": [{
                    "name": target_name,
                    "version": "1.0.0",
                    "source": "registry+https://github.com/rust-lang/crates.io-index",
                    "manifest_path": str(dep_root / "Cargo.toml"),
                    "targets": [{"name": target_name, "kind": ["lib"]}],
                }],
                "resolve": {"root": "app"},
            }
            fake_cargo = types.SimpleNamespace(
                REGISTRY="registry+https://github.com/rust-lang/crates.io-index",
                TARGET=dep_root,
                metadata=lambda *args: graph,
                graph_evidence=lambda g, n, r: ("deps-digest", "1.0.0"),
            )

            def fake_run_tests(host, patch, tests, harness, migration_target=None, observe=None):
                if report_override is not None:
                    return report_override
                observe({"name": "app"}, "/tmp/bin", True, [("test_it", "ok")],
                        "test test_it ... ok\ntest result: ok. 1 passed; 0 failed; 0 ignored;", 0)
                return {"passed": ["app::test_it"], "failures": [], "skipped": 0}

            fake_cargo.run_tests = fake_run_tests
            cwd = Path.cwd()
            os.chdir(root)
            try:
                with (
                    mock.patch.object(crates, "ROOT", root),
                    mock.patch.object(crates, "BUILD_APP", build_app),
                    mock.patch.object(crates, "NAME", target_name),
                    mock.patch.object(crates, "CHANGE", base / "missing.crate"),
                    mock.patch.object(crates, "selection", return_value=("x86_64-unknown-linux-gnu", [], [], [], graph, graph["packages"][0])),
                    mock.patch.object(crates, "run", return_value=nm_output.format(dep=dep_root, app=build_app)),
                    mock.patch.dict(sys.modules, {"cargo_suite": fake_cargo}),
                ):
                    return crates.test("1.0.0")
            finally:
                os.chdir(cwd)

    def test_hyphenated_crate_matches_underscored_symbol_and_rejects_submodule(self):
        result = self._run_crates_test("foo-bar", "0000000000001000 T foo_bar::parse\t{dep}/src/lib.rs:1\n")
        self.assertEqual(len(result["loaded"]), 1)

        false_match = self._run_crates_test("foo-bar", "0000000000001000 T consumer::foo_bar::parse\t{dep}/src/lib.rs:1\n")
        self.assertEqual(false_match["loaded"], [])

    def test_same_named_test_or_unknown_source_is_not_linkage(self):
        for location in ("\t{app}/tests/foo_bar.rs:1", ""):
            result = self._run_crates_test("foo-bar", "0000000000001000 T foo_bar::parse" + location)
            self.assertEqual(result["loaded"], [])

    def test_compile_failure_raises_clear_error(self):
        with self.assertRaisesRegex(ValueError, "Downstream compilation failed.*E0599"):
            self._run_crates_test(
                "foo-bar",
                "",
                report_override={"passed": [], "failures": ["Downstream build failed · app · E0599"], "skipped": 0},
            )


class GemsHelperTest(unittest.TestCase):
    def test_parse_test_command_handles_rails_ruby_and_rspec_forms(self):
        self.assertEqual(
            gems.parse_test_command(["bin/rails", "db:test:prepare", "test"]),
            ("rails", True, ["bundle", "exec", "ruby", "-Ilib:test"], []),
        )
        self.assertEqual(
            gems.parse_test_command(["bundle", "exec", "rails", "test", "test/models"]),
            ("rails", False, ["bundle", "exec", "ruby", "-Ilib:test"], ["test/models"]),
        )
        self.assertEqual(
            gems.parse_test_command(["bundle", "exec", "ruby", "-Ilib:test", "test/**/*_test.rb"]),
            ("ruby", False, ["bundle", "exec", "ruby", "-Ilib:test"], ["test/**/*_test.rb"]),
        )
        self.assertEqual(
            gems.parse_test_command(["bundle", "exec", "rspec", "spec/models"]),
            ("rspec", False, ["bundle", "exec", "rspec"], ["spec/models"]),
        )
        self.assertEqual(
            gems.parse_test_command(["bin/rspec"]),
            ("rspec", False, ["bin/rspec"], []),
        )

    def test_resolve_test_files_for_rails_excludes_system_and_expands_dirs(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            for rel in (
                "test/models/invoice_test.rb",
                "test/lib/rates_test.rb",
                "test/system/checkout_test.rb",
                "test/dummy/test/ignored_test.rb",
                "test/fixtures/files/sample_test.rb",
            ):
                p = root / rel
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_text("# test\n")

            default_files = gems.resolve_test_files(root, root, [], rails=True)
            self.assertEqual(
                [p.relative_to(root).as_posix() for p in default_files],
                ["test/lib/rates_test.rb", "test/models/invoice_test.rb"],
            )

            dir_files = gems.resolve_test_files(root, root, ["test/models"], rails=True)
            self.assertEqual(
                [p.relative_to(root).as_posix() for p in dir_files],
                ["test/models/invoice_test.rb"],
            )

    def test_rails_db_prepare_runs_before_minitest(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            root = base / "consumer"
            gem_root = base / "gem"
            results_file = base / "results.json"
            root.mkdir()
            gem_root.mkdir()
            (gem_root / "lib.rb").write_text("module ExampleGem; end\n")
            (root / "test/models").mkdir(parents=True)
            test_file = root / "test/models/invoice_test.rb"
            test_file.write_text("# test\n")
            results_file.write_text(json.dumps({"passed": ["InvoiceTest#test_ok"], "failed": [], "skipped": [], "failures": [], "loaded": [str(gem_root / "lib.rb")]}))

            calls = []

            def fake_run(*args):
                calls.append(list(args))
                return ""

            def fake_subproc(cmd, env=None):
                calls.append(list(cmd))
                Path("/tmp/results.json").write_text(results_file.read_text())
                return types.SimpleNamespace(returncode=0)

            active = {"version": "1.0.0", "registry": True, "root": str(gem_root), "dependencies": "dep-hash"}
            cwd = Path.cwd()
            os.chdir(root)
            try:
                with (
                    mock.patch.object(gems, "ROOT", root),
                    mock.patch.object(gems, "NAME", "example-gem"),
                    mock.patch.object(gems, "CHANGE", base / "missing.gem"),
                    mock.patch.object(gems, "TESTS", ["bin/rails", "db:test:prepare", "test"]),
                    mock.patch.object(gems, "inspect", return_value=active),
                    mock.patch.object(gems, "run", side_effect=fake_run),
                    mock.patch.object(gems.subprocess, "run", side_effect=fake_subproc),
                ):
                    out = gems.test("1.0.0")
            finally:
                os.chdir(cwd)
                Path("/tmp/results.json").unlink(missing_ok=True)

            self.assertEqual(calls[:3], [
                ["git", "-C", str(root), "init", "-q", "--initial-branch=main"],
                ["git", "-C", str(root), "add", "-f", "."],
                ["git", "-C", str(root), "-c", "user.name=Commitkin", "-c", "user.email=commitkin@invalid",
                 "-c", "commit.gpgsign=false", "commit", "-q", "-m", "snapshot"],
            ])
            self.assertEqual(calls[3], ["bundle", "exec", "rails", "db:test:prepare"])
            self.assertEqual(calls[4][:6], ["bundle", "exec", "ruby", "-Ilib:test", gems.HELPER, "test"])
            self.assertIn(str(test_file), calls[4])
            self.assertEqual(out["passed"], ["InvoiceTest#test_ok"])

    def test_rspec_runs_rails_db_prepare_and_formatter(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            root = base / "consumer"
            gem_root = base / "gem"
            root.mkdir()
            gem_root.mkdir()
            (gem_root / "lib.rb").write_text("module ExampleGem; end\n")
            (root / ".git").mkdir()
            (root / "config").mkdir()
            (root / "config/application.rb").write_text("module App; end\n")
            (root / "config/database.yml").write_text("test:\n  adapter: postgresql\n")
            (root / "spec/models").mkdir(parents=True)
            (root / "spec/models/invoice_spec.rb").write_text("# spec\n")

            calls = []

            def fake_run(*args):
                calls.append(list(args))
                return ""

            def fake_subproc(cmd, env=None):
                calls.append(list(cmd))
                self.assertEqual(env.get("COMMITKIN_RSPEC"), "1")
                self.assertEqual(env["XDG_CONFIG_HOME"], "/adapter")
                self.assertEqual((ADAPTER_DIR / "rspec/options").read_text().strip(), "--require " + gems.HELPER)
                Path("/tmp/results.json").write_text(json.dumps({
                    "passed": ["./spec/models/invoice_spec.rb[1:1]"],
                    "failed": [],
                    "skipped": [],
                    "failures": [],
                    "loaded": [str(gem_root / "lib.rb")],
                }))
                return types.SimpleNamespace(returncode=0)

            active = {"version": "1.0.0", "registry": True, "root": str(gem_root), "dependencies": "dep-hash"}
            cwd = Path.cwd()
            os.chdir(root)
            try:
                with (
                    mock.patch.object(gems, "ROOT", root),
                    mock.patch.object(gems, "NAME", "example-gem"),
                    mock.patch.object(gems, "CHANGE", base / "missing.gem"),
                    mock.patch.object(gems, "TESTS", ["bundle", "exec", "rspec", "spec/models"]),
                    mock.patch.object(gems, "inspect", return_value=active),
                    mock.patch.object(gems, "run", side_effect=fake_run),
                    mock.patch.object(gems.subprocess, "run", side_effect=fake_subproc),
                ):
                    out = gems.test("1.0.0")
            finally:
                os.chdir(cwd)
                Path("/tmp/results.json").unlink(missing_ok=True)

            self.assertEqual(calls[0], ["bundle", "exec", "rails", "db:test:prepare"])
            self.assertEqual(calls[1], ["bundle", "exec", "rspec", "--format", "CommitkinRSpecFormatter", "spec/models"])
            self.assertEqual(out["passed"], ["./spec/models/invoice_spec.rb[1:1]"])

    def test_rspec_expands_globs_and_validates_each_match(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve() / "consumer"
            specs = root / "spec/models"
            specs.mkdir(parents=True)
            for name in ("rates_spec.rb", "invoice_spec.rb"):
                (specs / name).touch()
            selectors = ["spec/models/*_spec.rb"]
            self.assertEqual(gems.resolve_rspec_targets(root, root, selectors),
                             ["spec/models/invoice_spec.rb", "spec/models/rates_spec.rb"])
            with self.assertRaisesRegex(ValueError, "invalid RSpec target"):
                gems.resolve_rspec_targets(root, root, ["spec/missing/*_spec.rb"])
            outside = root.parent / "outside_spec.rb"
            outside.touch()
            (specs / "outside_spec.rb").symlink_to(outside)
            with self.assertRaisesRegex(ValueError, "invalid RSpec target"):
                gems.resolve_rspec_targets(root, root, selectors)


if __name__ == "__main__":
    unittest.main()
