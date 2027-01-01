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
import re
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
        if len(parts) >= 2 and len(parts[0]) == 40 and parts[1] == f"refs/heads/{ref}":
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
        try:
            proc = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=lf, timeout=timeout_sec + 180)
        except subprocess.TimeoutExpired:
            return {"verdict": "timeout", "exit_code": 124, "timed_out": True, "artifact_verified": False,
                    "duration_ms": int((time.time() - started) * 1000), "log_path": str(log_path)}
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
        "producer_sha": attempt.get("producer_sha"),
        "failure_signature": failure_signature("\n".join(
            phase.get("output_tail", "") for phase in attempt.get("phases", [])
            if phase.get("phase") == attempt.get("failed_phase") and phase.get("exit_code")
        )),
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
    expected = load_provenance(eco)["pinned_commit"]
    if not src_ref_repo.is_dir():
        return {"status": "infra_failure", "duration_ms": 0, "error": f"reference repo missing: {src_ref_repo}"}

    started = time.time()
    work_dir = Path(tempfile.mkdtemp(prefix=f"commitkin-ref-{eco}-{suite}-"))
    try:
        os.chmod(work_dir, 0o777)
        ref_copy = work_dir / "ref"
        try:
            head = subprocess.check_output(["git", "-C", src_ref_repo, "rev-parse", "HEAD"], text=True).strip()
            dirty = subprocess.check_output(["git", "-C", src_ref_repo, "status", "--porcelain"], text=True)
            if head != expected or dirty:
                return {"status": "infra_failure", "duration_ms": 0, "error": "reference checkout differs from provenance"}
            subprocess.run(["git", "clone", "--quiet", "--no-local", "--no-checkout", src_ref_repo, ref_copy], check=True)
            subprocess.run(["git", "-C", ref_copy, "checkout", "--quiet", "--detach", expected], check=True)
        except subprocess.CalledProcessError:
            return {"status": "infra_failure", "duration_ms": 0, "error": "cannot stage pinned reference checkout"}
        for root, dirs, files in os.walk(ref_copy):
            os.chmod(root, 0o777)
            for name in files:
                file = Path(root, name)
                if not file.is_symlink():
                    file.chmod(file.stat().st_mode | 0o222)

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

        cli = cli.replace(" && ", "\necho suite > /work/phase\n")
        # For Nuxt, honor upstream skip check first just like upstream workflow's `plan` job.
        if eco == "nuxt":
            skip_check = f"node -e \"import('./tests/{suite}.ts').then(m => {{ if (m.skip) console.log('REF_SKIP_EXPORT=' + JSON.stringify(m.skip)); }})\" || true"
            script = f"set -e\ncd /work/ref\npnpm install --frozen-lockfile\n{skip_check}\n{cli}\n"
        else:
            script = f"set -e\ncd /work/ref\npnpm install --frozen-lockfile\n{cli}\n"

        script = script.replace("pnpm install --frozen-lockfile", "echo install > /work/phase\npnpm install --frozen-lockfile\necho producer > /work/phase")
        script = """set -e
capture_revisions() {
  set +e
  find /work -type d \\( -name node_modules -o -name .git \\) -prune -name .git -print |
    while read -r gitdir; do
      dir=$(dirname "$gitdir")
      [ "$dir" = /work/ref ] && continue
      url=$(git -c safe.directory='*' -C "$dir" remote get-url origin) || continue
      sha=$(git -c safe.directory='*' -C "$dir" rev-parse HEAD) || continue
      printf '%s %s\\n' "$url" "$sha"
    done > /work/revisions
}
trap capture_revisions EXIT
""" + script
        pnpm_cache = cache_dir / "pm" / "pnpm"
        yarn_cache = cache_dir / "pm" / "yarn"
        npm_cache = cache_dir / "pm" / "npm"
        corepack_cache = cache_dir / "pm" / "corepack"
        pw_cache = cache_dir / "browsers" / "playwright"
        for d in (pnpm_cache, yarn_cache, npm_cache, corepack_cache, pw_cache):
            d.mkdir(parents=True, exist_ok=True)
            d.chmod(0o777)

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
        log_tail = log_path.read_text(errors="replace")[-8192:]
        revisions = reference_revisions(work_dir / "revisions")
        phase_path = work_dir / "phase"
        phase = phase_path.read_text().strip() if phase_path.is_file() else "startup"
        signature = failure_signature(log_tail) if phase == "suite" else None
        if signature:
            phase = "test" if signature.startswith("test:") else "build"
        if timed_out:
            status = "timeout"
        elif rc == 0:
            if "Skipping " in log_tail or "is skipped" in log_tail:
                status = "skipped"
            else:
                status = "passed"
        else:
            status = "failed" if signature else "inconclusive"
        return {
            "snapshot_sha": expected,
            "producer_sha": revisions.pop(meta["producer_repo"].lower(), None),
            "resolved_revisions": revisions,
            "failed_phase": phase if rc else "",
            "failure_signature": signature,
            "exit_code": rc,
            "status": status,
            "timed_out": timed_out,
            "duration_ms": duration_ms,
            "log_path": str(log_path),
            "tail": log_tail[-400:],
        }
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


def reference_revisions(path: Path) -> dict[str, str]:
    revisions = {}
    if not path.is_file():
        return revisions
    for line in path.read_text().splitlines():
        match = re.fullmatch(r"(?:https://github\.com/|git@github\.com:)([\w.-]+/[\w.-]+?)\s+([a-f0-9]{40})", line)
        if match:
            repo = match[1].removesuffix(".git").lower()
            revisions[repo] = match[2] if revisions.get(repo, match[2]) == match[2] else "ambiguous"
    return revisions


