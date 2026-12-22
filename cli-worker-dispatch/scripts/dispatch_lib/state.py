"""Identity-keyed dispatcher state. Mutations use a short-lived global flock.

The only nested lock order is disabled.lock -> state.flock. Neither login
probes nor worker diagnostic parsing run with the state lock held.
"""

from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
from dataclasses import asdict, dataclass
import fcntl
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import time
from typing import Optional

from . import (AllCoolingError, DEFAULT_COOLDOWN_SEC, DEFAULT_LOGIN_CACHE_TTL_SEC,
               HARD_AUTH_COOLDOWN_SEC, LockContendedError, PoolExhaustedError,
               StateError, UsageError)
from .codex_cli import probe_login_status
from .discovery import Slot, disabled_identities, discover_slots, valid_slot_name
from .paths import (atomic_write_text, ensure_private_dir, read_optional_text,
                    reject_symlink)


@contextmanager
def bounded_flock(path, timeout=5.0):
    path = Path(path)
    ensure_private_dir(path.parent)
    reject_symlink(path)
    try:
        fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_CLOEXEC | os.O_NOFOLLOW
                     | os.O_NONBLOCK, 0o600)
    except OSError as exc:
        raise StateError(f"cannot open lock: {path}") from exc
    try:
        info = os.fstat(fd)
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid()
                or info.st_nlink != 1):
            raise StateError(f"unsafe lock: {path}")
        if info.st_mode & 0o077:
            os.fchmod(fd, 0o600)
        deadline = time.monotonic() + timeout
        while True:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise LockContendedError(f"busy lock: {path}")
                time.sleep(min(0.02, remaining))
        if not os.path.samestat(info, os.lstat(path)):
            raise StateError(f"replaced lock: {path}")
        yield fd
    finally:
        os.close(fd)


def reset_generation(paths):
    reject_symlink(paths.state_dir)
    raw = read_optional_text(paths.reset_gen_file)
    if raw is None:
        return 0
    if not re.fullmatch(r"[0-9]{1,30}\n?", raw):
        raise StateError("invalid reset generation")
    return int(raw)


def _bump_generation(paths):
    generation = reset_generation(paths) + 1
    atomic_write_text(paths.reset_gen_file, f"{generation}\n")
    return generation


def _unlink(path):
    if reject_symlink(path):
        path.unlink(missing_ok=True)


def _cooldown_files(paths, identity, names):
    reject_symlink(paths.cooldown_dir)
    if identity:
        yield paths.cooldown_dir / (identity + ".json")
    for name in names:
        yield paths.cooldown_dir / name


def _clear(paths, identity, names):
    for path in _cooldown_files(paths, identity, names):
        _unlink(path)


def account_changed(paths, identity, names, disabled):
    """Called under both the config and state mutexes by set_slot_disabled."""
    if disabled:
        if (read_optional_text(paths.preferred_slot_file) or "").strip() in names:
            _unlink(paths.preferred_slot_file)
    else:
        _bump_generation(paths)
        _clear(paths, identity, names)
        _invalidate(paths, [identity])


def prioritize_slot(paths, slot):
    with bounded_flock(paths.state_lock_file):
        if slot.identity in disabled_identities(paths, [slot]):
            raise UsageError("slot is disabled")
        reject_symlink(paths.preferred_slot_file)
        generation = _bump_generation(paths)
        _clear(paths, slot.identity, slot.names)
        atomic_write_text(paths.preferred_slot_file, slot.name + "\n")
        return generation


def account_auto(paths):
    with bounded_flock(paths.state_lock_file):
        reject_symlink(paths.cooldown_dir)
        generation = _bump_generation(paths)
        if paths.cooldown_dir.exists():
            for path in paths.cooldown_dir.iterdir():
                if not path.is_symlink() and path.is_file():
                    path.unlink(missing_ok=True)
        _unlink(paths.preferred_slot_file)
        return generation


@dataclass(frozen=True)
class Cooldown:
    identity: str
    slot: str
    until: int
    recorded_at: int
    recorded_ns: int
    generation: int
    category: str
    reason: str
    scope: str
    retry_source: str
    schema_version: int = 2


def _read_record(path, slot, legacy):
    if path.is_symlink():
        return None
    raw = read_optional_text(path)
    if not raw:
        return None
    try:
        if legacy:
            lines = raw.splitlines()
            until = int(lines[0])
            recorded = int(lines[1]) if len(lines) > 1 else 0
            # A v1 timestamp could be anywhere in this second.
            return Cooldown(slot.identity, path.name, until, recorded,
                            recorded * 10**9 + 999999999, 0, "soft_quota",
                            "legacy", "account", "legacy", 1)
        data = json.loads(raw)
        if not isinstance(data, dict) or data.get("schema_version") != 2:
            return None
        item = Cooldown(**data)
        if (item.identity == slot.identity and item.schema_version == 2
                and item.category in ("soft_quota", "hard_auth")
                and all(type(n) is int for n in (item.until, item.recorded_at,
                                                item.recorded_ns, item.generation))
                and all(isinstance(s, str) for s in (item.reason, item.slot,
                                                     item.scope, item.retry_source))):
            return item
    except (TypeError, ValueError, IndexError):
        pass
    return None


