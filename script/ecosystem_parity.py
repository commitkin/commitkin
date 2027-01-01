#!/usr/bin/env python3
"""
Resumable Reference vs Commitkin parity harness for the 107 Ecosystem CI suites.

Persists every completed (ecosystem, suite, variant) record to disk immediately so
long runs can be safely interrupted and resumed with zero lost progress.
"""

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

ECOSYSTEM_META = {
    "svelte": {
        "producer_repo": "sveltejs/svelte",
        "ref_dir_name": "svelte-ecosystem-ci",
        "default_branch": "main",
        "node_default": "26",
        "suite_nodes": {"storybook": "24", "svelte-loader": "24"},
        "suite_timeouts": {"sveltia-cms": 3600},
        "default_timeout": 1800,
    },
    "vitest": {
        "producer_repo": "vitest-dev/vitest",
        "ref_dir_name": "vitest-ecosystem-ci",
        "default_branch": "main",
        "node_default": "22",
        "suite_nodes": {},
        "suite_timeouts": {},
        "default_timeout": 3600,
    },
    "vite": {
        "producer_repo": "vitejs/vite",
        "ref_dir_name": "vite-ecosystem-ci",
        "default_branch": "main",
        "node_default": "26",
        "suite_nodes": {},
        "suite_timeouts": {},
        "default_timeout": 1800,
    },
    "vue": {
        "producer_repo": "vuejs/core",
        "ref_dir_name": "vue-ecosystem-ci",
        "default_branch": "main",
        "node_default": "24",
        "suite_nodes": {},
        "suite_timeouts": {},
        "default_timeout": 3600,
    },
    "nuxt": {
        "producer_repo": "nuxt/nuxt",
        "ref_dir_name": "nuxt-ecosystem-ci",
        "default_branch": "4.x",
        "node_default": "24",
        "suite_nodes": {},
        "suite_timeouts": {},
        "default_timeout": 1800,
    },
}


def dockerfile_image_tag(node_major: str) -> str:
    df = (ROOT / "runner/assets/ecosystem/Dockerfile.ubuntu24").read_bytes()
    digest = hashlib.sha256(df).hexdigest()[:12]
    return f"commitkin-ecosystem-u24-node{node_major}:{digest}"


def resolve_git_sha(repo: str, ref: str) -> str:
    url = f"https://github.com/{repo}.git"
    out = subprocess.check_output(
        ["git", "ls-remote", url, f"refs/heads/{ref}", ref],
        text=True,
        stderr=subprocess.STDOUT,
    ).strip()
    for line in out.splitlines():
        parts = line.split()
        if len(parts) >= 2 and len(parts[0]) == 40:
            return parts[0]
    raise RuntimeError(f"Could not resolve {repo}@{ref}: {out}")


def load_provenance(eco: str) -> dict:
    return json.loads((ROOT / "ecosystems" / eco / "PROVENANCE.json").read_text())


def record_path(out_dir: Path, eco: str, variant: str, suite: str) -> Path:
    return out_dir / "records" / eco / variant / f"{suite}.json"


