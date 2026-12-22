"""Workspace identities and nonblocking hierarchical write locks."""

from contextlib import contextmanager, ExitStack
import fcntl
import hashlib
import json
import os
from pathlib import Path
import stat
import time

from . import LockContendedError, StateError, UsageError
from .paths import ensure_private_dir


def _key(path):
    info = path.stat()
    if not stat.S_ISDIR(info.st_mode):
        raise NotADirectoryError(str(path))
    return info.st_dev, info.st_ino


def _lock(stack, directory, key, exclusive, metadata):
    # Keep the original filename compatible with active Bash workers.
    digest = hashlib.sha256(f"{key[0]}:{key[1]}".encode()).hexdigest()[:16]
    path = directory / (digest + ".lock")
    fd = os.open(path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW | os.O_CLOEXEC
                 | os.O_NONBLOCK, 0o600)
    stack.callback(os.close, fd)
    info = os.fstat(fd)
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_nlink != 1:
        raise StateError(f"unsafe write lock: {path}")
    try:
        operation = fcntl.LOCK_EX if exclusive else fcntl.LOCK_SH
        fcntl.flock(fd, operation | fcntl.LOCK_NB)
    except BlockingIOError:
        holder = os.pread(fd, 4096, 0).decode("utf-8", "replace")
        raise LockContendedError(
            "another --mode write worker is already active on this workspace"
            + (f" ({holder})" if holder else " (overlapping root)")) from None
    if not os.path.samestat(info, path.lstat()):
        raise StateError(f"replaced write lock: {path}")
    if exclusive:
        os.fchmod(fd, 0o600)
        os.ftruncate(fd, 0)
        with os.fdopen(fd, "w", closefd=False) as stream:
            json.dump(metadata, stream)
        stack.callback(os.ftruncate, fd, 0)


class WorkspaceLocks:
    def __init__(self, paths, mode, cwd, add_dirs=()):
        if mode == "ro" and add_dirs:
            raise UsageError("--add-dir requires --mode write or --mode worktree")
        if mode not in ("ro", "write", "worktree"):
            raise UsageError(f"invalid codex --mode '{mode}'")
        self.paths, self.mode = paths, mode
        self.identities = {}
        roots = {}
        additions = []
        for index, raw in enumerate((cwd, *add_dirs)):
            original = Path(raw).absolute()
            real = Path(os.path.realpath(original))
            try:
                key = _key(real)
            except OSError:
                raise UsageError(f"directory does not exist: {raw}") from None
            self.identities[original] = self.identities[real] = key
            if not index:
                self.cwd = real
            if index:
                additions.append(real)
            if index or mode == "write":
                roots[key] = real
        self.add_dirs = tuple(dict.fromkeys(additions))
        # Shared ancestor locks let siblings run concurrently while excluding
        # an independent dispatch targeting any parent, in either order.
        self.keys = sorted(roots)
        self.ancestors = {}
        for root in roots.values():
            for parent in root.parents:
                key = _key(parent)
                if key in roots:
                    raise UsageError(f"overlapping writable roots: {parent} and {root}")
                self.ancestors[parent] = key

    def verify_identities(self):
        for path, expected in {**self.identities, **self.ancestors}.items():
            try:
                if _key(path) == expected:
                    continue
            except OSError:
                pass
            raise StateError(f"workspace directory replaced: {path}")

    @contextmanager
    def acquire(self):
        self.verify_identities()
        with ExitStack() as stack:
            if self.keys:
                directory = ensure_private_dir(self.paths.wlock_dir)
                metadata = dict(pid=os.getpid(), mode=self.mode, cwd=str(self.cwd),
                                started_at=int(time.time()))
                for key in sorted(set(self.keys).union(self.ancestors.values())):
                    _lock(stack, directory, key, key in self.keys, metadata)
            self.verify_identities()
            yield self
