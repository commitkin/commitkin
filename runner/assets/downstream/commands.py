"""Shared setup and producer command handling for the isolated worker."""

import os
import subprocess
import sys


class Unsupported(RuntimeError):
    pass


class BuildFailure(RuntimeError):
    pass


def run_command_list(commands, cwd, env, *, build=False):
    for cmd in commands:
        argv = cmd.get("argv") or ["sh", "-ec", cmd["shell"]]
        result = subprocess.run(
            argv, cwd=cwd / (cmd.get("workdir") or "."),
            env={**os.environ, **env, **(cmd.get("env") or {})},
            timeout=cmd.get("timeout_sec") or None, text=True, errors="replace",
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        )
        sys.stderr.write(result.stdout)
        if result.returncode:
            # Shell timeouts, missing tools and killed processes are setup failures.
            if result.returncode == 124:
                raise subprocess.TimeoutExpired(argv, cmd.get("timeout_sec"))
            failure = BuildFailure if build and 0 < result.returncode < 124 else RuntimeError
            raise failure(f"{argv} exited {result.returncode}: {result.stdout.strip()[-2000:]}")