def run_commitkin_suite(
    binary: str,
    eco: str,
    suite: str,
    variant: str,
    producer_sha: str,
    cache_dir: Path,
    log_path: Path,
    timeout_sec: int,
) -> dict:
    cfg_path = ROOT / "ecosystems" / eco / "ecosystem.yml"
    cmd = [
        binary,
        "ecosystem",
        "run",
        suite,
        "--config",
        str(cfg_path),
        "--mode",
        "single",
        "--runtime",
        "docker",
        "--cache-dir",
        str(cache_dir),
        "--verbose",
        "--json",
    ]
    if producer_sha:
        cmd += ["--commit", producer_sha]
    if variant == "rolldown":
        cmd += ["--rolldown-ref", "main"]
    elif variant == "verdaccio":
        cmd += ["--no-registry"]
    elif variant == "nuxt4":
        cmd += ["--branch", "4.x"] if not producer_sha else []
    elif variant == "nuxt5":
        cmd += ["--branch", "main"] if not producer_sha else []
    elif variant == "nuxt3-bridge":
        cmd += ["--branch", "3.x"] if not producer_sha else []

    started = time.time()
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with open(log_path, "wb") as lf:
        proc = subprocess.run(
            cmd,
            stdout=subprocess.PIPE,
            stderr=lf,
            timeout=timeout_sec + 180,
        )
    duration_ms = int((time.time() - started) * 1000)
    raw = proc.stdout.decode("utf-8", errors="replace").strip()
    try:
        report = json.loads(raw) if raw else {}
    except json.JSONDecodeError:
        report = {"error": f"non-JSON stdout (exit {proc.returncode}): {raw[:400]}"}

    suite_res = (report.get("suites") or [{}])[0]
    attempt = (suite_res.get("attempts") or [{}])[0]
    return {
        "exit_code": proc.returncode,
        "verdict": suite_res.get("verdict") or report.get("verdict") or "infra_failure",
        "skipped": bool(suite_res.get("skipped")),
        "skip_reason": suite_res.get("skip_reason") or "",
        "artifact_verified": bool(suite_res.get("artifact_verified")),
        "producer_source": attempt.get("producer_source") or "",
        "producer_version": attempt.get("producer_version") or "",
        "producer_major": attempt.get("producer_major") or 0,
        "downstream_repo": suite_res.get("repo") or attempt.get("downstream_repo") or "",
        "downstream_revision": suite_res.get("revision") or "",
        "resolved_revisions": suite_res.get("resolved_revisions") or {},
        "overrides_applied": attempt.get("overrides_applied") or {},
        "companions_built": attempt.get("companions_built") or [],
        "commands_executed": attempt.get("commands_executed") or [],
        "failed_phase": attempt.get("failed_phase") or "",
        "error": suite_res.get("error") or report.get("error") or "",
        "duration_ms": duration_ms,
        "log_path": str(log_path),
    }


