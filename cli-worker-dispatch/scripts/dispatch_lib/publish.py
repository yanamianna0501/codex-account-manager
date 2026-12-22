"""Preflight and publish worker results without exposing partially written files."""

from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timezone
import heapq
from itertools import islice
import json
import os
from pathlib import Path
import secrets
import selectors
import shutil
import stat
import sys
import time
from typing import Optional

from . import EXIT_ERR, StateError, UsageError, paths

TAIL_BYTES = 10 * 1024
TAIL_LINES = 80


def _check(dest, option, directory=None):
    try:
        info = os.stat(dest if directory is None else dest.name,
                       dir_fd=directory, follow_symlinks=False)
    except FileNotFoundError:
        return
    if stat.S_ISLNK(info.st_mode):
        raise StateError(f"refusing symlink path: {dest}")
    if stat.S_ISDIR(info.st_mode):
        raise UsageError(f"{option} destination is a directory: {dest}")
    if not stat.S_ISREG(info.st_mode):
        raise StateError(f"unsafe {option} destination: {dest}")


def validate_destinations(out=None, log=None, *, mkdir=False, dry_run=False):
    def validate(raw, option):
        if raw is None:
            return None
        dest = Path(raw)
        _check(dest, option)
        if not dest.parent.is_dir():
            if not mkdir or dest.parent.exists():
                raise UsageError(f"parent directory does not exist for: {raw}")
            if not dry_run:
                dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        return dest.parent.resolve() / dest.name

    out, log = validate(out, "--out"), validate(log, "--log")
    if out and log and paths.paths_refer_to_same_target(out, log):
        raise UsageError("--log and --out require distinct destinations")
    return out, log


@contextmanager
def _atomic(dest, option):
    dest = Path(dest)
    directory = os.open(dest.parent, os.O_DIRECTORY | os.O_RDONLY | os.O_NOFOLLOW)
    try:
        _check(dest, option, directory)
        tmp = ".dispatch-" + secrets.token_hex(16)
        fd = os.open(tmp, os.O_WRONLY | os.O_EXCL | os.O_CREAT | os.O_NOFOLLOW,
                     0o600, dir_fd=directory)
        try:
            with os.fdopen(fd, "wb") as stream:
                yield stream
                stream.flush()
                os.fsync(fd)
                _check(dest, option, directory)
                if not os.path.samestat(os.fstat(fd), os.stat(tmp, dir_fd=directory, follow_symlinks=False)):
                    raise StateError("publication staging file replaced")
                os.replace(tmp, dest.name, src_dir_fd=directory, dst_dir_fd=directory)
            try:
                os.fsync(directory)
            except OSError:
                pass
        finally:
            try:
                os.unlink(tmp, dir_fd=directory)
            except FileNotFoundError:
                pass
    finally:
        os.close(directory)


