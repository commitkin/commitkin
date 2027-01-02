"""Unified isolated container worker for Commitkin Downstream CI.

Stages:
  producer_prepare  Download producer build-tool dependencies (optional, networked).
  producer_build    Build producer revision offline and emit immutable artifacts.tar.
  consumer_prepare  Download consumer dependencies once (networked).
  attempt           Apply coordinated producer package family, verify provenance,
                    run ordered phases, and emit structured JSON attempt evidence.
"""

import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import time

sys.path.insert(0, "/downstream")
import pm_js
import pm_ruby
from commands import BuildFailure, Unsupported

CONFIG = json.loads(os.environ["COMMITKIN_INPUT"])
ANSI_RE = re.compile(r"\x1b\[[0-9;]*m")
PRODUCER_DIR = Path("/tmp/producer")
CONSUMER_DIR = Path("/tmp/consumer")
SOURCE_DIR = Path("/tmp/source")
DEPS_DIR = Path("/tmp/deps")
ARTIFACTS_DIR = Path("/tmp/artifacts")


def unpack_tar(src: Path, dst: Path):
    dst.mkdir(parents=True, exist_ok=True)
    res = subprocess.run(["tar", "-xf", str(src), "--no-same-owner", "-C", str(dst)])
    if res.returncode != 0:
        raise RuntimeError(f"failed to unpack {src}")


def pack_dir_to_stream(src: Path, output):
    with tarfile.open(fileobj=output, mode="w|") as tf:
        tf.add(src, arcname=src.name)


def pm_module(ecosystem: str):
    if ecosystem in ("npm", "js", "ts"):
        return pm_js
    if ecosystem in ("ruby", "rubygems"):
        return pm_ruby
    raise RuntimeError(f"unsupported ecosystem {ecosystem}")


def fingerprint(obj) -> str:
    return hashlib.sha256(json.dumps(obj, sort_keys=True).encode()).hexdigest()


def node_identities(clean):
    tests = []
    parents = {}
    in_failing = False
    skip_failing_item = False
    for line in clean.splitlines():
        if line.startswith("✖ failing tests:"):
            in_failing = True
            skip_failing_item = False
            parents = {}
            continue
        if in_failing:
            if line.startswith("test at "):
                skip_failing_item = True
                continue
            if skip_failing_item and re.match(r"^\s*✖ .+ \([\d.]+ms\)", line):
                skip_failing_item = False
                continue
            if not line or line[0].isspace():
                continue
            in_failing = False
            skip_failing_item = False
            parents = {}
        if re.match(r"^(?:ℹ|#) duration_ms ", line) or line.startswith("TAP version "):
            parents = {}
            continue
        header = re.match(r"^(\s*)(?:▶ |# Subtest: )(.+)$", line)
        if header:
            depth = len(header[1])
            parents = {k: v for k, v in parents.items() if k < depth}
            parents[depth] = header[2]
            continue
        spec = re.match(r"^(\s*)[✔✖﹣] (.+) \([\d.]+ms\)(.*)$", line)
        tap = re.match(r"^(\s*)(?:not )?ok \d+ - (.+?)(\s+# (?:SKIP|TODO).*)?$", line)
        match = spec or tap
        if match:
            depth = len(match[1])
            path = [name for k, name in parents.items() if k < depth] + [match[2]]
            tests.append([path, bool(re.search(r"# (SKIP|TODO)", match[3] or ""))])
    return tests


