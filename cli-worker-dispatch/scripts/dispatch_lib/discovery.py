"""Discover each physical Codex home once, retaining all its account names."""

from dataclasses import dataclass, field
import os
from pathlib import Path
import re
import stat
import unicodedata

try:
    import tomllib
except ImportError:  # Python 3.9 and 3.10
    tomllib = None

from . import DEFAULT_PRIORITY, StateError, UsageError
from .paths import (atomic_write_text, directory_identity, ensure_private_dir,
                    read_optional_json_dict, read_optional_text, reject_symlink)

_RESERVED = frozenset("auto enable disable list status cleanup help all default validate show explain".split())
_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}")
_KEYS = ("model", "model_reasoning_effort", "service_tier", "model_provider")


def valid_slot_name(name):
    return isinstance(name, str) and bool(_NAME.fullmatch(name)) and name.lower() not in _RESERVED


def validate_slot_name(name, source="slot"):
    if not valid_slot_name(name):
        raise UsageError(f"invalid slot name {name!r} in {source}")
    return name


def validate_account_ref(ref):
    """A reference is only a lookup key. Never use it to construct a path."""
    if (not ref.strip() or len(ref) > 64 or ref.strip().lower() in _RESERVED
            or any(unicodedata.category(c) in ("Cc", "Cs", "Zl", "Zp") for c in ref)):
        raise UsageError(f"invalid slot name or account reference: {ref!r}")
    return ref


def slot_home(home, name):
    validate_slot_name(name)
    return Path(home) / (".codex" if name == "acc1" else ".codex-" + name)


@dataclass(frozen=True)
class Slot:
    name: str
    home: Path
    identity: str
    aliases: tuple = ()
    disabled: bool = False
    metadata: dict = field(default_factory=dict, compare=False)

    def __post_init__(self):
        for name in self.names:
            validate_slot_name(name)
        if not re.fullmatch(r"id_[0-9a-f]{20}", self.identity):
            raise StateError("invalid directory identity")

    @property
    def names(self):
        return (self.name,) + self.aliases


def read_metadata(home):
    """Only expose simple top-level identifiers, never raw config or parser errors."""
    try:
        text = read_optional_text(Path(home) / "config.toml") or ""
        if tomllib:
            data = tomllib.loads(text)
        else:
            # A deliberately small subset. Stop at tables or complex values
            # so that strings inside multi-line values cannot become keys.
            data = {}
            for line in text.splitlines():
                line = line.strip()
                if not line or line.startswith("#"):
                    continue
                match = re.fullmatch(r"""([\w-]+)\s*=\s*(['"])([^'"]*)\2\s*(?:#.*)?""", line)
                if match:
                    data[match[1]] = match[3]
                elif not re.fullmatch(r"[\w-]+\s*=\s*(?:true|false|[0-9]+)\s*(?:#.*)?", line):
                    break
        return {key: data[key] for key in _KEYS if isinstance(data.get(key), str)
                and re.fullmatch(r"[A-Za-z0-9_./:+-]{1,128}", data[key])}
    except (ValueError, StateError, RecursionError):
        return {}


def _entries(path):
    if path.parent.is_symlink() or path.is_symlink():
        return []
    entries = []
    for line in (read_optional_text(path) or "").splitlines(keepends=True):
        name = line.partition("#")[0].strip(" \t\r\n")
        if name:
            validate_slot_name(name, path)
        entries.append((name, line))
    return entries


def _env_names(paths, key):
    return [validate_slot_name(s, key)
            for s in re.split(r"[,\s]+", paths.env.get(key, ""), flags=re.ASCII) if s]


def _disabled_order(paths):
    names = [name for name, _ in _entries(paths.disabled_file) if name]
    return list(dict.fromkeys(names + _env_names(paths, "CODEX_DISABLED")))


def load_disabled(paths):
    return set(_disabled_order(paths))


def _lookup_identity(paths, name, known):
    if name in known:
        return known[name]
    # A spelling absent from scandir can still resolve on case-insensitive
    # volumes. Also handle aliases created since the caller's snapshot.
    try:
        info = os.stat(slot_home(paths.home, name))
    except FileNotFoundError:
        return None
    return directory_identity(info) if stat.S_ISDIR(info.st_mode) else None


def disabled_identities(paths, slots):
    known = {n: slot.identity for slot in slots for n in slot.names}
    return {_lookup_identity(paths, name, known) for name in load_disabled(paths)} - {None}


def _preferred(paths):
    path = paths.preferred_slot_file
    if path.parent.is_symlink() or path.is_symlink():
        return ""
    return (read_optional_text(path) or "").strip()


