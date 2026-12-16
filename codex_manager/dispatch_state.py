"""Dispatch state. All file transactions use the dispatcher's own advisory lock."""
import json
import math
import os
import re
import subprocess
import time
from contextlib import contextmanager

from .config_toml import Conflict
from .paths import (atomic_write, check_name, directory_identity, directory_identity_key,
                    file_lock, guard_primary_directory, private_dir, read_text, regular,
                    valid_slot_name, validate_slot)


def _compact(line):
    return re.sub(r"\s+", "", line, flags=re.ASCII)


def _entries(path):
    if path.is_symlink():
        return []
    result = []
    for line in re.findall(r"[^\n]*\n|[^\n]+$", read_text(path)):
        name = _compact(line.partition("#")[0])
        result.append((validate_slot(name) if name else "", line))
    return result


def _tokens(value, pattern=r"[,\s]+"):
    return [validate_slot(s) for s in re.split(pattern, value, flags=re.ASCII) if s]


def pid_signature(pid):
    try:
        out = subprocess.check_output(["ps", "-p", str(pid), "-o", "uid=,lstart=,comm="],
                                      text=True, stderr=subprocess.DEVNULL, timeout=2)
        return " ".join(out.split())
    except (OSError, subprocess.SubprocessError):
        return ""


def _leases(folder, slot, *, strict=False):
    leases = []
    for path in folder.glob(f"{slot}@*.lease"):
        pid_str = path.name.split("@", 1)[1].split(".", 1)[0]
        if path.is_symlink() or not path.is_file() or not re.fullmatch("[0-9]{1,10}", pid_str):
            continue
        pid = int(pid_str)
        if not pid:
            continue
        try:
            os.kill(pid, 0)
        except PermissionError:
            pass
        except (OSError, OverflowError):
            continue
        recorded = read_text(path).strip()
        current = pid_signature(pid)
        if recorded and recorded != current and (current or not strict):
            continue
        fields = current.split(" ", 6)
        leases.append(dict(pid=pid, file=path.name,
                           uid=int(fields[0]) if fields[0].isdigit() else None,
                           startedAt=" ".join(fields[1:6]) or None,
                           command=fields[6] if len(fields) > 6 else None))
    return leases


def _remove(path):
    if path.name.casefold() != "auth.json" and not path.is_symlink() and path.is_file():
        path.unlink(missing_ok=True)


def _routing_key(data):
    return (data["priority"], data["preferred"],
            [(s["slot"], s["identity"], s["disabled"], (s["cooldown"] or {}).get("until"))
             for s in data["slots"]])


def _remaining(window):
    used = (window or {}).get("usedPercent")
    if type(used) in (int, float) and math.isfinite(used):
        return 100 - used


def quota_order(slots, mode, preferred, demote_duplicates):
    """Match sortSlotsByQuota, preserving inventory order for equal ranks."""
    now = time.time()

    def rank(slot):
        if slot["slot"] == preferred:
            return (-1,)
        if slot.get("disabled"):
            return (4,)
        if slot.get("loggedIn") is False:
            return (3,)
        limits = slot.get("rateLimits") or {}
        five, week = _remaining(limits.get("fiveHour")), _remaining(limits.get("weekly"))
        if ((slot.get("cooldown") or {}).get("until", 0) > now
                or any(value is not None and value <= 0 for value in (five, week))
                or slot.get("ordinaryUsageAllowed") is False or limits.get("spendControlReached")):
            return (2,)
        score, secondary = (week, five) if mode == "weekly" else (five, week)
        if mode in ("combined", "weeklyReset"):
            score = (week if five is None else five if week is None else .65 * five + .35 * week)
        if score is None:
            return (1,)
        if mode == "weeklyReset":
            reset = (limits.get("weekly") or {}).get("resetsAt")
            if (week is not None and week > 0 and type(reset) in (int, float)
                    and math.isfinite(reset) and reset > now
                    and (limits.get("fiveHour") is None or five is not None and five >= 20)):
                return (0, 0, reset, -week, -five if five is not None else math.inf)
            return (0, 1, -score, -week if week is not None else math.inf)
        return (0, -score, -secondary if secondary is not None else math.inf)

    ranked = sorted(((rank(s), s) for s in slots), key=lambda pair: pair[0])
    seen = set()
    healthy, duplicates, unavailable = [], [], []
    for (tier, *_), slot in ranked:
        group = slot.get("accountGroupKey")
        if tier >= 2:
            unavailable.append(slot["slot"])
        elif demote_duplicates and tier == 0 and group and group in seen:
            duplicates.append(slot["slot"])
        else:
            healthy.append(slot["slot"])
            if group and tier <= 0:
                seen.add(group)
    return healthy + duplicates + unavailable


