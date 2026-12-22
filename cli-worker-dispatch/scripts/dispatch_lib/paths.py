"""Filesystem layout and private, atomic state I/O."""

import hashlib
import json
import math
import os
from pathlib import Path
import secrets
import stat
import tempfile
import unicodedata

from . import StateError


class DispatchPaths:
    def __init__(self, env=None):
        self.env = dict(os.environ if env is None else env)
        get = self.env.get
        self.home = Path(get("HOME") or Path.home())
        cache = Path(get("XDG_CACHE_HOME") or self.home / ".cache")
        self.state_dir = cache / "cli-worker-dispatch"
        self.manager_slot_names_file = cache / "codex-account-manager" / "slot_account_names.json"
        self.config_dir = Path(get("XDG_CONFIG_HOME") or self.home / ".config") / "cli-worker-dispatch"
        self.priority_file = self.config_dir / "priority"
        self.disabled_file = self.config_dir / "disabled"
        self.disabled_lock_file = self.config_dir / ".disabled.lock"
        self.preferred_slot_file = self.state_dir / "preferred_codex_slot"
        self.state_lock_file = self.state_dir / "state.flock"
        self.reset_gen_file = self.state_dir / "reset_generation"
        self.cooldown_dir = self.state_dir / "cooldowns"
        self.lease_dir = self.state_dir / "leases"
        self.log_dir = self.state_dir / "logs"
        self.login_cache_file = self.state_dir / "login_cache.json"
        self.worktree_registry_file = self.state_dir / "worktrees.json"
        self.wlock_dir = Path(get("CLI_WORKER_DISPATCH_WLOCK_DIR")
                              or f"/tmp/.cli-worker-dispatch-wlocks-{os.getuid()}")


def reject_symlink(path):
    try:
        info = os.lstat(path)
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise StateError(f"cannot inspect {path}") from exc
    if stat.S_ISLNK(info.st_mode):
        raise StateError(f"refusing symlink: {path}")
    return info


def ensure_private_dir(path):
    path = Path(path)
    reject_symlink(path)
    try:
        path.mkdir(parents=True, mode=0o700, exist_ok=True)
        fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            info = os.fstat(fd)
            if info.st_uid != os.getuid():
                raise StateError(f"foreign directory: {path}")
            if stat.S_IMODE(info.st_mode) != 0o700:
                os.fchmod(fd, 0o700)
            info = os.fstat(fd)
            if (info.st_uid != os.getuid() or info.st_mode & 0o077
                    or stat.S_IMODE(info.st_mode) != 0o700
                    or not os.path.samestat(info, os.lstat(path))):
                raise StateError(f"cannot secure directory: {path}")
        finally:
            os.close(fd)
    except OSError as exc:
        raise StateError(f"cannot secure directory: {path}") from exc
    return path


def directory_identity(info):
    if not stat.S_ISDIR(info.st_mode):
        raise StateError("expected a directory")
    key = f"{info.st_dev}:{info.st_ino}".encode("ascii")
    return "id_" + hashlib.sha256(key).hexdigest()[:20]


def canonical_dir_identity(path):
    real = Path(os.path.realpath(path))
    try:
        return real, directory_identity(os.stat(real))
    except OSError as exc:
        raise StateError(f"cannot identify directory: {path}") from exc


def read_optional_text(path):
    """Return None for absent files. Never follow the final component."""
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, "r", encoding="utf-8", errors="replace", newline="") as stream:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                raise StateError(f"expected regular file: {path}")
            return stream.read()
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise StateError(f"cannot read {path}") from exc


def read_optional_json_dict(path, *, limit=256 * 1024):
    """Read a bounded, optional UTF-8 object. Treat unsafe or damaged files as absent."""
    def finite_number(raw):
        number = float(raw)
        if not math.isfinite(number):
            raise ValueError("non-finite JSON number")
        return number

    try:
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            info = os.stat(path.name, dir_fd=directory, follow_symlinks=False)
            if not stat.S_ISREG(info.st_mode) or info.st_size > limit:
                return None
            fd = os.open(path.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
        finally:
            os.close(directory)
        with os.fdopen(fd, "rb") as stream:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                return None
            data = stream.read(limit + 1)
        if len(data) <= limit:
            value = json.loads(data.decode("utf-8"), parse_constant=finite_number, parse_float=finite_number)
            if isinstance(value, dict):
                return value
    except (OSError, ValueError, RecursionError):
        pass
    return None


def _check_destination(dest):
    info = reject_symlink(dest)
    if info and not stat.S_ISREG(info.st_mode):
        raise StateError(f"unsafe destination: {dest}")


def _sync_directory(path):
    try:
        fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    except OSError:
        pass  # Directory fsync is unavailable on some filesystems.


def atomic_write_bytes(dest, data, mode=0o600, fsync=True):
    dest = Path(dest)
    _check_destination(dest)
    temp = dest.with_name(".dispatch-" + secrets.token_hex(16))
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW
    fd = os.open(temp, flags, 0o600)
    try:
        with os.fdopen(fd, "wb", closefd=False) as stream:
            stream.write(data)
            stream.flush()
            os.fchmod(fd, mode)
            if fsync:
                os.fsync(fd)
        _check_destination(dest)
        os.replace(temp, dest)
        if fsync:
            _sync_directory(dest.parent)
    finally:
        try:
            os.close(fd)
        finally:
            temp.unlink(missing_ok=True)


def atomic_write_text(dest, data, mode=0o600, fsync=True):
    atomic_write_bytes(dest, data.encode("utf-8"), mode, fsync)


def _case_sensitive(parent):
    if "PC_CASE_SENSITIVE" in os.pathconf_names:
        try:
            return bool(os.pathconf(parent, "PC_CASE_SENSITIVE"))
        except OSError:
            pass
    with tempfile.NamedTemporaryFile(dir=parent, prefix=".dispatch-case-") as probe:
        other = Path(probe.name).with_name(Path(probe.name).name.swapcase())
        return not other.exists()


def paths_refer_to_same_target(a, b):
    a, b = Path(a), Path(b)
    try:
        return a.samefile(b)
    except FileNotFoundError:
        pass
    # Walk up through any not-yet-created directories to an existing ancestor.
    def split(path):
        parts = [path.name]
        parent = path.parent
        while not parent.exists() and parent != parent.parent:
            parts.append(parent.name)
            parent = parent.parent
        return parent, parts

    pa, left = split(a)
    pb, right = split(b)
    if not pa.samefile(pb):
        return False
    if left == right:
        return True
    def folded(parts):
        return [unicodedata.normalize("NFD", part).casefold() for part in parts]
    return folded(left) == folded(right) and not _case_sensitive(pa)
