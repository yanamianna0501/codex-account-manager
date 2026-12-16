"""Filesystem boundaries shared by the router, configuration editor and CLI."""
from __future__ import annotations

import fcntl
import hashlib
import os
import posix
import re
import secrets
import shutil
import stat
from contextlib import ExitStack, contextmanager, suppress
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path


class Forbidden(PermissionError):
    pass


def valid_slot_name(name):
    return (isinstance(name, str) and name not in ("auto", "default")
            and bool(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", name)))


def validate_slot(name):
    if not valid_slot_name(name):
        raise ValueError("槽位名称无效，不能使用 auto 或 default")
    return name


def directory_identity(path):
    try:
        info = path.stat()
    except FileNotFoundError:
        return None
    if stat.S_ISDIR(info.st_mode):
        return info.st_dev, info.st_ino


def directory_identity_key(path):
    pair = directory_identity(path)
    if pair:
        return hashlib.sha256(f"{pair[0]}:{pair[1]}".encode()).hexdigest()[:16]


def is_protected_primary_slot(slot, codex_home, primary=None):
    primary = primary or codex_home.parent / ".codex"
    if slot == "acc1" or codex_home == primary:
        return True
    key = directory_identity(primary)
    return (key is not None and key == directory_identity(codex_home)) or (
        primary.resolve() == codex_home.resolve())


def guard_primary_directory(slot, path, primary=None):
    """Deny initialization, renaming, removal and use as a switch source."""
    if path.is_symlink():
        raise Forbidden("拒绝操作符号链接槽位，请使用原目录（主目录为 acc1）")
    if is_protected_primary_slot(slot, path, primary):
        raise Forbidden("主账号 acc1 及其目录别名受保护，禁止重新初始化、重命名或删除")


def guard_auth_home(path, slot=None, primary=None):
    """Only the canonical acc1 may change the primary login via Codex."""
    primary = primary or path.parent / ".codex"
    if path.is_symlink() or (is_protected_primary_slot(slot, path, primary)
                             and (path != primary or slot not in (None, "acc1"))):
        raise Forbidden("请使用真实槽位目录，主账号请使用 acc1")


def check_name(path):
    if path.name.casefold() == "auth.json":
        raise Forbidden("拒绝访问凭据文件")


def real_directory(path, primary):
    """Check the directory itself, never a link to it. Return its exact identity."""
    check_name(path)
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
        raise Forbidden("拒绝操作符号链接或不安全的目录")
    identity = info.st_dev, info.st_ino
    if identity == directory_identity(primary) or primary.resolve().is_relative_to(path.resolve()):
        raise Forbidden("主账号 acc1 及其目录别名受保护，禁止重命名或删除")
    return identity


def check_removal(path, primary):
    """Preflight the entire tree before removing anything, including backups."""
    identity = real_directory(path, primary)
    protected = directory_identity(primary)
    if not shutil.rmtree.avoids_symlink_attacks:
        raise Forbidden("当前系统不支持安全删除目录")

    readonly = set()

    def scan(name, parent=None, *, repair=False):
        fd = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
        try:
            info = os.fstat(fd)
            key = info.st_dev, info.st_ino
            if info.st_dev != identity[0] or key == protected:
                raise Forbidden("拒绝删除挂载目录或主账号目录")
            if parent is None and key != identity:
                raise Forbidden("目录已变化，请刷新后重试")
            if not info.st_mode & stat.S_IWUSR and info.st_uid == os.getuid():
                if repair and key in readonly:
                    os.fchmod(fd, stat.S_IMODE(info.st_mode) | stat.S_IWUSR)
                else:
                    readonly.add(key)
            with os.scandir(fd) as entries:
                for entry in entries:
                    if entry.name.casefold() == "auth.json":
                        raise Forbidden("目录中有受保护的凭据文件，无法删除。请先通过 Codex 登出并确认凭据已移除")
                    if entry.is_dir(follow_symlinks=False):
                        scan(entry.name, fd, repair=repair)
        finally:
            os.close(fd)

    scan(path)
    if readonly:
        scan(path, repair=True)
    return identity


def remove_tree(path, primary, identity):
    if real_directory(path, primary) != identity:
        raise Forbidden("目录已变化，请刷新后重试")
    # On POSIX unlink needs write access to the parent, even for read-only files.
    # Never chmod a leaf (it may be a link to a file outside this tree).
    shutil.rmtree(path)


@contextmanager
def _private_fd(path, *, parent=None, identity=None, create=False):
    """Pin the directory for all subsequent relative opens and replacements."""
    if create:
        with suppress(FileExistsError):
            os.mkdir(path, mode=0o700, dir_fd=parent)
    try:
        fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
    except FileNotFoundError:
        raise
    except OSError:
        raise Forbidden("拒绝符号链接或不安全的私有目录") from None
    try:
        info = os.fstat(fd)
        if info.st_uid != os.getuid() or (identity and (info.st_dev, info.st_ino) != identity):
            raise Forbidden("目录已变化或所有者不匹配")
        if stat.S_IMODE(info.st_mode) != 0o700:
            os.fchmod(fd, 0o700)
        yield fd
    finally:
        os.close(fd)


def private_dir(path):
    check_name(path)
    if path.is_symlink():
        raise Forbidden(f"拒绝符号链接目录 {path.name}")
    path.mkdir(mode=0o700, exist_ok=True, parents=True)
    with _private_fd(path):
        pass
    return path


def _check_regular(path, info):
    if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_uid != os.getuid():
        raise Forbidden(f"拒绝不安全的文件 {path.name}")


def regular(path):
    check_name(path)
    try:
        info = path.lstat()
    except FileNotFoundError:
        return False
    _check_regular(path, info)
    return True


def read_text(path, default="", *, tail=None):
    if not regular(path):
        return default
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        return default
    with os.fdopen(fd, "rb") as stream:
        _check_regular(path, os.fstat(fd))
        if tail:
            stream.seek(max(0, os.fstat(fd).st_size - tail))
        return stream.read().decode("utf-8", errors="replace" if tail else "strict")


@contextmanager
def file_lock(path):
    regular(path)
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        _check_regular(path, os.fstat(fd))
        os.fchmod(fd, 0o600)
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        os.close(fd)


def atomic_write(path, text):
    check_name(path)
    with _private_fd(path.parent) as folder:
        with suppress(FileNotFoundError):
            _check_regular(path, os.stat(path.name, dir_fd=folder, follow_symlinks=False))
        tmp = f".{path.name}." + secrets.token_hex(16)
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=folder)
        try:
            with os.fdopen(fd, "w", encoding="utf-8", newline="") as out:
                os.fchmod(fd, 0o600)
                out.write(text)
                out.flush()
                os.fsync(fd)
            os.replace(tmp, path.name, src_dir_fd=folder, dst_dir_fd=folder)
        except BaseException:
            with suppress(FileNotFoundError):
                os.unlink(tmp, dir_fd=folder)
            raise


_AUTH = "auth.json"
_BACKUP = re.compile(r"[0-9]{8}T[0-9]{6}\.[0-9]{6}Z_acc1\.auth\.bak")


def _credential_info(folder, name=_AUTH):
    try:
        info = os.stat(name, dir_fd=folder, follow_symlinks=False)
    except FileNotFoundError:
        return None
    _check_regular(Path(name), info)
    return info


@contextmanager
def _credential(folder, name=_AUTH):
    info = _credential_info(folder, name)
    if info is None:
        yield None
        return
    try:
        fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=folder)
    except OSError:
        raise Forbidden("无法安全打开凭据文件") from None
    try:
        current = os.fstat(fd)
        _check_regular(Path(name), current)
        if not os.path.samestat(info, current):
            raise Forbidden("凭据文件已变化，请重试")
        if stat.S_IMODE(current.st_mode) != 0o600:
            os.fchmod(fd, 0o600)
        yield fd
    finally:
        os.close(fd)