def publish_out(staged, dest):
    try:
        fd = os.open(staged, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        fd = None
    error = f"--out requested but worker produced no non-empty output message file: {dest}"
    if fd is None:
        raise StateError(error)
    with os.fdopen(fd, "rb") as source:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or not info.st_size:
            raise StateError(error)
        with _atomic(dest, "--out") as target:
            shutil.copyfileobj(source, target)
            if target.tell() != info.st_size:
                raise StateError(error)


@dataclass
class Attempt:
    slot: str
    mode: str
    stdout: Path
    stderr: Path
    started: str
    code: int = 0
    classification: str = "success"
    reason: str = "ok"
    duration: float = 0.0
    scope: str = "account"
    http_status: Optional[int] = None
    retry_source: str = "default"


def timestamp():
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds")


def publish_log(dest, attempts):
    with _atomic(dest, "--log") as log:
        for index, a in enumerate(attempts, 1):
            log.write((f"=== attempt {index} | slot={a.slot} | started={a.started} | "
                       f"mode={a.mode} ===\n").encode())
            for name in ("stdout", "stderr"):
                log.write(f"[{name}]\n".encode())
                with open(getattr(a, name), "rb") as source:
                    shutil.copyfileobj(source, log)
                    if source.tell():
                        source.seek(-1, os.SEEK_END)
                        if source.read(1) != b"\n":
                            log.write(b"\n")
            log.write((f"=== end attempt {index} | exit_code={a.code} | "
                       f"classification={a.classification} | reason={a.reason} | "
                       f"duration={a.duration:.3f}s ===\n").encode())


def _logs(layout, suffix=".log"):
    paths.reject_symlink(layout.state_dir)
    if not paths.reject_symlink(layout.log_dir):
        return
    with os.scandir(layout.log_dir) as entries:
        for entry in entries:
            if entry.name.startswith("fail_") and entry.name.endswith(suffix):
                try:
                    info = entry.stat(follow_symlinks=False)
                except FileNotFoundError:
                    continue
                if stat.S_ISREG(info.st_mode):
                    yield info.st_mtime_ns, Path(entry.path)


def list_logs(layout):
    return [path for _, path in sorted(_logs(layout), reverse=True)]


def list_log_info(layout):
    rows = []
    for mtime_ns, path in sorted(_logs(layout), reverse=True):
        sibling = path.with_suffix(".json")
        data = paths.read_optional_json_dict(sibling)
        if data is not None and (
                type(data.get("schema_version")) is not int or data["schema_version"] != 1
                or data.get("log_id") != path.stem or not isinstance(data.get("created_at"), str)
                or type(data.get("final_exit_code")) is not int
                or not isinstance(data.get("attempts"), list)
                or not all(isinstance(item, dict) for item in data["attempts"])):
            data = None
        rows.append(dict(log_id=path.stem, path=str(path), sidecar_path=str(sibling),
                         mtime=mtime_ns / 1e9, sidecar=data))
    return rows


def _remove_sidecar(path):
    try:
        if stat.S_ISREG(path.lstat().st_mode):
            path.unlink()
    except FileNotFoundError:
        pass


def prune_logs(layout, *, periodic=False):
    """Limit memory and removals per pass, including on successful dispatches."""
    if not layout.log_dir.is_dir():
        return
    paths.reject_symlink(layout.state_dir)
    paths.reject_symlink(layout.log_dir)
    now = time.time()
    marker = layout.log_dir / ".last-prune"
    previous = paths.reject_symlink(marker)
    if periodic and previous and 0 <= now - previous.st_mtime < 3600:
        return
    newest = []
    for item in islice(_logs(layout), 512):
        if item[0] >= (now - 7 * 86400) * 1e9:
            heapq.heappush(newest, item)
            if len(newest) <= 50:
                continue
            item = heapq.heappop(newest)
        item[1].unlink(missing_ok=True)
        _remove_sidecar(item[1].with_suffix(".json"))
    for _, path in islice(_logs(layout, ".json"), 512):
        try:
            path.with_suffix(".log").lstat()
        except FileNotFoundError:
            _remove_sidecar(path)
    if periodic:
        paths.atomic_write_text(marker, "", fsync=False)


def _failure_metadata(dest, attempts, final_exit_code):
    if final_exit_code is None:
        final_exit_code = attempts[-1].code if attempts else EXIT_ERR
    # Only fixed diagnostic labels belong here. Model and timezone suffixes
    # can contain arbitrary fragments of worker output.
    return dict(schema_version=1, log_id=dest.stem, created_at=timestamp(),
                final_exit_code=final_exit_code,
                attempts=[
                    dict(index=i, slot=a.slot, started_at=a.started, mode=a.mode, exit_code=a.code,
                         duration_sec=round(a.duration, 3), classification=a.classification,
                         reason=a.reason, scope=a.scope.partition(":")[0], http_status=a.http_status,
                         retry_source=a.retry_source.partition(":")[0])
                    for i, a in enumerate(attempts, 1)
                ])


def failure_log(layout, attempts, *, final_exit_code=None):
    if layout.env.get("CODEX_DISABLE_AUTO_LOGS") == "1":
        return None
    paths.ensure_private_dir(layout.state_dir)
    directory = paths.ensure_private_dir(layout.log_dir)
    dest = directory / (time.strftime("fail_%Y%m%d_%H%M%S_") + f"{os.getpid()}_{secrets.token_hex(4)}.log")
    publish_log(dest, attempts)
    try:
        data = _failure_metadata(dest, attempts, final_exit_code)
        paths.atomic_write_text(dest.with_suffix(".json"), json.dumps(data, allow_nan=False) + "\n")
    except (OSError, StateError, TypeError, ValueError):
        pass  # The original failure log is still usable.
    prune_logs(layout)
    return dest


def _large(streams):
    remaining, lines = 2 * TAIL_BYTES, 0
    for path in streams:
        with open(path, "rb") as source:
            data = source.read(remaining + 1)
        remaining -= len(data)
        lines += data.count(b"\n") + bool(data and not data.endswith(b"\n"))
        if remaining < 0 or lines > 2 * TAIL_LINES:
            return True
    return False


def tail(path, jsonl=False):
    with open(path, "rb") as source:
        start = max(0, source.seek(0, os.SEEK_END) - TAIL_BYTES)
        source.seek(max(0, start - 1))
        partial = start and source.read(1) != b"\n"
        data = source.read()
    if partial:
        data = data.partition(b"\n")[2] if jsonl else data.lstrip(bytes(range(128, 192)))
    lines = data.split(b"\n")
    if data.endswith(b"\n"):
        lines.pop()
    lines = lines[-TAIL_LINES:]
    if jsonl:
        events = []
        for line in lines:
            try:
                if isinstance(json.loads(line), dict):
                    events.append(line)
            except (ValueError, RecursionError):
                continue
        lines = events
    return b"\n".join(lines) + (b"\n" if lines and data.endswith(b"\n") else b"")



def _write_fd(target, data, signals, deadline):
    """Replay directly to real pipes, keeping timeout exits and signals responsive."""
    fd = target.fileno()
    blocking = os.get_blocking(fd)
    os.set_blocking(fd, False)
    try:
        remaining = memoryview(data)
        while remaining:
            if signals.signum:
                return False
            try:
                remaining = remaining[os.write(fd, remaining):]
            except BlockingIOError:
                delay = None if deadline is None else deadline - time.monotonic()
                if delay is not None and delay <= 0:
                    return False
                with selectors.PollSelector() as selector:
                    selector.register(fd, selectors.EVENT_WRITE)
                    selector.register(signals.reader, selectors.EVENT_READ)
                    for key, _ in selector.select(delay):
                        if key.fd == signals.reader:
                            signals.drain()
    finally:
        os.set_blocking(fd, blocking)
    return True


def replay(attempt, *, jsonl=False, log=None, stdout=None, stderr=None, signals=None, deadline=None):
    stdout = sys.stdout.buffer if stdout is None else stdout
    stderr = sys.stderr.buffer if stderr is None else stderr
    streams = attempt.stdout, attempt.stderr
    truncated = attempt.code and _large(streams)
    for path, target in zip(streams, (stdout, stderr)):
        try:
            if truncated:
                data = tail(path, jsonl and target is stdout)
                if target is stderr:
                    if data and not data.endswith(b"\n"):
                        data += b"\n"
                    note = f" (saved full log to: {log})" if log else ""
                    data += f"[dispatch] failure output truncated{note}\n".encode()
                if signals:
                    _write_fd(target, data, signals, deadline)
                else:
                    target.write(data)
            else:
                with open(path, "rb") as source:
                    if signals:
                        for chunk in iter(lambda: source.read(65536), b""):
                            if not _write_fd(target, chunk, signals, deadline):
                                break
                    else:
                        shutil.copyfileobj(source, target)
            target.flush()
        except BrokenPipeError:
            # Avoid retrying a buffered write at interpreter shutdown.
            if not signals and (target is sys.stdout.buffer or target is sys.stderr.buffer):
                with open(os.devnull, "wb") as sink:
                    os.dup2(sink.fileno(), target.fileno())