class DispatchState:
    def __init__(self, paths):
        self.paths = paths
        self.priority = paths.config_dir / "priority"
        self.disabled = paths.config_dir / "disabled"
        self.pref = paths.cache_dir / "preferred_codex_slot"
        self.cooldowns = paths.cache_dir / "cooldowns"
        self.leases = paths.cache_dir / "leases"

    @contextmanager
    def locked(self):
        private_dir(self.paths.cache_dir)
        with file_lock(self.paths.cache_dir / "state.flock"):
            for folder in (self.paths.config_dir, self.cooldowns, self.leases):
                private_dir(folder)
            yield

    def _key(self, slot):
        return directory_identity_key(self.paths.slot_home(slot))

    def _canonical(self, slot):
        path = self.paths.slot_home(slot).resolve()
        if path.parent == self.paths.home.resolve() and path.is_dir():
            if path.name == ".codex":
                return "acc1"
            if path.name.startswith(".codex-"):
                name = path.name[7:]
                if valid_slot_name(name) and name != "acc1":
                    return name
        return slot

    def _preferred(self):
        value = "" if self.pref.is_symlink() else _compact(read_text(self.pref))
        return value if valid_slot_name(value) else None

    def _disabled(self):
        names = [s for s, _ in _entries(self.disabled) if s] + _tokens(self.paths.disabled)
        return {s: self._key(s) for s in dict.fromkeys(names)}

    def _cooldown(self, slot):
        path = self.cooldowns / validate_slot(slot)
        if path.name.casefold() == "auth.json" or path.is_symlink() or not path.is_file():
            return None
        try:
            lines = read_text(path).splitlines()
            until = int(lines[0])
            recorded = int(lines[1]) if len(lines) > 1 and lines[1].strip().isdigit() else 0
        except (ValueError, IndexError, OSError):
            return None
        now = int(time.time())
        if until <= now:
            _remove(path)
            return None
        return dict(until=until, recordedAt=recorded, remainingSec=until - now)

    def inventory(self):
        with self.locked():
            return self._inventory()

    def _inventory(self, *, include_leases=True):
        pref = self._preferred()
        disabled = self._disabled()
        priority = (_tokens(self.paths.priority, r"[, \t\r\n]+") if self.paths.priority
                    else [s for s, _ in _entries(self.priority) if s])
        candidates = [pref, *priority, "acc3", "acc1", "acc2", "acc1"]
        candidates.extend(p.name[7:] for p in sorted(self.paths.home.glob(".codex-*"))
                          if not p.is_symlink() and p.is_dir())
        slots, seen, keys = [], set(), set()
        for name in candidates:
            if not valid_slot_name(name) or name in seen:
                continue
            seen.add(name)
            key = self._key(name)
            if not key or key in keys:
                continue
            keys.add(key)
            canonical = self._canonical(name)
            leases = _leases(self.leases, name) if include_leases else []
            slots.append(dict(slot=name, canonical=canonical, identity=key,
                              home=str(self.paths.slot_home(name)),
                              symlink=self.paths.slot_home(name).is_symlink(),
                              protected=name == "acc1" or key == self._key("acc1"),
                              disabled=name in disabled or key in disabled.values(),
                              cooldown=self._cooldown(name), leases=leases,
                              activeLeaseCount=len(leases)))
        order = [s["slot"] for s in slots if not s["disabled"]]
        return dict(slots=slots, order=order, priority=priority,
                    preferred=pref if pref in order else None,
                    overrides={k: v for k, v in (("CODEX_PRIORITY", self.paths.priority),
                                                 ("CODEX_DISABLED", self.paths.disabled)) if v})

    def save_priority(self, slots, *, snapshot=None):
        if not isinstance(slots, list):
            raise ValueError("请提供槽位列表")
        names = list(dict.fromkeys(validate_slot(s) for s in slots))
        with self.locked():
            if snapshot is not None:
                # Probes run outside state.flock. Don't undo a concurrent manual
                # edit or resurrect a renamed/deleted slot when committing.
                current = self._inventory(include_leases=False)
                if _routing_key(snapshot) != _routing_key(current):
                    raise Conflict("调度状态已变化，请重新均衡")
            atomic_write(self.priority, "".join(f"{s}\n" for s in names))

    def pin_slot(self, slot):
        with self.locked():
            if not self._key(slot):
                raise FileNotFoundError("槽位不存在")
            target = self._canonical(slot)
            disabled = self._disabled()
            if slot in disabled or target in disabled or self._key(target) in disabled.values():
                raise ValueError("请先启用该槽位")
            atomic_write(self.pref, target + "\n")
            _remove(self.cooldowns / target)

    def reset_auto(self, clear_cooldowns=True):
        with self.locked():
            regular(self.pref)
            _remove(self.pref)
            if clear_cooldowns:
                for path in self.cooldowns.iterdir():
                    _remove(path)

    def clear_cooldown(self, slot):
        with self.locked():
            _remove(self.cooldowns / validate_slot(slot))

    def _rewrite_slots(self, path, slot, target):
        """Resolve aliases before the move and keep comments even on removed lines."""
        if not regular(path):
            return None
        lines = []
        emitted = False
        for name, line in _entries(path):
            if name and (name in (slot, target) or self._canonical(name) == slot):
                value, marker, comment = line.partition("#")
                indent = value[:len(value) - len(value.lstrip())]
                if target and not emitted:
                    lines.append(indent + target + value[len(value.rstrip()):] + marker + comment)
                    emitted = True
                elif marker:
                    lines.append(indent + marker + comment)
            else:
                lines.append(line)
        return "".join(lines)

    def check_leases(self, homes):
        """Check live leases by name and directory identity under state.flock."""
        names = set(homes)
        for lease in self.leases.iterdir():
            name, sep, _ = lease.name.partition("@")
            if sep and valid_slot_name(name) and lease.name.endswith(".lease"):
                if directory_identity(self.paths.slot_home(name)) in homes.values():
                    names.add(name)
        if any(_leases(self.leases, name, strict=True) for name in names):
            raise Conflict("该槽位仍有活跃租约，请等待相关进程退出后重试")

    def prepare_change(self, slot, target, identity):
        """Called under state.flock. Validate all inputs before changing the home."""
        self.check_leases({slot: identity})
        stale = [p for p in self.leases.glob(f"{slot}@*.lease")
                 if not p.is_symlink() and p.is_file()]
        updates = {}
        for path in (self.priority, self.disabled):
            content = self._rewrite_slots(path, slot, target)
            if content is not None:
                updates[path] = content
        if regular(self.pref) and self._preferred() == slot:
            updates[self.pref] = target + "\n" if target else None

        cooldown = self.cooldowns / slot
        check_name(cooldown)
        move = None
        if not cooldown.is_symlink() and regular(cooldown):
            if target:
                destination = self.cooldowns / target
                if regular(destination):
                    def until(path):
                        try:
                            return int(read_text(path).partition("\n")[0])
                        except ValueError:
                            return 0
                    if until(cooldown) > until(destination):
                        move = destination
                else:
                    move = destination
            if not move:
                updates[cooldown] = None

        warnings = [f"环境变量 {key} 仍引用槽位 {slot}，请更新启动环境并重启管理器。"
                    for key, value in (("CODEX_PRIORITY", self.paths.priority),
                                       ("CODEX_DISABLED", self.paths.disabled))
                    if slot in _tokens(value)]

        def commit():
            for path, content in updates.items():
                if content is None:
                    _remove(path)
                else:
                    atomic_write(path, content)
            if move:
                os.replace(cooldown, move)
            for path in stale:
                _remove(path)
            return warnings

        return commit

    def set_disabled(self, slot, disable):
        with self.locked():
            target = self._canonical(slot)
            key = self._key(target)

            def matches(name):
                return name in (slot, target) or (
                    key and valid_slot_name(name) and self._key(name) == key)

            lines = [line for name, line in _entries(self.disabled) if not matches(name)]
            still = not disable and any(matches(s) for s in _tokens(self.paths.disabled))
            if disable:
                if lines and not lines[-1].endswith("\n"):
                    lines[-1] += "\n"
                lines.append(target + "\n")
            atomic_write(self.disabled, "".join(lines))
            if disable:
                if matches(self._preferred()):
                    _remove(self.pref)
            else:
                for path in self.cooldowns.iterdir():
                    if matches(path.name):
                        _remove(path)
            return {"disabled": bool(disable or still), "disabledByEnv": still}

    def init_slot(self, slot, fast=False, model="gpt-6.3-astra", effort="max", link_shared=True):
        path = self.paths.slot_home(slot)
        with self.locked():
            guard_primary_directory(slot, path, self.paths.slot_home("acc1"))
            if path.is_symlink() or path.exists():
                raise FileExistsError("槽位已存在或为符号链接")
            for value in (model, effort):
                if not isinstance(value, str) or not re.fullmatch(r"[a-zA-Z0-9._:/-]{1,128}", value):
                    raise ValueError("模型或推理强度无效")
            body = ('cli_auth_credentials_store = "file"\n'
                    f'model = {json.dumps(model)}\n')
            if fast:
                body += 'service_tier = "priority"\n'
            body += f'''model_reasoning_effort = {json.dumps(effort)}
model_provider = "chatgpt-http"

[model_providers.chatgpt-http]
name = "ChatGPT HTTP"
base_url = "https://chatgpt.com/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
'''
            path.mkdir(mode=0o700)
            created = []
            try:
                cfg = path / "config.toml"
                fd = os.open(cfg, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
                created.append(cfg)
                with os.fdopen(fd, "w", encoding="utf-8") as f:
                    f.write(body)
                    f.flush()
                    os.fsync(fd)
                if link_shared and not self.paths.slot_home("acc1").is_symlink():
                    for name in ("AGENTS.md", "rules"):
                        src = self.paths.slot_home("acc1") / name
                        if src.exists():
                            (path / name).symlink_to(src)
                            created.append(path / name)
            except Exception:
                for item in reversed(created):
                    item.unlink(missing_ok=True)
                path.rmdir()
                raise
            return {"slot": slot, "home": str(path)}