def check_cli_home(home):
    """Refuse unsafe credential entries before starting the CLI. Read no bytes."""
    with _private_fd(home) as folder, _credential(folder):
        pass


@contextmanager
def _stage(folder, source):
    name = ".auth-" + secrets.token_hex(16)
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW
    fd = os.open(name, flags, 0o600, dir_fd=folder)
    try:
        try:
            os.fchmod(fd, 0o600)
            # Transfer only between pinned descriptors. Never materialize
            # credential data in Python or fall back to a userspace read.
            size = os.fstat(source).st_size
            if hasattr(posix, "_fcopyfile"):  # macOS
                os.lseek(source, 0, os.SEEK_SET)
                posix._fcopyfile(source, fd, posix._COPYFILE_DATA)
            else:
                offset = 0
                while offset < size:
                    copied = os.sendfile(fd, source, offset, min(size - offset, 1 << 30))
                    if not copied:
                        break
                    offset += copied
            if os.fstat(fd).st_size != size:
                raise OSError("凭据文件已变化，请重试")
            os.fsync(fd)
        finally:
            os.close(fd)
        yield name
    finally:
        with suppress(FileNotFoundError):
            os.unlink(name, dir_fd=folder)


def _backup_auth(manager, source):
    with _private_fd(manager, create=True) as root, \
            _private_fd("auth-backups", parent=root, create=True) as folder:
        names = sorted(n for n in os.listdir(folder) if _BACKUP.fullmatch(n))
        for name in names:
            with _credential(folder, name):
                pass
        stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ_acc1.auth.bak")
        with _stage(folder, source) as tmp:
            # Publish without clobbering a colliding timestamp or link.
            os.link(tmp, stamp, src_dir_fd=folder, dst_dir_fd=folder, follow_symlinks=False)
        for name in names[:-9]:
            os.unlink(name, dir_fd=folder)
        return stamp