def run_reference_suite(
    eco: str,
    suite: str,
    variant: str,
    producer_sha: str,
    ref_repos_dir: Path,
    cache_dir: Path,
    log_path: Path,
    timeout_sec: int,
) -> dict:
    meta = ECOSYSTEM_META[eco]
    node_major = meta["suite_nodes"].get(suite, meta["node_default"])
    image = dockerfile_image_tag(node_major)
    src_ref_repo = ref_repos_dir / meta["ref_dir_name"]
    if not src_ref_repo.is_dir():
        return {"status": "infra_failure", "error": f"reference repo missing: {src_ref_repo}"}

    started = time.time()
    work_dir = Path(tempfile.mkdtemp(prefix=f"commitkin-ref-{eco}-{suite}-"))
    try:
        os.chmod(work_dir, 0o777)
        ref_copy = work_dir / "ref"
        shutil.copytree(src_ref_repo, ref_copy, symlinks=True)

        # Build the exact reference CLI invocation matching upstream workflows.
        ref_cli_args = ["test", suite]
        if eco == "svelte":
            cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha} setup-svelte && pnpm tsx ecosystem-ci.ts test {suite}"
        elif eco == "vitest":
            cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha} setup-vitest && pnpm tsx ecosystem-ci.ts test {suite}"
        elif eco == "vite":
            rd_flag = " --rolldown-release main" if variant == "rolldown" else ""
            cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha}{rd_flag} setup-vite && pnpm tsx ecosystem-ci.ts{rd_flag} test {suite}"
        elif eco == "vue":
            if variant == "verdaccio":
                cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha} --local setup-vue && pnpm tsx ecosystem-ci.ts --local test {suite}"
            else:
                cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha} setup-vue && pnpm tsx ecosystem-ci.ts test {suite}"
        elif eco == "nuxt":
            cli = f"pnpm tsx ecosystem-ci.ts --commit {producer_sha} setup-nuxt && pnpm tsx ecosystem-ci.ts test {suite}"
        else:
            raise ValueError(eco)

        # For Nuxt, honor upstream skip check first just like upstream workflow's `plan` job.
        if eco == "nuxt":
            skip_check = f"node -e \"import('./tests/{suite}.ts').then(m => {{ if (m.skip) console.log('REF_SKIP_EXPORT=' + JSON.stringify(m.skip)); }})\" || true"
            script = f"set -e\ncd /work/ref\npnpm install --frozen-lockfile\n{skip_check}\n{cli}\n"
        else:
            script = f"set -e\ncd /work/ref\npnpm install --frozen-lockfile\n{cli}\n"

        pnpm_cache = cache_dir / "pm" / "pnpm"
        yarn_cache = cache_dir / "pm" / "yarn"
        npm_cache = cache_dir / "pm" / "npm"
        corepack_cache = cache_dir / "pm" / "corepack"
        pw_cache = cache_dir / "browsers" / "playwright"
        for d in (pnpm_cache, yarn_cache, npm_cache, corepack_cache, pw_cache):
            d.mkdir(parents=True, exist_ok=True)

        docker_cmd = [
            "docker",
            "run",
            "--rm",
            "--pull=never",
            "--cap-drop=ALL",
            "--security-opt=no-new-privileges",
            "--memory=8g",
            "--shm-size=2g",
            "--pids-limit=2048",
            "-e", "CI=true",
            "-e", "TURBO_TELEMETRY_DISABLED=1",
            "-e", "DO_NOT_TRACK=1",
            "-e", "NODE_OPTIONS=--max-old-space-size=6144",
            "-e", f"COREPACK_ENABLE_STRICT={'0' if eco == 'vue' else '1'}",
            "-v", f"{work_dir}:/work:rw",
            "-v", f"{pnpm_cache}:/cache/pnpm:rw",
            "-v", f"{yarn_cache}:/cache/yarn:rw",
            "-v", f"{npm_cache}:/cache/npm:rw",
            "-v", f"{corepack_cache}:/cache/corepack:rw",
            "-v", f"{pw_cache}:/cache/playwright:rw",
            image,
            "bash",
            "-lc",
            script,
        ]
        log_path.parent.mkdir(parents=True, exist_ok=True)
        with open(log_path, "wb") as lf:
            try:
                proc = subprocess.run(docker_cmd, stdout=lf, stderr=subprocess.STDOUT, timeout=timeout_sec)
                rc = proc.returncode
                timed_out = False
            except subprocess.TimeoutExpired:
                rc = 124
                timed_out = True
        duration_ms = int((time.time() - started) * 1000)
        log_tail = log_path.read_text(errors="replace")[-2000:]
        if timed_out:
            status = "timeout"
        elif rc == 0:
            if "Skipping " in log_tail or "is skipped" in log_tail:
                status = "skipped"
            else:
                status = "passed"
        else:
            status = "failed"
        return {
            "exit_code": rc,
            "status": status,
            "timed_out": timed_out,
            "duration_ms": duration_ms,
            "log_path": str(log_path),
            "tail": log_tail[-400:],
        }
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


def classify_parity(ck: dict, ref: dict | None) -> str:
    ck_v = ck.get("verdict", "")
    if ref is None:
        return "commitkin_only"
    ref_s = ref.get("status", "")
    if ck_v == "skipped" and ref_s == "skipped":
        return "match_skipped"
    if ck_v == "passed" and ref_s == "passed":
        return "match_pass" if ck.get("artifact_verified") else "mismatch_unverified"
    if ck_v in ("confirmed_regression", "build_regression", "existing_downstream_failure") and ref_s == "failed":
        return "match_fail"
    if ck_v == "timeout" and ref_s == "timeout":
        return "match_timeout"
    return "mismatch"


