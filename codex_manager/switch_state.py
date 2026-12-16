"""Non-sensitive switch records. Mutations run under the dispatch state lock."""
import json
import math
import os
import secrets
import time

from .paths import atomic_write, private_dir, read_text, valid_slot_name


def _load(path, default):
    if not os.path.lexists(path.parent):
        return default
    private_dir(path.parent)
    return json.loads(read_text(path, json.dumps(default)))


def _save(path, data):
    private_dir(path.parent)
    atomic_write(path, json.dumps(data, ensure_ascii=False, allow_nan=False) + "\n")


def slot_metadata(paths):
    data = _load(paths.slot_meta, {})
    if not isinstance(data, dict):
        raise ValueError("槽位切换记录格式无效")
    for slot, item in data.items():
        stamp = item.get("authSwitchedAt") if isinstance(item, dict) else None
        if not valid_slot_name(slot) or type(stamp) not in (int, float) or not math.isfinite(stamp):
            raise ValueError("槽位切换时间无效")
    return data


def move_metadata(paths, data, slot, target=None):
    updated = data.copy()
    entry = updated.pop(slot, None)
    if target:
        updated.pop(target, None)
        if entry:
            updated[target] = entry
    if updated != data:
        _save(paths.slot_meta, updated)


def journal(paths):
    entries = _load(paths.switch_journal, [])
    if not isinstance(entries, list) or not all(isinstance(e, dict) for e in entries):
        raise ValueError("切换日志格式无效")
    return entries[-20:]


def switch_snapshot(paths):
    """Fence affected slots even after a crash between rename and metadata write."""
    cutoffs = {s: m["authSwitchedAt"] for s, m in slot_metadata(paths).items()}
    entries = journal(paths)
    unfinished = set()
    for entry in entries:
        affected = {"acc1"}
        if entry.get("mode") == "swap" and valid_slot_name(entry.get("slot")):
            affected.add(entry["slot"])
        if entry.get("stage") in ("started", "primary_replaced"):
            unfinished.update(affected)
        elif entry.get("stage") == "completed":
            unfinished.difference_update(affected)
    warning = None
    if unfinished or entries and entries[-1].get("stage") == "failed":
        warning = "有账号切换未完成，请核对 acc1 和来源槽位的登录状态。"
    elif entries and entries[-1].get("stage") == "rolled_back":
        warning = "最近一次账号切换已回滚，原登录状态已恢复。"
    cutoffs.update(dict.fromkeys(unfinished, math.inf))
    return cutoffs, warning


class SwitchRecord:
    def __init__(self, paths, slot, mode):
        self.paths = paths
        self.entries = journal(paths)[-19:]
        self.meta = slot_metadata(paths)
        self.slots = ("acc1", slot) if mode == "swap" else ("acc1",)
        self.entry = dict(id=secrets.token_hex(16), startedAt=time.time(), slot=slot,
                          mode=mode, backupName=None, stage=None, error=None)
        self.entries.append(self.entry)

    def record(self, stage, *, backup=None):
        if backup:
            self.entry["backupName"] = backup
        now = time.time()
        if stage in ("primary_replaced", "completed"):
            # Cover interruptions before swap finishes, then advance the
            # cutoff past the final source change.
            updated = self.meta | {name: dict(authSwitchedAt=now) for name in self.slots}
            _save(self.paths.slot_meta, updated)
        elif stage == "rolled_back":
            _save(self.paths.slot_meta, self.meta)
        error = {"failed": "账号切换未完成", "rolled_back": "账号切换失败，已回滚"}.get(stage)
        self.entry.update(stage=stage, updatedAt=now, error=error)
        _save(self.paths.switch_journal, self.entries)