def read_cooldown(paths, slot, now=None):
    reject_symlink(paths.state_dir)
    now = time.time() if now is None else now
    records = (_read_record(p, slot, i != 0) for i, p in enumerate(
        _cooldown_files(paths, slot.identity, slot.names)))
    return max((r for r in records if r and r.until > now),
               key=lambda r: (r.until, r.recorded_ns), default=None)


def record_cooldown(paths, slot, diagnostic, generation, *, recorded_ns=None):
    """Pass the generation captured at selection and an already parsed result."""
    if diagnostic.category not in ("hard_auth", "soft_quota"):
        return None
    with bounded_flock(paths.state_lock_file):
        if reset_generation(paths) != generation:
            return None
        ensure_private_dir(paths.cooldown_dir)
        ns = time.time_ns() if recorded_ns is None else recorded_ns
        now = ns // 10**9
        hard = diagnostic.category == "hard_auth"
        if hard or diagnostic.reason in ("not_logged_in", "refresh_failed", "token_expired"):
            _invalidate(paths, [slot.identity])
        default = HARD_AUTH_COOLDOWN_SEC if hard else DEFAULT_COOLDOWN_SEC
        until = diagnostic.explicit_retry_until or now + default
        old = read_cooldown(paths, slot, now)
        source = "hard_auth" if hard and not diagnostic.explicit_retry_until else diagnostic.retry_source
        category, reason, scope = diagnostic.category, diagnostic.reason, diagnostic.scope
        if old:
            ns = max(ns, old.recorded_ns)
            if old.until > until:
                until, source = old.until, old.retry_source
                category, reason, scope = old.category, old.reason, old.scope
        item = Cooldown(slot.identity, slot.name, until, ns // 10**9, ns, generation,
                        category, reason, scope, source)
        target = paths.cooldown_dir / (slot.identity + ".json")
        atomic_write_text(target, json.dumps(asdict(item)) + "\n")
        _clear(paths, None, slot.names)
        return item


def clear_cooldown_if_older(paths, slot, attempt_started_ns, generation):
    with bounded_flock(paths.state_lock_file):
        if reset_generation(paths) != generation:
            return False
        files = list(_cooldown_files(paths, slot.identity, slot.names))
        for i, path in enumerate(files):
            record = _read_record(path, slot, i != 0)
            if record and record.recorded_ns >= attempt_started_ns:
                return False
        _clear(paths, slot.identity, slot.names)
        return True


@dataclass
class Lease:
    path: Path
    fd: int

    def close(self):
        if self.fd >= 0:
            fd, self.fd = self.fd, -1
            try:
                self.path.unlink(missing_ok=True)
            finally:
                os.close(fd)

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()


def _create_lease(paths, slot, mode, cwd):
    ensure_private_dir(paths.lease_dir)
    pid = os.getpid()
    path = paths.lease_dir / f"{slot.identity}.{pid}.{secrets.token_hex(10)}.lease"
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
    lease = Lease(path, fd)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with os.fdopen(fd, "w", encoding="utf-8", closefd=False) as stream:
            json.dump(dict(identity=slot.identity, slot=slot.name, pid=pid,
                           started_at=int(time.time()), mode=mode,
                           cwd=os.fspath(cwd or os.getcwd())), stream)
        return lease
    except BaseException:
        lease.close()
        raise


def acquire_lease(paths, slot, mode="ro", cwd=None):
    with bounded_flock(paths.state_lock_file):
        if slot.identity in disabled_identities(paths, [slot]):
            raise UsageError("slot is disabled")
        return _create_lease(paths, slot, mode, cwd)


def _v2_live(path):
    fd = os.open(path, os.O_RDONLY | os.O_CLOEXEC | os.O_NOFOLLOW | os.O_NONBLOCK)
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return True
        return False
    finally:
        os.close(fd)


