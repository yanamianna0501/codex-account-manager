#!/usr/bin/env python3
"""Strict subset of codex-cli 0.177.3 used by dispatch.sh.

Each request reads <request>.settings, keyed by slot with "*" as fallback.
Atomic *.call.json files double as barriers. Only the fixture environment
allowlist is recorded. Worker prompts are losslessly encoded as base64.
"""

import argparse
import base64
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time


ENV_KEYS = ("HOME", "CODEX_HOME", "CLI_WORKER_DISPATCH_ACTIVE", "XDG_CACHE_HOME",
            "XDG_CONFIG_HOME", "CLI_WORKER_DISPATCH_WLOCK_DIR", "PYTHONPYCACHEPREFIX")
VERSION = "codex-cli 0.177.3"
VALIDATE = ["--strict-config", "-a", "never", "-s", "read-only", "exec",
            "--skip-git-repo-check", "--", "-"]


def parse_worker(argv):
    root = argparse.ArgumentParser(prog="codex", allow_abbrev=False, add_help=False)
    root.add_argument("-a", choices=["never"], required=True)
    root.add_argument("-s", choices=["read-only", "workspace-write"], required=True)
    root.add_argument("-c", action="append", default=[])
    root.add_argument("-p")
    root.add_argument("--search", action="store_true")
    root.add_argument("command", choices=["exec"])
    root.add_argument("tail", nargs=argparse.REMAINDER)
    args = root.parse_args(argv)
    if 'approval_policy="never"' not in args.c:
        root.error("missing approval policy")
    tail = args.tail
    action = tail.pop(0) if tail[:1] in (["resume"], ["fork"]) else "fresh"
    parser = argparse.ArgumentParser(prog="codex exec " + action, allow_abbrev=False, add_help=False)
    if action == "fresh":
        parser.add_argument("-C")
        parser.add_argument("--color", choices=["never"])
        if args.s == "workspace-write":
            parser.add_argument("--add-dir", action="append")
    if action == "resume":
        parser.add_argument("--last", action="store_true")
        parser.add_argument("--all", action="store_true")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--skip-git-repo-check", action="store_true")
    if action != "resume" and args.s == "workspace-write":
        mode.add_argument("--worktree", action="store_true")
    parser.add_argument("-m")
    parser.add_argument("-o")
    parser.add_argument("-i", action="append")
    parser.add_argument("--output-schema")
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--ephemeral", action="store_true")
    parser.add_argument("positionals", nargs="+")
    opts = parser.parse_args(tail)
    if getattr(opts, "worktree", False) and opts.ephemeral:
        parser.error("--worktree conflicts with --ephemeral")
    session = action != "fresh" and not getattr(opts, "last", False)
    if (len(opts.positionals) != 1 + session or opts.positionals[-1] != "-"
            or (session and not opts.positionals[0].strip())):
        parser.error("expected a session ID/name or --last, followed by stdin" if session
                     else "expected stdin only")
    return action, opts


def wait_until(path):
    deadline = time.monotonic() + 30
    while not path.exists():
        if time.monotonic() >= deadline:
            raise TimeoutError(str(path))
        time.sleep(0.01)


def descendant(marker, background, resistant):
    child = os.fork()
    if not child:
        def stopped(sig, _frame):
            marker("child-stopped").write_text(str(sig))
            if not resistant:
                os._exit(0)
        signal.signal(signal.SIGTERM, stopped)
        signal.alarm(30)
        marker("child-ready").write_text(str(os.getpid()))
        while True:
            signal.pause()
    wait_until(marker("child-ready"))
    if not background:
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        marker("parent-ready").touch()
        os.waitpid(child, 0)
        marker("child-reaped").touch()


def worktree(root, scenario):
    path = root / f"tree-{os.getpid()}"
    subprocess.run(["git", "worktree", "add", "--quiet", "--detach", path, "HEAD"], check=True)
    if scenario.get("dirty"):
        (path / "untracked").write_text("edit")
    if scenario.get("commit"):
        subprocess.run(["git", "commit", "--quiet", "--allow-empty", "-m", "worker"],
                       cwd=path, check=True)
    return path


