"""Short-lived Codex stdio connections and bounded interactive login sessions."""
from __future__ import annotations

import json
import math
import os
import re
import secrets
import select
import signal
import subprocess
import threading
import time
from collections import deque
from contextlib import contextmanager, suppress
from datetime import datetime, timezone
from pathlib import Path

from .paths import Forbidden, check_cli_home, guard_auth_home, read_text, regular

INITIALIZE = {"clientInfo": {"name": "codex_account_manager", "title": "Codex Account Manager",
                             "version": "1.0.0"}, "capabilities": None}
SNAPSHOT_MAX_AGE = 86400


class RpcError(Exception):
    pass


def _check_home(home):
    check_cli_home(home)
    regular(home / "config.toml")


def _guard_auth(home, slot=None, primary=None):
    guard_auth_home(home, slot, primary)
    _check_home(home)


@contextmanager
def _process(binary, home, *args, stdout=subprocess.PIPE, env=None):
    _check_home(home)
    env = os.environ.copy() if env is None else env.copy()
    for name in ("CLI_WORKER_DISPATCH_ACTIVE", "CODEX_THREAD_ID"):
        env.pop(name, None)
    env["CODEX_HOME"] = str(home)
    with subprocess.Popen([binary, *args], cwd=home, env=env, stdin=subprocess.PIPE,
                          stdout=stdout, stderr=subprocess.DEVNULL,
                          start_new_session=True, bufsize=0) as proc:
        try:
            yield proc
        finally:
            # The npm wrapper can exit before the native child. Signal the whole
            # group even if the wrapper has exited. Always reap the direct child.
            for sig in (signal.SIGTERM, signal.SIGKILL):
                try:
                    os.killpg(proc.pid, sig)
                except OSError:
                    if proc.poll() is None:
                        proc.send_signal(sig)
                if sig == signal.SIGTERM:
                    with suppress(subprocess.TimeoutExpired):
                        proc.wait(timeout=.3)
            proc.wait()


def cli_command(home, binary, args, timeout=3, *, cancel=None):
    with _process(binary, home, *args) as proc:
        deadline = time.monotonic() + timeout
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or cancel and cancel.is_set():
                raise TimeoutError
            try:
                out, _ = proc.communicate(timeout=min(.2, remaining) if cancel else remaining)
                break
            except subprocess.TimeoutExpired:
                if not cancel:
                    raise
        return proc.returncode, out.decode(errors="replace").strip()


def restart_app_daemon(home, binary):
    # Do not pass API credentials or task-specific variables to a persistent daemon.
    keys = ("PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG", "LC_ALL",
            "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
            "DBUS_SESSION_BUS_ADDRESS")
    env = {key: os.environ[key] for key in keys if key in os.environ}
    try:
        with _process(binary, home, "app-server", "daemon", "restart",
                      stdout=subprocess.DEVNULL, env=env) as proc:
            proc.communicate(timeout=10)
            if proc.returncode == 0:
                return True, None
    except RPC_FAILURES:
        pass
    return False, "守护进程重启失败，请手动重启或重开 Codex 窗口"


