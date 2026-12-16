#!/usr/bin/env python3
"""Loopback web console and per-port daemon controls."""
import argparse
import fcntl
import http.client
import json
import os
import signal
import subprocess
import sys
import threading
import time
import webbrowser
from pathlib import Path

from codex_manager.paths import AppPaths, private_dir, regular
from codex_manager.server import Server


def running(pid_file, port):
    if not regular(pid_file):
        return None
    try:
        with os.fdopen(os.open(pid_file, os.O_RDONLY | os.O_NOFOLLOW)) as handle:
            try:
                fcntl.flock(handle, fcntl.LOCK_SH | fcntl.LOCK_NB)
                return None
            except BlockingIOError:
                pid = int(handle.read())
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
        try:
            conn.request("GET", "/api/health")
            health = json.load(conn.getresponse())
            if health.get("service") == "codex-account-manager" and health.get("pid") == pid and pid > 1:
                return pid
        finally:
            conn.close()
    except (OSError, ValueError, http.client.HTTPException):
        return None


def control(args, folder, pid_file, url):
    pid = running(pid_file, args.port)
    if args.command == "stop":
        if not pid:
            print("未检测到可验证的后台服务")
            return 1
        os.kill(pid, signal.SIGTERM)
        for _ in range(200):
            if not pid_file.exists():
                print("服务已停止")
                return 0
            time.sleep(.1)
        raise SystemExit("服务仍在关闭中")
    if not pid and args.command == "start":
        log = folder / f"server-{args.port}.log"
        regular(log)
        with os.fdopen(os.open(log, os.O_WRONLY | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW, 0o600), "a") as out:
            proc = subprocess.Popen([sys.executable, str(Path(__file__).resolve()), "daemon",
                                     "--port", str(args.port)], stdin=subprocess.DEVNULL,
                                    stdout=out, stderr=out, start_new_session=True)
        for _ in range(60):
            pid = running(pid_file, args.port)
            if pid:
                break
            if proc.poll() is not None:
                break
            time.sleep(.1)
        if not pid:
            raise SystemExit(f"启动失败，日志位于 {log}")
    if not pid:
        print("后台服务未运行")
        return 1
    print(f"Codex Account Manager  {url}  PID {pid}")
    if args.open:
        webbrowser.open(url)
    return 0


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["foreground", "start", "stop", "status", "daemon"],
                        nargs="?", default="foreground")
    parser.add_argument("--host", choices=["127.0.0.1"], default="127.0.0.1")
    parser.add_argument("--port", type=int, default=4319)
    parser.add_argument("--open", action="store_true")
    args = parser.parse_args()
    if not 1 <= args.port <= 65535:
        parser.error("端口必须在 1 到 65535 之间")
    url = f"http://{args.host}:{args.port}/"
    folder = private_dir(AppPaths.from_env().manager)
    pid_file = folder / f"server-{args.port}.pid"
    if args.command in ("start", "stop", "status"):
        return control(args, folder, pid_file, url)
    with Server((args.host, args.port)) as server:
        fd = None
        if args.command == "daemon":
            regular(pid_file)
            fd = os.open(pid_file, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            os.ftruncate(fd, 0)
            os.write(fd, str(os.getpid()).encode())

        def stop(*_):
            threading.Thread(target=server.shutdown, daemon=True).start()

        for sig in (signal.SIGINT, signal.SIGTERM):
            signal.signal(sig, stop)
        print(f"Codex Account Manager  {url}", flush=True)
        if args.open:
            threading.Thread(target=webbrowser.open, args=(url,), daemon=True).start()
        server.serve_forever(poll_interval=.15)
    if fd is not None:
        pid_file.unlink(missing_ok=True)
        os.close(fd)


if __name__ == "__main__":
    sys.exit(main())