def worker(opts, scenario, slot, marker):
    if scenario.get("hold"):
        wait_until(marker("release"))
    if scenario.get("delay"):
        time.sleep(scenario["delay"])
    for event in scenario.get("events", []):
        if isinstance(event, str):
            if event in ("file_change", "command_execution", "mcp_tool_call"):
                event = {"type": "item.completed", "item": {"type": event}}
            else:
                event = {"type": event}
        print(json.dumps(event))
    print(scenario.get("stdout", ""), end="", flush=True)
    print(scenario.get("stderr", ""), end="", file=sys.stderr, flush=True)
    for i in range(scenario.get("ticks", 0)):
        print(i, end="", file=getattr(sys, scenario["tick_stream"]), flush=True)
        time.sleep(0.35)
    if scenario.get("stall_stdout"):
        sys.stdout.buffer.write(b"x" * (2 ** 21))
        sys.stdout.flush()
        marker("flooded").touch()
        wait_until(marker("release"))
    if scenario.get("hang") or scenario.get("background") or scenario.get("resistant"):
        descendant(marker, scenario.get("background"), scenario.get("resistant"))
    code = scenario.get("code", 0)
    if opts.o and not code and not scenario.get("missing"):
        Path(opts.o).write_text("" if scenario.get("empty") else f"result from {slot}\n")
    return code


def main(argv):
    if argv == ["--version"] and "MOCK_ROOT" not in os.environ:
        print(VERSION)
        return 0
    root = Path(os.environ["MOCK_ROOT"])
    request = os.environ["MOCK_REQUEST"]

    def marker(suffix):
        return root / f"{request}.{suffix}"

    env = {k: os.environ[k] for k in ENV_KEYS if k in os.environ}
    for key in ("HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "CLI_WORKER_DISPATCH_WLOCK_DIR"):
        assert Path(env[key]).resolve().is_relative_to(root)
    slot = None
    if "CODEX_HOME" in env:
        home = Path(env["CODEX_HOME"]).resolve()
        assert home.is_relative_to(root)
        slot = "acc1" if home.name == ".codex" else home.name.removeprefix(".codex-")
    settings = json.loads(marker("settings").read_text())
    scenario = settings.get(slot, settings.get("*", {}))
    data = sys.stdin.buffer.read()
    kind = {("--version",): "version", ("login", "status"): "login",
            ("doctor", "--json"): "doctor", ("debug", "models", "--bundled"): "models",
            tuple(VALIDATE): "validate"}.get(tuple(argv), "worker")
    pid = os.getpid()
    record = dict(request=request, pid=pid, slot=slot, kind=kind, time=time.monotonic_ns(),
                  argv=argv, env=env, cwd=os.getcwd(), stdin_b64=base64.b64encode(data).decode())
    path = marker(f"{pid}.call.json")
    try:
        if kind == "worker":
            record["action"], opts = parse_worker(argv)
            assert env["CLI_WORKER_DISPATCH_ACTIVE"] == "1" and slot
            assert "CODEX_THREAD_ID" not in os.environ, "worker inherited its host's thread"
            if getattr(opts, "worktree", False):
                record["worktree"] = str(worktree(root, scenario))
        else:
            assert not data
    finally:
        tmp = path.with_suffix(".partial")
        tmp.write_text(json.dumps(record))
        tmp.replace(path)
    if kind == "version":
        print(VERSION)
    elif kind == "models":
        print(json.dumps({"models": [{"slug": "gpt-6.3-astra"}]}))
    elif kind == "doctor":
        print(json.dumps({"healthy": True, "slot": slot}))
    elif kind == "validate":
        print("invalid config" if scenario.get("invalid") else "No prompt provided via stdin.",
              file=sys.stderr)
        return 1
    elif kind == "login":
        if scenario.get("hold_login"):
            wait_until(marker("login-release"))
        logged_in = (home / ".mock-logged-in").is_file()
        for line in scenario.get("warnings", []):
            print("WARNING: " + line, file=sys.stderr)
        label = "Logged in using ChatGPT" if logged_in else "Not logged in"
        print(scenario.get("login", label), file=sys.stderr)
        return scenario.get("login_code", int(not logged_in))
    else:
        return worker(opts, scenario, slot, marker)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