def parse_test_metrics(output: str, exit_code: int, events: list) -> dict:
    """Extract normalized test counts, skipped counts, and failure summaries across common runners."""
    clean = ANSI_RE.sub("", output)
    passed = 0
    failed = 0
    skipped = 0
    failures = []
    recognized = False

    identities = [[e["test"], bool(e.get("skipped"))] for e in events if "test" in e]
    dry_run = any(e.get("dry_run") for e in events)
    # Node built-in test runner TAP/spec summary (aggregate across multiple test commands)
    m_tests = re.findall(r"(?m)^(?:ℹ|#) tests (\d+)\s*$", clean)
    m_pass = re.findall(r"(?m)^(?:ℹ|#) pass (\d+)\s*$", clean)
    m_fail = re.findall(r"(?m)^(?:ℹ|#) fail (\d+)\s*$", clean)
    if m_tests and len(m_tests) == len(m_pass) == len(m_fail):
        m_skip = re.findall(r"(?m)^(?:ℹ|#) skipped (\d+)\s*$", clean)
        m_todo = re.findall(r"(?m)^(?:ℹ|#) todo (\d+)\s*$", clean)
        m_suites = re.findall(r"(?m)^(?:ℹ|#) suites (\d+)\s*$", clean)
        total_tests = sum(int(v) for v in m_tests)
        passed = sum(int(v) for v in m_pass)
        failed = sum(int(v) for v in m_fail)
        skipped = sum(int(v) for v in m_skip) + sum(int(v) for v in m_todo)
        total_suites = sum(int(v) for v in m_suites)
        identities = node_identities(clean)
        recognized = (passed + failed + skipped == total_tests and
                      len(identities) == total_tests + total_suites)
        lines = clean.splitlines()
        for idx, ln in enumerate(lines):
            fm = re.match(r"^✖ (.+)$", ln)
            if not fm:
                continue
            title = fm.group(1).strip()
            if title == "failing tests:":
                continue
            detail = ""
            for nxt in lines[idx + 1 : idx + 6]:
                s = nxt.strip()
                if not s or s.startswith("at ") or s.startswith("ℹ") or s.startswith("✖") or s.startswith("✔"):
                    break
                if detail:
                    detail += " " + s
                else:
                    detail = s
                if "Error" in s or "Exception" in s or "Assertion" in s:
                    break
            entry = f"{title}: {detail}" if detail else title
            if entry not in failures:
                failures.append(entry)

    # Vitest summary: `Tests  3 passed (3)` / `Tests  1 failed | 2 passed (3)` / `2 skipped`
    if not recognized:
        m_v = re.search(r"(?m)^\s*Tests\s+([^\n]+)\(\d+\)\s*$", clean)
        if m_v:
            recognized = True
            identities = [[m[2], m[1] in ("↓", "-")] for m in re.finditer(
                r"(?m)^[ \t]*([✓×↓-]) (.+?)(?: +\d+ms)?$", clean)]
            line = m_v.group(1)
            mp = re.search(r"(\d+)\s+passed", line)
            mf = re.search(r"(\d+)\s+failed", line)
            ms = re.search(r"(\d+)\s+skipped", line)
            passed = int(mp.group(1)) if mp else 0
            failed = int(mf.group(1)) if mf else 0
            skipped = int(ms.group(1)) if ms else 0
            for fm in re.finditer(r"(?m)^\s*FAIL\s+(.+)$", clean):
                failures.append(fm.group(1).strip())

    # Jest summary: `Tests:       1 failed, 2 passed, 3 total`
    if not recognized:
        m_j = re.search(r"(?m)^Tests:\s+([^\n]+total)\s*$", clean)
        if m_j:
            recognized = True
            identities = [[m[2], m[1] in ("○", "✎")] for m in re.finditer(
                r"(?m)^[ \t]+([✓✕○✎]) (.+?)(?: \(\d+ ms\))?$", clean)]
            line = m_j.group(1)
            mp = re.search(r"(\d+)\s+passed", line)
            mf = re.search(r"(\d+)\s+failed", line)
            ms = re.search(r"(\d+)\s+skipped", line)
            passed = int(mp.group(1)) if mp else 0
            failed = int(mf.group(1)) if mf else 0
            skipped = int(ms.group(1)) if ms else 0

    # Playwright summary: `2 passed (1.5s)` / `1 failed`
    if not recognized:
        mp = re.search(r"(?m)^\s*(\d+)\s+passed\s+\(", clean)
        mf = re.search(r"(?m)^\s*(\d+)\s+failed\s*$", clean)
        ms = re.search(r"(?m)^\s*(\d+)\s+skipped\s*$", clean)
        if mp or mf or ms:
            recognized = True
            identities = [[m[2], m[1] == "-"] for m in re.finditer(
                r"(?m)^[ \t]*([✓✘-]) +\d+ (.+?)(?: \([\d.]+m?s\))?$", clean)]
            passed = int(mp.group(1)) if mp else 0
            failed = int(mf.group(1)) if mf else 0
            skipped = int(ms.group(1)) if ms else 0

    # Minitest summary: `3 runs, 5 assertions, 1 failures, 0 errors, 0 skips`
    if not recognized:
        mini = list(re.finditer(r"(?m)^\s*(\d+) runs?, (\d+) assertions?, (\d+) failures?, (\d+) errors?, (\d+) skips?\s*$", clean))
        if mini:
            recognized = True
            for m in mini:
                runs = int(m.group(1))
                f_cnt = int(m.group(3)) + int(m.group(4))
                s_cnt = int(m.group(5))
                failed += f_cnt
                skipped += s_cnt
                passed += max(0, runs - f_cnt - s_cnt)
            for fm in re.finditer(r"(?m)^\s*\d+\) (?:Failure|Error):\n([^\n]+)", clean):
                failures.append(fm.group(1).strip())

    # RSpec summary: `4 examples, 1 failure, 0 pending`
    if not recognized:
        rspec = list(re.finditer(r"(?m)^\s*(\d+) examples?, (\d+) failures?(?:, (\d+) pending)?\s*$", clean))
        if rspec:
            recognized = True
            for m in rspec:
                ex = int(m.group(1))
                f_cnt = int(m.group(2))
                s_cnt = int(m.group(3) or 0)
                failed += f_cnt
                skipped += s_cnt
                passed += max(0, ex - f_cnt - s_cnt)
            for fm in re.finditer(r"(?m)^\s*\d+\) (.+)$", clean):
                failures.append(fm.group(1).strip())

    # Generic error line extraction when structured summary wasn't found or failures list is empty
    if exit_code != 0 and not failures:
        for line in clean.splitlines():
            s = line.strip()
            if re.search(r"(?:Error|Exception|AssertionError|FAIL|Failure|expected .* to|Expected:|not equal)", s):
                failures.append(s[:240])
                if len(failures) >= 5:
                    break
        if not failures:
            tail = [ln.strip() for ln in clean.splitlines() if ln.strip()][-3:]
            if tail:
                failures.append(" | ".join(tail)[:400])

    # Extract concise failure locations (file:line)
    locations = []
    for lm in re.finditer(r"(?:[A-Za-z0-9_@.-]+/)*[A-Za-z0-9_@.-]+\.(?:rb|py|go|rs|[cm]?[jt]sx?):[0-9]+", clean):
        loc = lm.group(0)
        if loc not in locations:
            locations.append(loc)
        if len(locations) >= 5:
            break

    # Normalize failure signature (strip volatile timings / hex addresses / temp dirs)
    norm_failures = []
    for f in failures:
        nf = re.sub(r"\b\d+(?:\.\d+)?\s*(?:ms|s)\b", "<time>", f)
        nf = re.sub(r"0x[0-9a-fA-F]+", "<addr>", nf)
        norm_failures.append(nf.strip())

    if dry_run:
        passed = failed = skipped = 0
        identities = []
        recognized = False
    if not m_tests:
        recognized = (recognized and len(identities) == passed + failed + skipped
                      and sum(skip for _, skip in identities) == skipped)
    return {
        "identities": sorted(identities, key=json.dumps),
        "node_tests": sorted(e["node_test"] for e in events if "node_test" in e),
        "dry_run": dry_run,
        "recognized": recognized,
        "passed": passed,
        "failed": failed,
        "skipped": skipped,
        "failures": norm_failures,
        "locations": locations,
    }