def _unchanged(home, folder, fd):
    if not os.path.samestat(home.lstat(), os.fstat(folder)):
        return False
    current = _credential_info(folder)
    if fd is None:
        return current is None
    return current is not None and os.path.samestat(current, os.fstat(fd))


def switch_credentials(primary, source, primary_id, source_id, manager, mode, *, record):
    """Use OS file transfers and atomic replacements with a staged undo."""
    with ExitStack() as stack:
        dst = stack.enter_context(_private_fd(primary, identity=primary_id))
        src = stack.enter_context(_private_fd(source, identity=source_id))
        incoming = stack.enter_context(_credential(src))
        if incoming is None:
            raise ValueError("该槽位尚未保存本地登录凭据（auth.json），请先登录")
        original = stack.enter_context(_credential(dst))
        record("started")
        if original is not None:
            record("started", backup=_backup_auth(manager, original))
        new = stack.enter_context(_stage(dst, incoming))
        if original is not None:
            if mode == "swap":
                old = stack.enter_context(_stage(src, original))
            undo = stack.enter_context(_stage(dst, original))
        if not _unchanged(primary, dst, original) or not _unchanged(source, src, incoming):
            raise Forbidden("槽位或凭据文件已变化，请重试")
        os.replace(new, _AUTH, src_dir_fd=dst, dst_dir_fd=dst)
        try:
            record("primary_replaced")
            if mode == "copy":
                return
            # Codex itself does not take the dispatch lock. Don't remove a
            # newly written login if the source changed during the first rename.
            if not _unchanged(source, src, incoming):
                raise Forbidden("来源槽位或凭据文件已变化，请重试")
            if original is not None:
                os.replace(old, _AUTH, src_dir_fd=src, dst_dir_fd=src)
            else:
                os.unlink(_AUTH, dir_fd=src)
        except BaseException:
            if original is not None:
                os.replace(undo, _AUTH, src_dir_fd=dst, dst_dir_fd=dst)
            else:
                os.unlink(_AUTH, dir_fd=dst)
            record("rolled_back")
            raise


@dataclass(frozen=True)
class AppPaths:
    home: Path
    config_dir: Path
    cache_dir: Path
    codex_bin: str = "codex"
    priority: str = ""
    disabled: str = ""

    @classmethod
    def from_env(cls, env=None):
        env = os.environ if env is None else env
        home = Path(env["HOME"]).absolute()
        config = Path(env.get("XDG_CONFIG_HOME") or home / ".config").absolute()
        cache = Path(env.get("XDG_CACHE_HOME") or home / ".cache").absolute()
        return cls(home, config / "cli-worker-dispatch", cache / "cli-worker-dispatch",
                   env.get("CODEX_BIN") or "codex", env.get("CODEX_PRIORITY", ""),
                   env.get("CODEX_DISABLED", ""))

    @property
    def manager(self):
        return self.cache_dir.parent / "codex-account-manager"

    @property
    def slot_meta(self):
        return self.manager / "slot_meta.json"

    @property
    def switch_journal(self):
        return self.manager / "switch_journal.json"

    def slot_home(self, slot):
        validate_slot(slot)
        return self.home / (".codex" if slot == "acc1" else f".codex-{slot}")

    def require_home(self, slot):
        path = self.slot_home(slot)
        info = path.lstat()
        if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
            raise Forbidden("请使用真实且属于当前用户的槽位目录，主账号请使用 acc1")
        return path

    def mutable_slot(self, slot):
        guard_primary_directory(slot, self.slot_home(slot), self.slot_home("acc1"))
        path = self.require_home(slot)
        if path != self.home / f".codex-{slot}" or path.name not in os.listdir(self.home):
            raise Forbidden("槽位目录路径或大小写不匹配")
        if any(p.resolve().is_relative_to(path.resolve())
               for p in (self.config_dir, self.cache_dir, self.manager)):
            raise Forbidden("槽位目录包含管理器或调度数据，无法操作")
        return path
