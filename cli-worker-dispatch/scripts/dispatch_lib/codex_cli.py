"""Non-interactive Codex 0.177.3 argument grammar and bounded CLI probes."""

import json
import os
from pathlib import Path
import re
import subprocess
from typing import NamedTuple

from . import DispatchError, UsageError
from .paths import atomic_write_text, ensure_private_dir, read_optional_text

EFFORTS = ("low", "medium", "high", "xhigh", "max", "ultra", "persistent")
WEB_SEARCH_MODES = ("live", "indexed", "cached", "disabled")


def validate_output_schema(path):
    def reject_constant(_):
        raise ValueError

    try:
        with open(path, "rb") as stream:
            json.load(stream, parse_constant=reject_constant)
    except (OSError, ValueError, RecursionError):
        raise UsageError("unreadable or invalid JSON output schema") from None


def _append_config_overrides(argv, effort, network, web_search):
    # Replace these deprecated -c keys when exec gains dedicated flags.
    # Keep the legacy policy override alongside the root approval flag.
    argv.extend(["-c", 'approval_policy="never"'])
    # Keep the recursion guard in worker shells even with restricted env inheritance.
    argv.extend(["-c", 'shell_environment_policy.set.CLI_WORKER_DISPATCH_ACTIVE="1"'])
    if effort:
        argv.extend(["-c", f'model_reasoning_effort="{effort}"'])
    if network:
        argv.extend(["-c", "sandbox_workspace_write.network_access=true"])
    if web_search and web_search != "live":
        argv.extend(["-c", f'web_search="{web_search}"'])


def build_codex_argv(codex_bin="codex", *, mode="ro", cwd=None, model=None, effort=None,
                     network=False, web_search=None, profile=None, add_dirs=(), images=(),
                     output_schema=None, output_last_message=None, ephemeral=False,
                     is_json=False, captured=True, resume=None, resume_id=None,
                     resume_all=False, fork=None):
    """Feed staged prompt bytes to stdin. Session commands inherit the caller's cwd."""
    if mode not in ("ro", "write", "worktree"):
        raise UsageError("unknown worker mode")
    if mode == "ro" and (network or add_dirs):
        raise UsageError("--network and --add-dir require a writable mode")
    if effort is not None and effort not in EFFORTS:
        raise UsageError("invalid --effort")
    if web_search is not None and web_search not in WEB_SEARCH_MODES:
        raise UsageError("invalid --web-search")
    if any(v == "" for v in (resume, resume_id, fork, profile, model)):
        raise UsageError("empty session, profile or model")
    if sum(v is not None for v in (resume, resume_id, fork)) > 1:
        raise UsageError("--resume, --resume-id and --fork are mutually exclusive")
    resuming = resume is not None or resume_id is not None
    fresh = not resuming and fork is None
    if resume_all and not resuming:
        raise UsageError("--resume-all requires --resume or --resume-id")
    if not fresh and add_dirs:
        raise UsageError("--add-dir requires fresh exec")
    if mode == "worktree" and (resuming or ephemeral):
        raise UsageError("worktree conflicts with resume and ephemeral")
    sandbox = "read-only" if mode == "ro" else "workspace-write"
    argv = [os.fspath(codex_bin), "-a", "never", "-s", sandbox]
    if profile:
        argv.extend(["-p", profile])
    if web_search == "live":
        argv.append("--search")
    _append_config_overrides(argv, effort, network, web_search)
    argv.append("exec")
    if fresh:
        if cwd is not None:
            argv.extend(["-C", os.fspath(cwd)])
        if captured:
            argv.extend(["--color", "never"])
        for path in add_dirs:
            argv.extend(["--add-dir", os.fspath(path)])
    else:
        argv.append("resume" if resuming else "fork")
        if resume_all:
            argv.append("--all")
        if resume == "last":
            argv.append("--last")
    argv.append("--worktree" if mode == "worktree" else "--skip-git-repo-check")
    if model:
        argv.extend(["-m", model])
    if is_json:
        argv.append("--json")
    if ephemeral:
        argv.append("--ephemeral")
    if output_last_message is not None:
        argv.extend(["-o", os.fspath(output_last_message)])
    for path in images:
        argv.extend(["-i", os.fspath(path)])
    if output_schema is not None:
        validate_output_schema(output_schema)
        argv.extend(["--output-schema", os.fspath(output_schema)])
    argv.append("--")
    if not fresh and resume != "last":
        argv.append(resume_id or resume or fork)
    argv.append("-")
    return argv