def load_events(proof_path):
    if not proof_path.is_file():
        return []
    return [json.loads(line) for line in proof_path.read_text().splitlines() if line.strip()]


def expected_files(roots):
    expected = {}
    for package in roots:
        for key in ("root", "ext_root"):
            if not package.get(key):
                continue
            root = Path(package[key])
            for file in root.rglob("*"):
                if file.is_file() and not file.is_symlink() and "node_modules" not in file.relative_to(root).parts:
                    expected[(package["name"], str(file))] = pm_js.file_sha256(file)
    return expected


def read_load_proof(events, expected_binaries, expected):
    loaded_files = []
    loaded_packages = set()
    loaded_binaries = []
    binary_verified = True
    binary_errors = []

    for rec in events:
        pkg = rec.get("package")
        if not pkg:
            continue
        fp = rec["file"]
        sha = rec.get("sha256", "")
        if sha != expected.get((pkg, fp)):
            binary_verified = False
            binary_errors.append(f"loaded file {fp} does not match installed artifact")
            continue
        loaded_packages.add(pkg)
        if fp not in loaded_files:
            loaded_files.append(fp)
        if rec.get("binary"):
            loaded_binaries.append({"package": pkg, "file": fp, "sha256": sha})
            if sha not in expected_binaries.get(pkg, {}).values():
                binary_verified = False
                binary_errors.append(f"loaded binary {fp} does not match compiled build")

    return {
        "loaded_packages": sorted(loaded_packages),
        "loaded_files": loaded_files[:20],
        "loaded_binaries": loaded_binaries[:10],
        "binary_verified": binary_verified,
        "binary_errors": binary_errors,
    }


