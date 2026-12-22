"""Exercise Cargo and wrapper evidence together without a Docker daemon."""
import json
from pathlib import Path
import tempfile
import unittest

from assets import cargo_suite as suite


class CargoEvidenceTest(unittest.TestCase):
    def setUp(self):
        self.script = dict(reason="compiler-artifact", package_id="dep", manifest_path="/dep/Cargo.toml",
                           target=dict(kind=["custom-build"]))
        self.executed = dict(reason="build-script-executed", package_id="dep", out_dir="/scratch")
        self.finished = dict(reason="build-finished", success=True)
        self.messages = [self.script, self.executed, self.finished]
        self.library = dict(kind="compile", name="prices", manifest=str(suite.TARGET), key="/deps/prices",
                            externs=[], test=False, status=0, errors=[])
        self.probe = dict(self.library, name="probe", manifest="/dep", key="/scratch/probe", status=1)
        self.app = dict(self.library, name="shop", manifest=str(Path.cwd()), key="/deps/shop",
                        test=True, externs=["/deps/libprices.rlib"])
        self.test = dict(kind="test", binary="/deps/shop", status=0,
                         output="test total ... ok\ntest result: ok. 1 passed; 0 failed; 0 ignored;")
        self.events = [self.library, self.probe, self.app, self.test]

    def evaluate(self, code, messages, events, **options):
        with tempfile.TemporaryDirectory() as directory:
            suite.RECORDS = Path(directory)
            for event in events:
                suite.event(event)
            return suite.evaluate(code, b"\n".join(json.dumps(m).encode() for m in messages), **options)

    def test_migration_tracks_identities_and_skips_only_with_linkage(self):
        target = Path("/store/registry/target")
        library = dict(self.library, manifest=str(target))
        output = "test total ... ok\ntest shipping ... ignored\ntest result: ok. 1 passed; 0 failed; 1 ignored;"
        events = [library, self.app, dict(self.test, output=output)]
        report = self.evaluate(0, self.messages, events, migration_target=target)
        self.assertEqual(report, dict(passed=["shop::total"], failures=[], skipped=1))
        with self.assertRaises(suite.SetupError):
            self.evaluate(0, self.messages, events, migration_target=Path("/store/other"))

    def test_only_completed_script_outputs_from_the_same_package_are_exempt(self):
        self.assertEqual(self.evaluate(0, self.messages, self.events), dict(passed=1, failures=[]))
        for messages in [
            [], [self.script, self.executed], [self.executed, self.finished], [self.script, self.finished],
            [self.script, dict(self.executed, package_id="other"), self.finished],
            [self.script, dict(self.executed, out_dir="/elsewhere"), self.finished],
            [self.script, self.executed, dict(self.finished, success=False)],
        ]:
            with self.subTest(messages=messages), self.assertRaises(suite.SetupError):
                self.evaluate(0, messages, self.events)

    def test_probes_cannot_supply_coverage_or_hide_inconsistent_evidence(self):
        for events in [
            self.events[:-1], self.events[1:], self.events + [dict(self.probe, manifest="/elsewhere")],
            self.events + [dict(self.probe, status=101)], self.events + [dict(self.probe, test=True)],
            self.events + [dict(self.app, status=1)],
            [self.library, self.probe, dict(self.app, manifest="/elsewhere"), self.test],
            [self.library, dict(self.probe, status=0, externs=self.app["externs"]),
             dict(self.app, externs=["/scratch/libprobe.rlib"]), self.test],
            [*self.events[:-1], dict(self.test, binary="/deps/other")],
            [*self.events[:-1], dict(self.test, output="test result: ok. 0 passed; 0 failed; 0 ignored;")],
            [*self.events[:-1], dict(self.test, output=self.test["output"].replace("1 passed", "2 passed"))],
        ]:
            with self.subTest(events=events), self.assertRaises(suite.SetupError):
                self.evaluate(0, self.messages, events)

    def test_failed_assertion_requires_a_successful_build_and_matching_exit(self):
        output = ("test total ... FAILED\n---- total stdout ----\nassertion failed\n"
                  "failures:\n    total\ntest result: FAILED. 0 passed; 1 failed; 0 ignored;")
        failure = dict(self.test, output=output, status=101)
        events = [*self.events[:-1], failure]
        report = self.evaluate(101, self.messages, events)
        self.assertEqual(report, dict(passed=0, failures=["shop::total · assertion failed"]))
        with self.assertRaises(suite.SetupError):
            self.evaluate(101, [self.script, self.executed, dict(self.finished, success=False)], events)
        with self.assertRaises(suite.SetupError):
            self.evaluate(101, self.messages, [*self.events[:-1], dict(failure, status=0)])
        with self.assertRaises(suite.SetupError):
            self.evaluate(0, self.messages, events)

    def test_failed_build_requires_a_linked_consumer_error(self):
        messages = [self.script, self.executed, dict(self.finished, success=False)]
        failed = dict(self.app, status=1, errors=["src/lib.rs:1:1: E0599 missing method"])
        events = [self.library, self.probe, failed]
        report = self.evaluate(101, messages, events)
        self.assertEqual(report["failures"], ["Downstream build failed · shop · src/lib.rs:1:1: E0599 missing method"])
        for failure in [dict(failed, manifest="/dep"), dict(failed, externs=[]), dict(failed, errors=[])]:
            with self.subTest(failure=failure), self.assertRaises(suite.SetupError):
                self.evaluate(101, messages, [self.library, self.probe, failure])


if __name__ == "__main__":
    unittest.main()