class LoginStatus(NamedTuple):
    logged_in: bool
    label: str


def _run(argv, home_dir, timeout):
    env = os.environ.copy()
    if home_dir is not None:
        env["CODEX_HOME"] = os.fspath(home_dir)
    return subprocess.run(argv, env=env, stdin=subprocess.DEVNULL, capture_output=True,
                          text=True, errors="replace", timeout=timeout)


def probe_login_status(codex_bin, home_dir, timeout=10.0):
    try:
        result = _run([codex_bin, "login", "status"], home_dir, timeout)
    except subprocess.TimeoutExpired:
        return LoginStatus(False, "Probe timeout")
    except OSError:
        return LoginStatus(False, "Probe error")
    lines = [s.strip() for s in (result.stderr + "\n" + result.stdout).splitlines()
             if s.strip() and not s.lstrip().startswith("WARNING:")]
    if len(lines) == 1:
        if result.returncode == 0 and re.fullmatch(r"Logged in(?: using .+| with .+)?", lines[0]):
            return LoginStatus(True, "Logged in")
        if result.returncode in (0, 1) and lines[0] == "Not logged in":
            return LoginStatus(False, "Not logged in")
    return LoginStatus(False, "Probe error")


def _json_command(argv, home_dir, timeout, *, allow_failure=False):
    try:
        result = _run(argv, home_dir, timeout)
        if not result.returncode or allow_failure:
            value = json.loads(result.stdout)
            if isinstance(value, dict):
                return value
    except (OSError, ValueError, subprocess.TimeoutExpired):
        pass
    raise DispatchError("Codex did not return a valid report")


def load_bundled_models(paths, codex_bin="codex", *, timeout=10.0, refresh=False):
    try:
        result = _run([codex_bin, "--version"], None, timeout)
    except (OSError, subprocess.TimeoutExpired):
        raise DispatchError("cannot determine Codex version") from None
    match = re.fullmatch(r"codex-cli ([0-9][\w.+-]*)", result.stdout.strip(), re.ASCII)
    if result.returncode or not match:
        raise DispatchError("unexpected Codex version")
    ensure_private_dir(paths.state_dir)
    path = paths.state_dir / f"model_catalog_{match[1]}.json"
    if not refresh:
        try:
            cached = json.loads(read_optional_text(path) or "null")
            if isinstance(cached, dict) and isinstance(cached.get("models"), list):
                return cached
        except ValueError:
            pass
    data = _json_command([codex_bin, "debug", "models", "--bundled"], None, timeout)
    if not isinstance(data.get("models"), list):
        raise DispatchError("invalid bundled model catalog")
    atomic_write_text(path, json.dumps(data))
    return data


def doctor_json(codex_bin, home_dir, timeout=30.0):
    # Unhealthy installations can still produce a complete report.
    return _json_command([codex_bin, "doctor", "--json"], home_dir, timeout, allow_failure=True)


def validate_config(codex_bin, home_dir, timeout=10.0):
    """0.177.3 loads config before rejecting empty stdin. No worker is submitted."""
    try:
        result = _run([codex_bin, "--strict-config", "-a", "never", "-s", "read-only",
                       "exec", "--skip-git-repo-check", "--", "-"], home_dir, timeout)
    except (OSError, subprocess.TimeoutExpired):
        raise DispatchError("could not check Codex config") from None
    return result.returncode == 1 and "No prompt provided via stdin." in result.stderr.splitlines()