def callback_for(phase, bridge):
    name = {"before_build": "beforeBuild", "before_test": "beforeTest"}.get(phase, phase)
    if bridge and bridge.get("callbacks", {}).get(name):
        return name
    return None


def run_phase_commands(phase: str, commands: list, workdir: Path, env: dict, timeout_sec: float, bridge_ctx: dict = None) -> dict:
    start = time.monotonic()
    combined = []
    ran = []
    exit_code = 0
    timed_out = False

    # Invoke runInRepo callback if present for this phase
    if callback := callback_for(phase, bridge_ctx):
        cb_cmd = ["node", "/downstream/run_in_repo_bridge.mjs", "callback", str(SOURCE_DIR), bridge_ctx["suite_file"], callback, str(workdir)]
        ran.append(f"callback:{callback}")
        try:
            res = subprocess.run(cb_cmd, cwd=workdir, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=timeout_sec)
            combined.append(res.stdout or "")
            if res.stdout:
                sys.stderr.write(res.stdout)
            if res.returncode == 4:
                raise Unsupported(f"{callback}: {res.stdout[-1000:]}")
            if res.returncode != 0:
                return {
                    "phase": phase,
                    "commands": ran,
                    "exit_code": res.returncode,
                    "timed_out": False,
                    "elapsed_ms": int((time.monotonic() - start) * 1000),
                    "output": "\n".join(combined),
                }
        except subprocess.TimeoutExpired as exc:
            out = (exc.stdout or "") if isinstance(exc.stdout, str) else ""
            combined.append(out)
            return {
                "phase": phase,
                "commands": ran,
                "exit_code": 124,
                "timed_out": True,
                "elapsed_ms": int((time.monotonic() - start) * 1000),
                "output": "\n".join(combined),
            }

    for cmd in commands:
        cmd_cwd = (workdir / cmd["workdir"]).resolve() if cmd.get("workdir") else workdir
        cmd_env = dict(env)
        if cmd.get("env"):
            cmd_env.update(cmd["env"])
        per_timeout = cmd.get("timeout_sec") or timeout_sec
        if cmd.get("argv"):
            argv = cmd["argv"]
            label = " ".join(argv)
        else:
            argv = ["sh", "-ec", cmd["shell"]]
            label = cmd["shell"]
        ran.append(label)
        try:
            res = subprocess.run(argv, cwd=cmd_cwd, env=cmd_env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=per_timeout)
            if res.stdout:
                combined.append(res.stdout)
                sys.stderr.write(res.stdout)
            if res.returncode != 0:
                exit_code = res.returncode
                break
        except subprocess.TimeoutExpired as exc:
            timed_out = True
            exit_code = 124
            out = (exc.stdout or "") if isinstance(exc.stdout, str) else ""
            if out:
                combined.append(out)
            break

    return {
        "phase": phase,
        "commands": ran,
        "exit_code": exit_code,
        "timed_out": timed_out,
        "elapsed_ms": int((time.monotonic() - start) * 1000),
        "output": "\n".join(combined),
    }