class StdioRPC:
    def __init__(self, home, binary="codex", timeout=12, *, cancel=None):
        self.home = Path(home)
        self.timeout = timeout
        self.cancel = cancel
        self.process = _process(binary, self.home, "app-server", "--listen", "stdio://")
        self.pending = deque(maxlen=128)
        self.buf = bytearray()
        self.seq = 0

    def __enter__(self):
        self.deadline = time.monotonic() + self.timeout
        self.proc = self.process.__enter__()
        try:
            hello = self.call("initialize", INITIALIZE)
            if not isinstance(hello, dict):
                raise RpcError("Codex 初始化响应无效")
            if hello.get("codexHome") and not os.path.samefile(hello["codexHome"], self.home):
                raise Forbidden("CLI 返回了不同的槽位目录")
            self.send(method="initialized")
            return self
        except BaseException:
            self.close()
            raise

    def close(self):
        self.process.__exit__(None, None, None)

    def __exit__(self, *_):
        self.close()

    def send(self, **fields):
        packet = json.dumps({"jsonrpc": "2.0", **fields}, separators=(",", ":")) + "\n"
        self.proc.stdin.write(packet.encode())

    def receive(self, deadline):
        while time.monotonic() < deadline:
            if self.cancel and self.cancel.is_set():
                raise RpcError("服务正在关闭")
            index = self.buf.find(b"\n")
            if index < 0:
                remaining = max(0, deadline - time.monotonic())
                ready, _, _ = select.select([self.proc.stdout], [], [], min(.2, remaining) if self.cancel else remaining)
                if not ready:
                    continue
                chunk = os.read(self.proc.stdout.fileno(), 65536)
                if not chunk:
                    raise RpcError("Codex 连接已关闭")
                self.buf.extend(chunk)
                if len(self.buf) > 16 * 1024 * 1024:
                    raise RpcError("Codex 响应过大")
                continue
            line = self.buf[:index]
            del self.buf[:index + 1]
            try:
                obj = json.loads(line)
            except (ValueError, UnicodeError):
                continue
            if isinstance(obj, dict):
                return obj
        raise TimeoutError("Codex 请求超时")

    def call(self, method, params=None, *, deadline=None):
        if method == "account/read":
            params = {"refreshToken": False}
        if method in ("account/login/start", "account/logout"):
            _guard_auth(self.home)
        self.seq += 1
        self.send(id=self.seq, method=method, **({"params": params} if params is not None else {}))
        while True:
            msg = self.receive(deadline or self.deadline)
            if "method" in msg:
                if "id" in msg:
                    self.send(id=msg["id"], error={"code": -32601, "message": "Unsupported"})
                else:
                    self.pending.append(msg)
            elif msg.get("id") == self.seq:
                if msg.get("error") is not None:
                    raise RpcError(f"Codex 调用失败 · {method}")
                return msg.get("result")


def _pool(snapshot):
    pool = dict(snapshot)
    windows = [pool[k] for k in ("primary", "secondary") if isinstance(pool.get(k), dict)]
    pool["windows"] = windows
    for key, mins in (("fiveHour", 300), ("weekly", 10080)):
        pool[key] = next((w for w in windows if w.get("windowDurationMins") == mins), None)
    pool["otherWindows"] = [w for w in windows if w.get("windowDurationMins") not in (300, 10080)]
    return pool


def normalize_limits(data, source="rpc", timestamp=None):
    by_id = {k: _pool(v) for k, v in (data.get("rateLimitsByLimitId") or {}).items()
             if isinstance(v, dict)}
    main = _pool(data.get("rateLimits") or {})
    matching = by_id.get(main.get("limitId") or "codex")
    if not main["windows"] and not matching and not main.get("limitId"):
        matching = next(iter(by_id.values()), None)
    if matching:
        # Only complete missing windows from the same pool. Keep explicit
        # null metadata (especially spend-control state) from the live view.
        for k, v in matching.items():
            if k not in main or k in ("fiveHour", "weekly") and main[k] is None:
                main[k] = v
        for key in ("windows", "otherWindows"):
            for window in matching[key]:
                if window not in main[key]:
                    main[key].append(window)
    return {**data, "rateLimits": main, "rateLimitsByLimitId": by_id,
            "source": source, "snapshotTimestamp": timestamp}


def _camel(value):
    if isinstance(value, list):
        return [_camel(item) for item in value]
    if not isinstance(value, dict):
        return value
    return {("windowDurationMins" if k == "window_minutes" else
             re.sub(r"_([a-z])", lambda m: m[1].upper(), k)): _camel(v)
            for k, v in value.items()}


def snapshot_epoch(value):
    if type(value) in (int, float):
        return value if math.isfinite(value) else None
    if isinstance(value, str):
        with suppress(ValueError, OSError, OverflowError):
            stamp = datetime.fromisoformat(value)
            if stamp.tzinfo is None:
                stamp = stamp.replace(tzinfo=timezone.utc)
            return stamp.timestamp()


