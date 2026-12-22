"""Generate follow-up Vitest scenarios in a disposable copy of a prepared application."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

TESTS = Path("tests/characterization")
PLANNER = Path(__file__).with_name("followups.mjs").resolve()


def snapshot(app):
    files = {}
    for folder, dirs, names in app.walk():
        dirs[:] = [d for d in dirs if d != "node_modules"]
        for name in names:
            path = folder / name
            if path.is_symlink() or not path.is_file():
                raise ValueError(f"Expected a regular source file: {path.relative_to(app)}")
            files[path.relative_to(app)] = hashlib.sha256(path.read_bytes()).hexdigest()
    return files


def generate(app, first, repeat, output, model):
    if output.is_relative_to(app):
        raise ValueError("Choose an output directory outside the application")
    if not (app / TESTS).is_dir() or not (app / "node_modules").is_dir():
        raise ValueError("Supply the original application with installed dependencies and characterization tests")
    prompt = subprocess.check_output(["node", PLANNER, first, repeat])
    executable = shutil.which("codex")
    if not executable:
        raise FileNotFoundError("Native Codex CLI is required for generation")
    cli = Path(executable).resolve()
    node = Path(shutil.which("node")).resolve()
    output.mkdir(mode=0o700)
    (output / "prompt.txt").write_bytes(prompt)

    with tempfile.TemporaryDirectory(prefix="commitkin-followups-") as temp:
        root = Path(temp).resolve()
        work = root / "app"
        shutil.copytree(app, work, symlinks=True, ignore=shutil.ignore_patterns(".git"))
        before = snapshot(work)
        for directory in ["home", "tmp", "bin"]:
            (root / directory).mkdir()
        shutil.copy(node, root / "bin/node")
        # Keep the model's command environment separate from the native CLI's login.
        shell = {
            "HOME": str(root / "home"), "TMPDIR": str(root / "tmp"), "CI": "true",
            "PATH": f"{root}/bin:{work}/node_modules/.bin:/usr/bin:/bin",
            "npm_config_offline": "true", "npm_config_ignore_scripts": "true"
        }
        permissions = {
            ":minimal": "read", ":workspace_roots": "write", str(cli): "read",
            str(root / "bin"): "read", str(root / "home"): "write", str(root / "tmp"): "write"
        }
        settings = [
            'web_search="disabled"', 'default_permissions="capture"',
            'permissions.capture.filesystem={' + ",".join(json.dumps(k) + "=" + json.dumps(v)
                                                         for k, v in permissions.items()) + '}',
            'shell_environment_policy.inherit="none"',
            'shell_environment_policy.set={' + ",".join(k + "=" + json.dumps(v) for k, v in shell.items()) + '}'
        ]
        command = [cli, "exec", "--json", "--ephemeral", "--ignore-user-config", "--ignore-rules",
                   "--skip-git-repo-check", "--no-subagents", "--model", model]
        for feature in ["apps", "plugins", "memories", "hooks"]:
            command.extend(["--disable", feature])
        for setting in settings:
            command.extend(["-c", setting])
        command.append("-")
        env = {k: os.environ[k] for k in ("HOME", "USER", "CODEX_HOME", "CODEX_API_KEY",
                                         "LANG", "SSL_CERT_FILE") if k in os.environ}
        with (output / "events.jsonl").open("wb") as events:
            subprocess.run(command, cwd=work, env={**env, "PATH": "/usr/bin:/bin"},
                           input=prompt, stdout=events, timeout=900, check=True)

        after = snapshot(work)
        if any(after.get(path) != digest for path, digest in before.items()):
            raise ValueError("Generation modified existing source or tests")
        added = sorted(after.keys() - before.keys())
        if any(not path.is_relative_to(TESTS) for path in added):
            raise ValueError("Generation added files outside the characterization directory")
        if not any(path.name.endswith(".test.ts") for path in added):
            raise ValueError("No follow-up test was generated")
        for path in added:
            dest = output / "additions" / path
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(work / path, dest)
        hashes = {str(path): after[path] for path in added}
        (output / "files.json").write_text(json.dumps(hashes, indent=2) + "\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ["app", "first", "repeat", "output"]:
        parser.add_argument(name, type=Path)
    parser.add_argument("--model", required=True)
    args = parser.parse_args()
    generate(args.app.resolve(), args.first, args.repeat, args.output.resolve(), args.model)