def _inventory(paths):
    groups = {}
    with os.scandir(paths.home) as entries:
        for entry in entries:
            if entry.name == ".codex":
                name = "acc1"
            elif entry.name.startswith(".codex-"):
                name = entry.name[7:]
                if name == "acc1" or not valid_slot_name(name):
                    continue
            else:
                continue
            try:
                info = os.stat(entry.path)
            except FileNotFoundError:
                continue
            if stat.S_ISDIR(info.st_mode):
                groups.setdefault(directory_identity(info), set()).add(name)
    return groups


def discover_slots(paths, *, include_disabled=False, metadata=True):
    groups = _inventory(paths)
    identities = {n: key for key, names in groups.items() for n in names}
    disabled = _disabled_order(paths)
    # Doctor displays parked slots in file order followed by environment order.
    blocked = {}
    for index, name in enumerate(disabled):
        blocked.setdefault(_lookup_identity(paths, name, identities), index)
    priority = _env_names(paths, "CODEX_PRIORITY") if paths.env.get("CODEX_PRIORITY") else [
        name for name, _ in _entries(paths.priority_file) if name]
    slots = []
    for name in [_preferred(paths), *priority, *DEFAULT_PRIORITY, *sorted(identities)]:
        identity = identities.get(name)
        names = groups.pop(identity, None)
        if not names:
            continue
        if identity in blocked and not include_disabled:
            continue
        home = slot_home(paths.home, name)
        slots.append(Slot(name, home, identity, tuple(sorted(names - {name})), identity in blocked,
                          read_metadata(home) if metadata else {}))
    if include_disabled:
        slots.sort(key=lambda slot: blocked.get(slot.identity, -1))
    return slots


def resolve_account_ref(paths, ref, *, include_disabled=False, slots=None, allow_missing=False):
    """Prefer exact slot spellings, then match indexed names against the same inventory."""
    validate_account_ref(ref)
    if slots is None:
        slots = discover_slots(paths, include_disabled=include_disabled, metadata=False)
    else:
        slots = [s for s in slots if include_disabled or not s.disabled]
    for slot in slots:
        if ref in slot.names:
            return slot

    index = read_optional_json_dict(paths.manager_slot_names_file) or {}
    version, entries = index.get("schemaVersion"), index.get("slots")
    matches = {}
    if type(version) is int and version == 1 and isinstance(entries, dict):
        for slot in slots:
            for name in slot.names:
                entry = entries.get(name)
                display = entry.get("accountName") if isinstance(entry, dict) else None
                if isinstance(display, str) and display.strip() == ref.strip():
                    matches[slot.identity] = slot
                    break
    if len(matches) > 1:
        candidates = ", ".join(sorted(s.name for s in matches.values()))
        raise UsageError(f"ambiguous account name {ref!r}; matching slots: {candidates}")
    if matches:
        return next(iter(matches.values()))
    if not valid_slot_name(ref):
        raise UsageError(f"invalid slot name and no matching account display name: {ref!r}")
    if allow_missing:
        return None
    raise UsageError(f"slot directory does not exist: {slot_home(paths.home, ref)}")


def set_slot_disabled(paths, name, disabled=True, *, timeout=5.0):
    """Change file policy, returning the effective flag including environment rules."""
    from .state import bounded_flock, account_changed

    validate_slot_name(name)
    ensure_private_dir(paths.config_dir)
    with bounded_flock(paths.disabled_lock_file, timeout):
        reject_symlink(paths.disabled_file)
        groups = _inventory(paths)
        known = {n: key for key, group in groups.items() for n in group}
        identity = _lookup_identity(paths, name, known)
        names = groups.get(identity, set()) | {name}
        entries = _entries(paths.disabled_file)
        env_names = set(_env_names(paths, "CODEX_DISABLED"))
        if identity:
            for other in env_names | {n for n, _ in entries if n}:
                if _lookup_identity(paths, other, known) == identity:
                    names.add(other)
        real = Path(os.path.realpath(slot_home(paths.home, name)))
        canonical = next((n for n in names if slot_home(paths.home, n).name == real.name), name)
        lines = [line for n, line in entries if n not in names]
        env_disabled = not names.isdisjoint(env_names)
        if disabled:
            if lines and not lines[-1].endswith("\n"):
                lines.append("\n")
            lines.append(canonical + "\n")
        with bounded_flock(paths.state_lock_file, timeout):
            atomic_write_text(paths.disabled_file, "".join(lines))
            account_changed(paths, identity, names, disabled)
        return disabled or env_disabled
