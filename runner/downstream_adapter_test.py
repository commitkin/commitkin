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


if __name__ == "__main__":
    unittest.main()