def _legacy_live(token, signature):
    if not re.fullmatch(r"[0-9]{1,7}", token) or not 1 <= int(token) <= 4194304:
        return None
    try:
        os.kill(int(token), 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    if not signature:
        return True  # Old wrappers wrote an empty signature if ps was unavailable.
    try:
        proc = subprocess.run(["ps", "-p", token, "-o", "uid=,lstart=,comm="],
                              env=dict(os.environ, LC_ALL="C", TZ="UTC"),
                              capture_output=True, text=True, timeout=2)
    except (OSError, UnicodeError, subprocess.TimeoutExpired):
        return True
    return bool(proc.returncode or not proc.stdout.strip()
                or proc.stdout.split() == signature.split())


def _legacy_record(path):
    # Both slot@pid.nonce.lease (signature only) and slot.lease (pid TAB signature).
    stem = path.stem
    name, sep, suffix = stem.partition("@")
    if not valid_slot_name(name):
        return name, None
    token = suffix.partition(".")[0]
    raw = (read_optional_text(path) or "").rstrip("\r\n")
    if "\n" in raw or "\r" in raw:
        return name, None
    if "\t" in raw:
        pid, raw = raw.split("\t", 1)
        if sep and token != pid:
            return name, None
        token = pid
    return name, _legacy_live(token, raw)


def scan_leases(paths, slots, *, cleanup=False):
    """One directory scan. Only clean up under the same mutex as creation."""
    counts = Counter()
    reject_symlink(paths.state_dir)
    if not reject_symlink(paths.lease_dir):
        return counts
    aliases = {name: slot.identity for slot in slots for name in slot.names}
    with os.scandir(paths.lease_dir) as entries:
        for entry in entries:
            if not entry.name.endswith(".lease") or not entry.is_file(follow_symlinks=False):
                continue
            path = Path(entry.path)
            match = re.fullmatch(r"(id_[a-f0-9]{20})\.[0-9]+\.[^.]+\.lease", entry.name)
            try:
                if match:
                    key, live = match[1], _v2_live(path)
                else:
                    name, live = _legacy_record(path)
                    key = aliases.get(name, name)
                if live:
                    counts[key] += 1
                elif cleanup and live is None:
                    path.rename(path.with_name(".invalid-" + secrets.token_hex(10)))
                elif cleanup:
                    path.unlink(missing_ok=True)
            except FileNotFoundError:
                continue  # A worker released its descriptor during the scan.
    return counts


@dataclass(frozen=True)
class LoginRecord:
    logged_in: bool
    label: str
    probed_at: float
    probe_ms: int


def _login_cache(paths):
    reject_symlink(paths.state_dir)
    try:
        raw = json.loads(read_optional_text(paths.login_cache_file) or "{}")
    except ValueError:
        return {}
    records = {}
    if isinstance(raw, dict):
        for key, value in raw.items():
            try:
                item = LoginRecord(**value)
            except TypeError:
                continue
            if (item.label in ("Logged in", "Not logged in", "Probe error", "Probe timeout")
                    and item.logged_in is (item.label == "Logged in")
                    and isinstance(item.probed_at, (int, float)) and type(item.probe_ms) is int):
                records[key] = item
    return records


def _save_cache(paths, cache):
    atomic_write_text(paths.login_cache_file,
                      json.dumps({key: asdict(item) for key, item in cache.items()}))


def _invalidate(paths, keys):
    cache = _login_cache(paths)
    if any(key in cache for key in keys):
        for key in keys:
            cache.pop(key, None)
        _save_cache(paths, cache)


def invalidate_login_cache(paths, identity=None):
    with bounded_flock(paths.state_lock_file):
        if identity is None:
            _unlink(paths.login_cache_file)
        else:
            _invalidate(paths, [identity])


def _ttl(paths):
    raw = paths.env.get("CODEX_LOGIN_CACHE_TTL", "")
    if not raw:
        return DEFAULT_LOGIN_CACHE_TTL_SEC
    if not re.fullmatch(r"[0-9]{1,9}", raw):
        raise UsageError("CODEX_LOGIN_CACHE_TTL must be a non-negative integer")
    return int(raw)


def _fresh_cache(paths):
    ttl = _ttl(paths)
    now = time.time()
    return {key: item for key, item in _login_cache(paths).items()
            if 0 <= now - item.probed_at < ttl}


def _probe(slot, probe, codex_bin, timeout):
    start = time.monotonic()
    logged_in, label = probe(codex_bin, slot.home, timeout=timeout)
    return LoginRecord(logged_in, label, time.time(), round((time.monotonic() - start) * 1000))


def _merge_cache(paths, records):
    if records and _ttl(paths):
        cache = _login_cache(paths)
        for key, item in records.items():
            if key not in cache or item.probed_at >= cache[key].probed_at:
                cache[key] = item
        _save_cache(paths, cache)


def probe_logins(paths, slots, *, jobs=4, refresh=False, fast=False,
                 codex_bin="codex", timeout=10.0, probe=probe_login_status):
    """Doctor's bounded batch probe. Fast mode returns None on cache misses."""
    if not 1 <= jobs <= 64 or (fast and refresh):
        raise UsageError("expected 1..64 jobs and at most one of fast or refresh")
    targets = {s.identity: s for s in slots if not s.disabled}
    if refresh:
        with bounded_flock(paths.state_lock_file):
            _invalidate(paths, targets)
    generation = reset_generation(paths)
    cache = _fresh_cache(paths)
    missing = [key for key in targets if key not in cache]
    if missing and not fast:
        with ThreadPoolExecutor(max_workers=jobs) as pool:
            results = pool.map(lambda k: _probe(targets[k], probe, codex_bin, timeout), missing)
            updates = dict(zip(missing, results))
        with bounded_flock(paths.state_lock_file):
            if generation == reset_generation(paths):
                _merge_cache(paths, updates)
        cache.update(updates)
    return {key: cache.get(key) for key in targets}


@dataclass(frozen=True)
class RoutingPlan:
    slot: Slot
    generation: int
    attempt_started_ns: int
    active_leases: int
    cooldown: Optional[Cooldown]
    lease: Optional[Lease] = None
    candidates: tuple = ()


def _explain(slots, ranked, counts, logins, selected):
    """Describe the same ranking and lazy login snapshot used for selection."""
    rows = []
    for _, slot, cooldown in ranked:
        login = logins.get(slot.identity)
        reason = ("selected" if slot == selected else
                  login.label if login and not login.logged_in else
                  "cooling" if cooldown else "lower rank")
        rows.append(dict(slot=slot.name, reason=reason, active_leases=counts[slot.identity],
                         cooldown=asdict(cooldown) if cooldown else None,
                         logged_in=login.logged_in if login else None))
    for slot in slots:
        if slot.disabled:
            rows.append(dict(slot=slot.name, reason="disabled", active_leases=counts[slot.identity],
                             cooldown=None, logged_in=None))
    return tuple(rows)


def _rank(paths, slots, counts, no_spread, excluded, model):
    blocked = disabled_identities(paths, slots)
    now = time.time()
    ranked = []
    for index, slot in enumerate(slots):
        if (slot.disabled or slot.identity in excluded or slot.identity in blocked
                or not excluded.isdisjoint(slot.names)):
            continue
        cooldown = read_cooldown(paths, slot, now)
        if (cooldown and model and cooldown.scope.startswith("model:")
                and cooldown.scope != "model:" + model):
            cooldown = None
        rank = (cooldown.until if cooldown else 0, 0 if no_spread else counts[slot.identity], index)
        ranked.append((rank, slot, cooldown))
    return sorted(ranked)


def _lease_stamp(paths):
    info = reject_symlink(paths.lease_dir)
    return (info.st_dev, info.st_ino, info.st_mtime_ns) if info else None


def _select(paths, acquire, slots=None, *, no_spread=False, fail_fast_cooling=False,
            excluded=(), mode="ro", cwd=None, model=None, codex_bin="codex",
            timeout=10.0, probe=probe_login_status, explain=False):
    auto = slots is None
    if not auto:
        slots = tuple(slots)
    excluded = set(excluded)
    local = {}
    counts = stamp = generation = pending = None
    while True:
        with bounded_flock(paths.state_lock_file) if acquire else nullcontext():
            current = reset_generation(paths)
            if current != generation:
                if auto:
                    slots = discover_slots(paths, metadata=False, include_disabled=explain)
                local.clear()
                pending = None
                generation = current
            if counts is None or (acquire and stamp != _lease_stamp(paths)):
                counts = scan_leases(paths, slots, cleanup=acquire)
                stamp = _lease_stamp(paths)
            if acquire or not local:
                ranked = _rank(paths, slots, counts, no_spread, excluded, model)
                cache = _fresh_cache(paths)
            if acquire and pending:
                _merge_cache(paths, {pending: local[pending]})
                pending = None
            for _, slot, cooldown in ranked:
                info = local.get(slot.identity) or cache.get(slot.identity)
                if info is None:
                    break
                if not info.logged_in:
                    continue
                if cooldown and fail_fast_cooling:
                    raise AllCoolingError(cooldown.until)
                started_ns = time.time_ns()
                candidates = _explain(slots, ranked, counts, {**cache, **local}, slot) if explain else ()
                lease = _create_lease(paths, slot, mode, cwd) if acquire else None
                return RoutingPlan(slot, generation, started_ns, counts[slot.identity],
                                   cooldown, lease, candidates)
            else:
                raise PoolExhaustedError("no eligible logged-in slots")
        # Relock and rank again after I/O, including any newly acquired leases.
        pending = slot.identity
        local[pending] = _probe(slot, probe, codex_bin, timeout)


def select_and_acquire_lease(paths, slots=None, **options):
    return _select(paths, True, slots, **options)


def select_routing_plan(paths, slots=None, **options):
    """Take a read-only snapshot. No creation, pruning or login cache updates."""
    return _select(paths, False, slots, **options)