def generate_report(out_dir: Path, ecosystems: list[str]) -> str:
    lines = [
        "# Commitkin 107-Suite Parity Ledger",
        "",
        "| Ecosystem | Suite | Variant | Original File (SHA-256) | Reuse | Producer SHA | Downstream SHA | Commitkin | Artifact | Reference | Parity | Duration |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    counts = {
        "total_active": 0,
        "executed": 0,
        "passed": 0,
        "skipped": 0,
        "failed": 0,
        "infra": 0,
        "artifact_verified": 0,
        "parity_match": 0,
        "parity_mismatch": 0,
        "unrun": 0,
    }
    remaining = []
    for eco in ecosystems:
        prov = load_provenance(eco)
        file_map = {f["path"]: f for f in prov["files"]}
        variants = ["nuxt4", "nuxt5"] if eco == "nuxt" else ["default"]
        for suite in prov["active_suites"]:
            counts["total_active"] += 1
            rel = f"tests/{suite}.ts"
            frec = file_map.get(rel, {})
            sha8 = frec.get("sha256", "")[:8]
            reuse = frec.get("reuse_status", "unknown")
            for variant in variants:
                rp = record_path(out_dir, eco, variant, suite)
                if not rp.exists():
                    if variant in ("default", "nuxt4"):
                        counts["unrun"] += 1
                    remaining.append(f"{eco}:{variant}:{suite}")
                    lines.append(
                        f"| {eco} | `{suite}` | {variant} | `{rel}` (`{sha8}`) | {reuse} | - | - | `not_run` | - | `not_run` | pending | - |"
                    )
                    continue
                rec = json.loads(rp.read_text())
                ck = rec.get("commitkin") or {}
                ref = rec.get("reference")
                verdict = ck.get("verdict", "unknown")
                art = "verified" if ck.get("artifact_verified") else ("skipped" if ck.get("skipped") else "no")
                ref_s = ref.get("status", "-") if ref else "not_run"
                parity = rec.get("parity", "pending")
                dur_s = f"{(ck.get('duration_ms', 0) / 1000):.1f}s"
                if variant in ("default", "nuxt4"):
                    counts["executed"] += 1
                    if verdict == "passed":
                        counts["passed"] += 1
                    elif verdict == "skipped":
                        counts["skipped"] += 1
                    elif verdict in ("confirmed_regression", "build_regression", "existing_downstream_failure"):
                        counts["failed"] += 1
                    else:
                        counts["infra"] += 1
                    if ck.get("artifact_verified"):
                        counts["artifact_verified"] += 1
                    if parity.startswith("match_"):
                        counts["parity_match"] += 1
                    elif parity == "mismatch":
                        counts["parity_mismatch"] += 1
                lines.append(
                    f"| {eco} | `{suite}` | {variant} | `{rel}` (`{sha8}`) | {reuse} | `{rec.get('producer_sha', '')[:8]}` | `{(ck.get('downstream_revision') or '-')[:8]}` | `{verdict}` | {art} | `{ref_s}` | `{parity}` | {dur_s} |"
                )

    summary = [
        "",
        "## Summary (Primary 107 Active Suites)",
        f"- Total active suites: **{counts['total_active']}**",
        f"- Executed: **{counts['executed']}** (Unrun: **{counts['unrun']}**)",
        f"- Passed: **{counts['passed']}** | Skipped (honest major/bridge gating): **{counts['skipped']}** | Failed: **{counts['failed']}** | Infra/Incomplete: **{counts['infra']}**",
        f"- Cryptographically artifact-verified: **{counts['artifact_verified']}**",
        f"- Reference parity matches: **{counts['parity_match']}** | Mismatches: **{counts['parity_mismatch']}**",
    ]
    if remaining:
        summary += [
            "",
            "## Exact Resume Command",
            f"```sh\npython3 script/ecosystem_parity.py --out-dir {out_dir} --resume\n```",
        ]
    return "\n".join(lines + summary) + "\n"


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--binary", default="/tmp/commitkin-107")
    ap.add_argument("--ecosystem", default="all", help="svelte|vitest|vite|vue|nuxt|all")
    ap.add_argument("--suites", default="", help="comma-separated suite filter")
    ap.add_argument("--variant", default="", help="override variant (default|rolldown|verdaccio|nuxt4|nuxt5|nuxt3-bridge)")
    ap.add_argument("--mode", choices=["both", "commitkin", "reference"], default="both")
    ap.add_argument("--ref-repos-dir", required=False, default="")
    ap.add_argument("--out-dir", required=True)
    ap.add_argument("--cache-dir", default="")
    ap.add_argument("--resume", action="store_true")
    ap.add_argument("--retry-failed", action="store_true")
    ap.add_argument("--report", action="store_true")
    args = ap.parse_args()

    out_dir = Path(args.out_dir).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    cache_dir = Path(args.cache_dir).resolve() if args.cache_dir else (out_dir / "cache")
    cache_dir.mkdir(parents=True, exist_ok=True)

    ecosystems = list(ECOSYSTEM_META.keys()) if args.ecosystem == "all" else [e.strip() for e in args.ecosystem.split(",") if e.strip()]

    if args.report:
        md = generate_report(out_dir, list(ECOSYSTEM_META.keys()))
        (out_dir / "parity-ledger.md").write_text(md)
        print(md)
        return 0

    # Pin producer SHAs once so every suite in an ecosystem tests the exact same producer revision.
    pins_file = out_dir / "producer_pins.json"
    pins = json.loads(pins_file.read_text()) if pins_file.exists() else {}

    def get_producer_sha(eco: str, variant: str) -> str:
        key = f"{eco}:{variant}"
        if key in pins:
            return pins[key]
        meta = ECOSYSTEM_META[eco]
        branch = meta["default_branch"]
        if variant == "nuxt4":
            branch = "4.x"
        elif variant == "nuxt5":
            branch = "main"
        elif variant == "nuxt3-bridge":
            branch = "3.x"
        sha = resolve_git_sha(meta["producer_repo"], branch)
        pins[key] = sha
        pins_file.write_text(json.dumps(pins, indent=2) + "\n")
        return sha

    suite_filter = {s.strip() for s in args.suites.split(",") if s.strip()} if args.suites else None
    ref_repos_dir = Path(args.ref_repos_dir).resolve() if args.ref_repos_dir else None

    for eco in ecosystems:
        prov = load_provenance(eco)
        meta = ECOSYSTEM_META[eco]
        variants = [args.variant] if args.variant else (["nuxt4", "nuxt5"] if eco == "nuxt" else ["default"])
        for variant in variants:
            prod_sha = get_producer_sha(eco, variant)
            for suite in prov["active_suites"]:
                if suite_filter and suite not in suite_filter:
                    continue
                rp = record_path(out_dir, eco, variant, suite)
                existing = json.loads(rp.read_text()) if rp.exists() else None
                if args.resume and existing:
                    ck_done = bool(existing.get("commitkin"))
                    ref_done = bool(existing.get("reference")) or args.mode == "commitkin"
                    ck_ok = existing.get("commitkin", {}).get("verdict") in ("passed", "skipped")
                    if ck_done and ref_done and (not args.retry_failed or ck_ok):
                        print(f"[skip-cached] {eco}/{variant}/{suite} -> {existing.get('parity')}")
                        continue

                timeout_sec = meta["suite_timeouts"].get(suite, meta["default_timeout"])
                rec = existing or {
                    "ecosystem": eco,
                    "suite": suite,
                    "variant": variant,
                    "producer_repo": meta["producer_repo"],
                    "producer_sha": prod_sha,
                }
                rec["producer_sha"] = prod_sha

                if args.mode in ("both", "commitkin"):
                    print(f"[commitkin] {eco}/{variant}/{suite} @ {prod_sha[:8]} ...", flush=True)
                    ck_log = out_dir / "logs" / eco / variant / f"{suite}-commitkin.log"
                    rec["commitkin"] = run_commitkin_suite(
                        args.binary, eco, suite, variant, prod_sha, cache_dir, ck_log, timeout_sec
                    )
                    print(
                        f"  -> verdict={rec['commitkin']['verdict']} verified={rec['commitkin']['artifact_verified']} ({rec['commitkin']['duration_ms']/1000:.1f}s)",
                        flush=True,
                    )

                if args.mode in ("both", "reference") and ref_repos_dir:
                    print(f"[reference] {eco}/{variant}/{suite} @ {prod_sha[:8]} ...", flush=True)
                    ref_log = out_dir / "logs" / eco / variant / f"{suite}-reference.log"
                    rec["reference"] = run_reference_suite(
                        eco, suite, variant, prod_sha, ref_repos_dir, cache_dir, ref_log, timeout_sec
                    )
                    print(
                        f"  -> ref_status={rec['reference']['status']} ({rec['reference']['duration_ms']/1000:.1f}s)",
                        flush=True,
                    )

                if rec.get("commitkin"):
                    rec["parity"] = classify_parity(rec["commitkin"], rec.get("reference"))
                rp.parent.mkdir(parents=True, exist_ok=True)
                rp.write_text(json.dumps(rec, indent=2) + "\n")

    md = generate_report(out_dir, list(ECOSYSTEM_META.keys()))
    (out_dir / "parity-ledger.md").write_text(md)
    print(f"\nWrote parity ledger to {out_dir / 'parity-ledger.md'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