def failure_signature(output: str) -> str | None:
    clean = re.sub(r"\x1b\[[0-9;]*m", "", output)
    errors = [line.strip() for line in clean.splitlines()
              if re.search(r"\b(AssertionError|FAIL\s+\S+|error TS\d+:)", line)]
    if not errors:
        return None
    phase = "build" if all(re.search(r"error TS\d+:", line) for line in errors) else "test"
    return phase + ":" + hashlib.sha256("\n".join(errors).encode()).hexdigest()


def classify_parity(commitkin: dict, ref: dict | None) -> str:
    if ref is None:
        return "commitkin_only"
    verdict, status = commitkin.get("verdict"), ref.get("status")
    if not ref.get("snapshot_sha") or not commitkin.get("producer_sha") or commitkin["producer_sha"] != ref.get("producer_sha"):
        return "inconclusive"
    if verdict == "skipped" and status == "skipped":
        return "match_skipped"
    revisions = commitkin.get("resolved_revisions") or {}
    if (not revisions or not commitkin.get("downstream_revision") or
            revisions.get(commitkin.get("downstream_repo", "").lower()) != commitkin["downstream_revision"] or
            revisions != ref.get("resolved_revisions") or not commitkin.get("artifact_verified")):
        return "inconclusive"
    if verdict == "passed" and status == "passed":
        return "match_pass"
    if verdict in ("test_failure", "build_failure") and status == "failed":
        phase = verdict.removesuffix("_failure")
        if (phase == ref.get("failed_phase") == commitkin.get("failed_phase") and
                commitkin.get("failure_signature") and commitkin["failure_signature"] == ref.get("failure_signature")):
            return "match_fail"
        return "inconclusive"
    if status not in ("passed", "failed", "skipped") or verdict not in ("passed", "test_failure", "build_failure", "skipped"):
        return "inconclusive"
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
        "inconclusive": 0,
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
                commitkin = rec.get("commitkin") or {}
                ref = rec.get("reference")
                verdict = commitkin.get("verdict", "unknown")
                art = "verified" if commitkin.get("artifact_verified") else ("skipped" if commitkin.get("skipped") else "no")
                ref_s = ref.get("status", "-") if ref else "not_run"
                parity = classify_parity(commitkin, ref)
                if ref and (ref.get("snapshot_sha") != prov["pinned_commit"] or
                            commitkin.get("producer_sha") != rec.get("producer_sha")):
                    parity = "inconclusive"
                dur_s = f"{(commitkin.get('duration_ms', 0) / 1000):.1f}s"
                if variant in ("default", "nuxt4"):
                    counts["executed"] += 1
                    if verdict == "passed":
                        counts["passed"] += 1
                    elif verdict == "skipped":
                        counts["skipped"] += 1
                    elif verdict in ("test_failure", "build_failure", "confirmed_regression", "build_regression", "existing_downstream_failure"):
                        counts["failed"] += 1
                    else:
                        counts["infra"] += 1
                    if commitkin.get("artifact_verified"):
                        counts["artifact_verified"] += 1
                    if parity.startswith("match_"):
                        counts["parity_match"] += 1
                    elif parity == "mismatch":
                        counts["parity_mismatch"] += 1
                    elif parity == "inconclusive":
                        counts["inconclusive"] += 1
                lines.append(
                    f"| {eco} | `{suite}` | {variant} | `{rel}` (`{sha8}`) | {reuse} | `{rec.get('producer_sha', '')[:8]}` | `{(commitkin.get('downstream_revision') or '-')[:8]}` | `{verdict}` | {art} | `{ref_s}` | `{parity}` | {dur_s} |"
                )

    summary = [
        "",
        "## Summary (Primary 107 Active Suites)",
        f"- Total active suites: **{counts['total_active']}**",
        f"- Executed: **{counts['executed']}** (Unrun: **{counts['unrun']}**)",
        f"- Passed: **{counts['passed']}** | Skipped (honest major/bridge gating): **{counts['skipped']}** | Failed: **{counts['failed']}** | Infra/Incomplete: **{counts['infra']}**",
        f"- Cryptographically artifact-verified: **{counts['artifact_verified']}**",
        f"- Reference parity matches: **{counts['parity_match']}** | Mismatches: **{counts['parity_mismatch']}** | Inconclusive: **{counts['inconclusive']}**",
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
                if existing and (existing.get("producer_sha") != prod_sha or
                                 existing.get("snapshot_sha") != prov["pinned_commit"]):
                    existing = None
                if args.resume and existing:
                    commitkin_done = bool(existing.get("commitkin"))
                    ref_done = bool(existing.get("reference")) or args.mode == "commitkin"
                    commitkin_ok = existing.get("commitkin", {}).get("verdict") in ("passed", "skipped")
                    if commitkin_done and ref_done and (not args.retry_failed or commitkin_ok):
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
                rec["snapshot_sha"] = prov["pinned_commit"]

                if args.mode in ("both", "commitkin"):
                    print(f"[commitkin] {eco}/{variant}/{suite} @ {prod_sha[:8]} ...", flush=True)
                    commitkin_log = out_dir / "logs" / eco / variant / f"{suite}-commitkin.log"
                    rec["commitkin"] = run_commitkin_suite(
                        args.binary, eco, suite, variant, prod_sha, cache_dir, commitkin_log, timeout_sec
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