def rollout_cache(home, min_snapshot_epoch=0, max_age_sec=SNAPSHOT_MAX_AGE, *, notes=None):
    oldest = time.time() - max_age_sec
    root = Path(home) / "sessions"
    if root.is_symlink() or not root.is_dir():
        return None
    folders = [root]
    for _ in range(3):
        folders = [p for parent in folders for p in parent.iterdir()
                   if not p.is_symlink() and p.is_dir()]
    files = []
    for folder in folders:
        for p in folder.glob("rollout-*.jsonl"):
            with suppress(OSError):
                if regular(p):
                    files.append((p.stat().st_mtime_ns, p))
    for _, path in sorted(files, reverse=True)[:5]:
        try:
            lines = read_text(path, tail=4 * 1024 * 1024).splitlines()
        except OSError:
            continue
        for line in reversed(lines):
            if "token_count" not in line or "rate_limits" not in line:
                continue
            try:
                event = json.loads(line)
                payload = event["payload"]
                if (event["type"] == "event_msg" and payload["type"] == "token_count"
                        and isinstance(payload.get("rate_limits"), dict)):
                    stamp = snapshot_epoch(event.get("timestamp"))
                    reason = None
                    if stamp is None:
                        reason = "离线快照时间无效，已跳过"
                    elif min_snapshot_epoch is not None and stamp < min_snapshot_epoch:
                        reason = "已跳过账号切换前的离线快照"
                    elif stamp < oldest:
                        reason = "离线快照已过期，已跳过"
                    if reason:
                        if notes is not None and reason not in notes:
                            notes.append(reason)
                        continue
                    return normalize_limits({"rateLimits": _camel(payload["rate_limits"])},
                                            "rollout_cache", event.get("timestamp"))
            except (ValueError, TypeError, KeyError, AttributeError):
                continue


RPC_FAILURES = (RpcError, OSError, subprocess.SubprocessError, ValueError)


def probe_slot(codex_home, binary="codex", timeout=12, *, cancel=None,
               min_snapshot_epoch=0, max_age_sec=SNAPSHOT_MAX_AGE):
    if cancel and cancel.is_set():
        return {"loggedIn": None}
    home = Path(codex_home)
    _check_home(home)
    result = {"account": None, "loggedIn": None, "usage": None, "source": None}
    deadline = time.monotonic() + timeout
    try:
        # Reserve time for CLI status when initialization or identity hangs.
        with StdioRPC(home, binary, timeout - min(1.5, timeout * .15), cancel=cancel) as rpc:
            account = rpc.call("account/read", {"refreshToken": False})
            if not isinstance(account, dict) or "account" not in account:
                raise RpcError("账号信息不可用")
            result.update(account, loggedIn=account["account"] is not None)
            if not result["loggedIn"]:
                return dict(result, quotaSource=None, refreshedAt=int(time.time()))
            rpc.deadline = deadline
            limits = rpc.call("account/rateLimits/read", {"excludeResetCreditDetails": False})
            if not isinstance(limits, dict) or not (limits.get("rateLimits") or limits.get("rateLimitsByLimitId")):
                raise RpcError("额度信息不可用")
            result.update(normalize_limits(limits))
            with suppress(*RPC_FAILURES):
                result["usage"] = rpc.call("account/usage/read", {},
                                           deadline=min(deadline, time.monotonic() + 2))
    except RPC_FAILURES as error:
        if cancel and cancel.is_set():
            return result
        result["warning"] = "Codex 请求超时" if isinstance(error, TimeoutError) else "实时查询不可用"
        if result["loggedIn"] is None and time.monotonic() < deadline:
            with suppress(*RPC_FAILURES):
                code, _ = cli_command(home, binary, ["login", "status"],
                                      min(3, max(0.01, deadline - time.monotonic())), cancel=cancel)
                result["loggedIn"] = code == 0
        notes = []
        if result["loggedIn"] is not False:
            with suppress(OSError):
                result.update(rollout_cache(home, min_snapshot_epoch, max_age_sec, notes=notes) or {})
        if notes:
            result["snapshotNote"] = "；".join(notes)
            result["warning"] += " · " + result["snapshotNote"]
    result["quotaSource"] = result["source"]
    result["refreshedAt"] = int(time.time())
    return result


def logout_slot(codex_home, binary="codex", *, primary=None, slot=None):
    home = Path(codex_home)
    _guard_auth(home, slot, primary)
    with StdioRPC(home, binary) as rpc:
        _guard_auth(home, slot, primary)
        rpc.call("account/logout")


