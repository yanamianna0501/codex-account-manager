"""Inspect Git worktrees and maintain the dispatch-owned recovery registry."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import dataclass
import fcntl
import json
import os
from pathlib import Path
import secrets
import subprocess
import threading
from typing import Optional

from . import StateError, UsageError
from .paths import atomic_write_text, directory_identity, read_optional_text, reject_symlink
from .publish import timestamp
from .state import bounded_flock


def _git(cwd, *args):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    try:
        return subprocess.check_output(["git", "--no-optional-locks", *args], cwd=cwd,
                                       env=env, stderr=subprocess.DEVNULL,
                                       stdin=subprocess.DEVNULL, timeout=10)
    except (OSError, subprocess.SubprocessError) as exc:
        raise StateError(f"cannot run git {' '.join(args[:2])} in {cwd}") from exc


@dataclass
class Snapshot:
    repo: Path
    head: str
    trees: dict
    created: Optional[Path] = None


def _root(cwd):
    return Path(os.fsdecode(_git(cwd, "rev-parse", "--show-toplevel").removesuffix(b"\n"))).resolve()


def snapshot(cwd):
    return _snapshot(_root(cwd))


def _snapshot(root):
    head = _git(root, "rev-parse", "HEAD").strip().decode("ascii")
    return Snapshot(root, head, _trees(root))


def _trees(root):
    raw = _git(root, "worktree", "list", "--porcelain", "-z")
    trees = {}
    for block in raw.split(b"\0\0"):
        if block:
            fields = dict(os.fsdecode(row).partition(" ")[::2] for row in block.split(b"\0"))
            if "worktree" not in fields:
                raise StateError("invalid Git worktree list")
            trees[Path(fields["worktree"]).resolve()] = fields
    if root not in trees:
        raise StateError(f"cannot identify worktree: {root}")
    return trees


def inspect(path, base):
    try:
        dirty = bool(_git(path, "status", "--porcelain", "--untracked-files=normal"))
        head = _git(path, "rev-parse", "HEAD").strip().decode("ascii")
    except StateError:
        return "unknown"
    if dirty:
        return "dirty"
    return "clean" if head == base else "HEAD changed"


def clean_bases(roots):
    """Require positive evidence before retrying against non-isolated writable roots."""
    bases = {}
    for path in roots:
        try:
            head = _git(path, "rev-parse", "HEAD").strip().decode("ascii")
        except StateError:
            return None
        if inspect(path, head) != "clean":
            return None
        bases[path] = head
    return bases


def _thread_id(stdout):
    with open(stdout, "rb") as stream:
        for line in stream:
            try:
                event = json.loads(line)
            except (ValueError, RecursionError):
                continue
            if (isinstance(event, dict) and event.get("type") == "thread.started"
                    and isinstance(event.get("thread_id"), str)):
                return event["thread_id"]
    return None


def _read(paths):
    reject_symlink(paths.state_dir)
    try:
        entries = json.loads(read_optional_text(paths.worktree_registry_file) or "[]")
    except ValueError as exc:
        raise StateError("invalid worktree registry") from exc
    fields = {"id", "worktree_path", "repo_root", "base_commit", "status", "slot"}
    if not isinstance(entries, list) or any(
            not isinstance(e, dict) or not all(isinstance(e.get(f), str) for f in fields)
            or type(e.get("pid")) is not int for e in entries):
        raise StateError("invalid worktree registry")
    return entries


def _save(paths, entries):
    atomic_write_text(paths.worktree_registry_file, json.dumps(entries, indent=2) + "\n")


def _watch_creation(paths, before, slot, done, lock):
    # Only serialize startup. Once Git exposes the linked checkout, the next
    # worker can take its own baseline while this worker continues writing.
    delay = 0.05
    while True:
        finished = done.wait(delay)
        delay = min(1, delay * 2)
        created = _trees(before.repo).keys() - before.trees.keys()
        if created or finished:
            break
    if len(created) != 1:
        return
    path, = created
    entry = dict(id=secrets.token_hex(6), repo_root=str(before.repo),
                 worktree_path=str(path), base_commit=before.head, slot=slot,
                 thread_id=None, created_at=timestamp(), exit_code=None,
                 status="active", pid=os.getpid())
    with bounded_flock(paths.state_lock_file):
        entries = _read(paths)
        if any(e["worktree_path"] == str(path) for e in entries):
            return
        _save(paths, entries + [entry])
    before.created = path
    fcntl.flock(lock, fcntl.LOCK_UN)


@contextmanager
def track_creation(paths, cwd, slot):
    try:
        root = _root(cwd)
    except StateError:
        # A worker may itself diagnose a missing repository. Never replay it.
        yield None
        return
    lock = paths.state_dir / f"worktree-{directory_identity(root.stat())}.lock"
    with bounded_flock(lock) as fd, ThreadPoolExecutor(max_workers=1) as pool:
        before = _snapshot(root)
        done = threading.Event()
        watcher = pool.submit(_watch_creation, paths, before, slot, done, fd)
        try:
            yield before
        finally:
            done.set()
            watcher.result()


def register(paths, before, attempt):
    """Finalize only the tree claimed at startup, even if other workers finished."""
    if before is None:
        return [], False
    try:
        after = snapshot(before.repo)
    except StateError:
        return [], False
    created = after.trees.keys() - before.trees.keys()
    clean = after.head == before.head and before.trees.keys() <= after.trees.keys()
    path = before.created
    if path is None:
        return [], clean and not created and inspect(before.repo, before.head) == "clean"
    status = inspect(path, before.head) if path in created else "unknown"
    thread_id = _thread_id(attempt.stdout)
    with bounded_flock(paths.state_lock_file):
        entries = _read(paths)
        for entry in entries:
            if entry["worktree_path"] == str(path) and entry["pid"] == os.getpid():
                entry.update(thread_id=thread_id, exit_code=attempt.code, status=status)
                _save(paths, entries)
                return [entry], clean and status == "clean" and len(created) == 1
    return [], False


def _active(pid):
    if not 0 < pid <= 2**31 - 1:
        return False
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        pass
    return True


def _status(entry):
    if _active(entry["pid"]):
        return "active"
    return inspect(entry["worktree_path"], entry["base_commit"])


def _cleanup(paths, entry, apply, force):
    path = Path(entry["worktree_path"])
    repo = Path(entry["repo_root"])
    current = snapshot(repo)
    # Even --force must never delete the primary checkout or arbitrary paths.
    if (path.is_symlink() or path == current.repo or path not in current.trees
            or path == next(iter(current.trees)) or not path.is_dir()):
        raise StateError(f"not a registered linked Git worktree: {path}")
    status = "locked" if "locked" in current.trees[path] else _status(entry)
    if status != "clean" and not force:
        print(f"refusing to remove {status} worktree: {path} (use --force)")
        return False
    if not apply:
        print(f"would remove {path} ({status})")
        return True
    flags = ["--force", "--force"] if force else []
    _git(repo, "worktree", "remove", *flags, "--", str(path))
    with bounded_flock(paths.state_lock_file):
        _save(paths, [e for e in _read(paths) if e["id"] != entry["id"]])
    print(f"removed {path}")
    return True


def command(paths, args):
    with bounded_flock(paths.state_lock_file):
        entries = _read(paths)
    if args.action == "list":
        if args.json:
            print(json.dumps(entries))
        else:
            for e in entries:
                print(e["id"], e["status"], e["slot"], e["worktree_path"])
    elif args.action == "status":
        for e in entries:
            if args.target == e["id"] or Path(args.target).resolve() == Path(e["worktree_path"]):
                print(json.dumps(dict(e, status=_status(e)), indent=2))
                break
        else:
            raise UsageError(f"unknown worktree: {args.target}")
    else:
        repo = Path(args.repo).resolve() if args.repo else None
        ok = True
        for e in entries:
            if repo is None or Path(e["repo_root"]) == repo:
                ok &= _cleanup(paths, e, args.apply, args.force)
        return int(not ok)
    return 0