def main(stage: str, output):
    eco = CONFIG["ecosystem"]
    pm = pm_module(eco)

    if stage == "producer_prepare":
        unpack_tar(Path("/inputs/producer.tar"), Path("/tmp"))
        pm.producer_prepare(PRODUCER_DIR, DEPS_DIR, CONFIG)
        pack_dir_to_stream(DEPS_DIR, output)
        return

    if stage == "producer_build":
        unpack_tar(Path("/inputs/producer.tar"), Path("/tmp"))
        if Path("/inputs/producer_deps.tar").is_file():
            unpack_tar(Path("/inputs/producer_deps.tar"), Path("/tmp"))
        out_dir = Path("/tmp/artifacts")
        pm.producer_build(PRODUCER_DIR, DEPS_DIR, out_dir, CONFIG)
        pack_dir_to_stream(out_dir, output)
        return

    if stage == "consumer_prepare":
        unpack_tar(Path("/inputs/consumer.tar"), Path("/tmp"))
        workdir = (CONSUMER_DIR / (CONFIG.get("workdir") or ".")).resolve()
        bridge = CONFIG.get("bridge")
        if bridge:
            unpack_tar(Path("/inputs/source.tar"), Path("/tmp"))
            commands = bridge.get("before_install") or []
            env = {**os.environ, **pm_js.base_pm_env(DEPS_DIR, offline=False), **(CONFIG.get("env") or {})}
            DEPS_DIR.mkdir(exist_ok=True)
            pm_js.prepare_manager(CONFIG["package_manager"], workdir, DEPS_DIR, env)
            before = run_phase_commands("beforeInstall", commands, workdir, env, CONFIG["timeout_sec"], bridge)
            if before["timed_out"]:
                raise subprocess.TimeoutExpired("beforeInstall", CONFIG["timeout_sec"])
            if before["exit_code"]:
                raise RuntimeError("beforeInstall failed")
        info = pm.consumer_prepare(workdir, DEPS_DIR, CONFIG)
        (DEPS_DIR / "prepare_info.json").write_text(json.dumps(info))
        # Save the resulting worktree, including setup-created files and deletions.
        with tarfile.open(fileobj=output, mode="w|") as tf:
            tf.add(DEPS_DIR, arcname="deps")
            tf.add(CONSUMER_DIR, arcname="consumer")
        return

    if stage == "attempt":
        unpack_tar(Path("/inputs/prepared.tar"), Path("/tmp"))
        unpack_tar(Path("/inputs/artifacts.tar"), Path("/tmp"))
        if Path("/inputs/source.tar").is_file():
            unpack_tar(Path("/inputs/source.tar"), Path("/tmp"))

        workdir = (CONSUMER_DIR / (CONFIG.get("workdir") or ".")).resolve()
        manifest = json.loads((ARTIFACTS_DIR / "artifact_manifest.json").read_text())

        # Apply the coordinated producer package family BEFORE the first consuming step
        override_info = pm.apply_overrides(
            workdir,
            DEPS_DIR,
            ARTIFACTS_DIR,
            manifest,
            CONFIG.get("selected_packages") or [],
            CONFIG,
        )

        # Configure runtime provenance preload hook (Node or Ruby)
        env = os.environ.copy()
        env.update(override_info.get("env") or {})
        if CONFIG.get("env"):
            env.update(CONFIG["env"])

        expected = expected_files(override_info["verified_roots"])
        env["COMMITKIN_TARGET_ROOTS"] = json.dumps(override_info.get("verified_roots") or [])

        if eco in ("npm", "js", "ts"):
            existing_opts = env.get("NODE_OPTIONS", "").strip()
            preload = "--import=/downstream/verify_node_load.mjs"
            env["NODE_OPTIONS"] = f"{existing_opts} {preload}".strip()
        elif eco in ("ruby", "rubygems"):
            existing_opts = env.get("RUBYOPT", "").strip()
            preload = "-r/downstream/verify_ruby_load.rb"
            env["RUBYOPT"] = f"{existing_opts} {preload}".strip()

        timeout_sec = CONFIG.get("timeout_sec") or 600
        bridge_ctx = CONFIG.get("bridge")

        # Execute patchFiles callback if present from runInRepo
        phases_plan = [
            ("patchFiles", []),
            ("before_build", CONFIG.get("before_build") or []),
            ("build", CONFIG.get("build") or []),
            ("before_test", CONFIG.get("before_test") or []),
            ("test", CONFIG.get("test") or []),
            ("after_test", CONFIG.get("after_test") or []),
        ]

        has_test_phase = bool(CONFIG.get("test")) or bool((bridge_ctx or {}).get("callbacks", {}).get("test"))
        has_build_phase = bool(CONFIG.get("build")) or bool((bridge_ctx or {}).get("callbacks", {}).get("build"))
        check_kind = "test" if has_test_phase else ("build_only" if has_build_phase else "empty")

        phase_results = []
        failed_phase = ""
        timed_out = False
        final_code = 0
        test_output = ""
        build_output = ""

        events = []
        for phase_name, cmds in phases_plan:
            has_cb = callback_for(phase_name, bridge_ctx)
            if not cmds and not has_cb:
                continue
            proof_path = Path(f"/tmp/commitkin-{phase_name}-proof.jsonl")
            proof_path.unlink(missing_ok=True)
            env["COMMITKIN_LOAD_PROOF"] = str(proof_path)
            pr = run_phase_commands(phase_name, cmds, workdir, env, timeout_sec, bridge_ctx=bridge_ctx)
            if phase_name == ("test" if has_test_phase else "build"):
                events = load_events(proof_path)
            phase_results.append({
                "phase": pr["phase"],
                "commands": pr["commands"],
                "exit_code": pr["exit_code"],
                "timed_out": pr["timed_out"],
                "elapsed_ms": pr["elapsed_ms"],
            })
            if phase_name == "build":
                build_output += pr["output"]
            if phase_name == "test":
                test_output += pr["output"]
            if pr["exit_code"] != 0:
                failed_phase = phase_name
                final_code = pr["exit_code"]
                timed_out = pr["timed_out"]
                if not test_output and phase_name != "build":
                    test_output = pr["output"]
                if phase_name != "after_test":
                    break

        metrics_src = build_output if failed_phase == "build" or check_kind == "build_only" else test_output
        if not timed_out:
            final = pm.verify_installation(*override_info["verification_args"])
            for key in ("installed_sha256", "dependencies_sha256"):
                if final[key] != override_info[key]:
                    raise RuntimeError(f"{key} changed during consumer commands")
            override_info = final

        metrics = parse_test_metrics(metrics_src, final_code, events)
        if metrics["dry_run"]:
            raise Unsupported("RSpec dry run did not execute examples")
        proof = read_load_proof(events, override_info.get("native_binaries") or {}, expected)

        # Compute tests_sha256 for comparability (structure of what ran/skipped)
        tests_sig = fingerprint({
            "check_kind": check_kind,
            "recognized": metrics["recognized"],
            "identities": metrics["identities"],
            "node_tests": metrics["node_tests"],
            "total_executed": metrics["passed"] + metrics["failed"],
            "skipped": metrics["skipped"],
            "phases": [p["phase"] for p in phase_results if p["phase"] in ("build", "test")],
            "commands": [p["commands"] for p in phase_results if p["phase"] in ("build", "test")],
        })

        record = {
            "check_kind": check_kind,
            "package_manager": override_info["package_manager"],
            "manifest_sha256": manifest["manifest_sha256"],
            "runtime_abi": manifest.get("runtime_abi", ""),
            "installed_sha256": override_info["installed_sha256"],
            "dependencies_sha256": override_info["dependencies_sha256"],
            "substituted": override_info["substituted"],
            "native_binaries": override_info.get("native_binaries") or {},
            "loaded_packages": proof["loaded_packages"],
            "loaded_files": proof["loaded_files"],
            "loaded_binaries": proof["loaded_binaries"],
            "binary_verified": proof["binary_verified"],
            "binary_errors": proof["binary_errors"],
            "phases": phase_results,
            "failed_phase": failed_phase,
            "timed_out": timed_out,
            "exit_code": final_code,
            "recognized_tests": metrics["recognized"],
            "passed": metrics["passed"],
            "failed": metrics["failed"],
            "skipped": metrics["skipped"],
            "failures": metrics["failures"],
            "locations": metrics["locations"],
            "tests_sha256": tests_sig,
            "output_tail": (metrics_src or "")[-4096:],
        }
        output.write(json.dumps(record).encode("utf-8"))
        return

    raise RuntimeError(f"unknown stage: {stage}")


if __name__ == "__main__":
    with os.fdopen(os.dup(1), "wb") as output:
        os.dup2(2, 1)
        try:
            main(sys.argv[1], output)
        except Exception as exc:
            sys.stderr.write(f"COMMITKIN_WORKER_ERROR: {exc}\n")
            if isinstance(exc, BuildFailure):
                sys.exit(3)
            if isinstance(exc, Unsupported):
                sys.exit(4)
            if isinstance(exc, subprocess.TimeoutExpired):
                sys.exit(124)
            sys.exit(2)