class LoginSessionManager:
    """A single worker owns each stream, including the cancel request."""
    def __init__(self, binary="codex", on_complete=None, ttl=600, primary=None):
        self.binary = binary
        self.primary = primary
        self.on_complete = on_complete
        self.ttl = ttl
        self.lock = threading.RLock()
        self.sessions = {}
        self.workers = {}
        self.stopping = False

    def start_login(self, slot, codex_home, mode="chatgpt"):
        home = Path(codex_home)
        _guard_auth(home, slot, self.primary)
        if mode not in ("chatgpt", "chatgptDeviceCode"):
            raise ValueError("登录方式无效")
        sid = secrets.token_urlsafe(24)
        with self.lock:
            if self.stopping:
                raise RpcError("服务正在关闭")
            if any(self.sessions[k]["slot"] == slot for k in self.workers):
                raise RpcError("该槽位正在登录")
            for key in list(self.sessions):
                if key not in self.workers and self.sessions[key]["expiresAt"] < time.time():
                    del self.sessions[key]
            rpc = StdioRPC(home, self.binary)
            rpc.__enter__()
            try:
                _guard_auth(home, slot, self.primary)
                data = rpc.call("account/login/start", {"type": mode})
                fields = ("authUrl",) if mode == "chatgpt" else ("verificationUrl", "userCode")
                if not isinstance(data, dict) or data.get("type") != mode or not all(
                        isinstance(data.get(k), str) and data[k] for k in ("loginId", *fields)):
                    raise RpcError("登录响应无效")
                session = dict(sessionId=sid, slot=slot, status="pending", type=mode,
                               expiresAt=time.time() + self.ttl,
                               **{key: data[key] for key in ("loginId", *fields)})
                cancel = threading.Event()
                worker = threading.Thread(target=self._watch, args=(session, rpc, cancel), daemon=True)
                self.sessions[sid] = session
                self.workers[sid] = (cancel, worker)
                worker.start()
                return session.copy()
            except BaseException:
                rpc.close()
                self.workers.pop(sid, None)
                self.sessions.pop(sid, None)
                raise

    def _watch(self, session, rpc, cancel):
        deadline = time.monotonic() + self.ttl
        status, message = "failed", "登录连接中断"
        try:
            while True:
                now = time.monotonic()
                if cancel.is_set() or now >= deadline:
                    status = "canceled"
                    message = "已取消" if cancel.is_set() else "登录已超时"
                    with suppress(*RPC_FAILURES):
                        rpc.call("account/login/cancel", {"loginId": session["loginId"]}, deadline=now + 2)
                    break
                try:
                    msg = rpc.pending.popleft() if rpc.pending else rpc.receive(min(deadline, now + .2))
                except TimeoutError:
                    continue
                params = msg.get("params") or {}
                if msg.get("method") == "account/updated":
                    with self.lock:
                        session["authMode"] = params.get("authMode")
                        session["planType"] = params.get("planType")
                if (msg.get("method") == "account/login/completed"
                        and params.get("loginId") in (None, session["loginId"])):
                    status = "completed" if params.get("success") else "failed"
                    message = None if status == "completed" else "授权失败，请重新登录"
                    break
        except RPC_FAILURES:
            pass
        finally:
            rpc.close()
            if status == "completed":
                try:
                    check_cli_home(rpc.home)
                except OSError:
                    status, message = "failed", "登录后凭据文件或目录不安全"
            with self.lock:
                for key in ("authUrl", "verificationUrl", "userCode"):
                    session.pop(key, None)
                session.update(status=status, error=message)
                del self.workers[session["sessionId"]]
                if self.on_complete:
                    self.on_complete(session["slot"])

    def get_session(self, session_id):
        with self.lock:
            if session_id not in self.sessions:
                raise FileNotFoundError("登录会话不存在")
            return self.sessions[session_id].copy()

    def cancel_session(self, session_id):
        with self.lock:
            job = self.workers.get(session_id)
        if job:
            job[0].set()
            job[1].join()
        return self.get_session(session_id)

    def shutdown_all(self):
        with self.lock:
            self.stopping = True
            jobs = list(self.workers.values())
        for event, _ in jobs:
            event.set()
        for _, thread in jobs:
            thread.join()
