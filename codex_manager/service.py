"""Compose a fresh routing snapshot with parallel, deduplicated CLI probes."""
import hashlib
import json
import math
import os
import shlex
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, suppress
from dataclasses import dataclass
from pathlib import Path

from .codex_rpc import (LoginSessionManager, RPC_FAILURES, SNAPSHOT_MAX_AGE, cli_command, logout_slot,
                        probe_slot, restart_app_daemon, snapshot_epoch)
from .config_toml import ConfigStore, Conflict, validate_quick
from .dispatch_state import DispatchState, quota_order
from .paths import (Forbidden, atomic_write, check_removal, directory_identity, directory_identity_key,
                    private_dir, read_text, real_directory, remove_tree, switch_credentials,
                    valid_slot_name, validate_slot)
from .switch_state import SwitchRecord, move_metadata, slot_metadata, switch_snapshot


BALANCE_SETTINGS = dict(enabled=False, mode="fiveHour", intervalSec=300,
                        respectPreferred=True, demoteDuplicates=True)
PRIORITY_OVERRIDE = "环境变量 CODEX_PRIORITY 已生效，自动均衡跳过写入"


def _validate_settings(settings):
    if not isinstance(settings, dict) or settings.keys() - BALANCE_SETTINGS.keys():
        raise ValueError("自动均衡设置字段无效")
    for key, value in settings.items():
        if type(value) is not type(BALANCE_SETTINGS[key]):
            raise ValueError(f"{key} 参数类型无效")
        if key == "mode" and value not in ("fiveHour", "weekly", "combined", "weeklyReset"):
            raise ValueError("请选择有效的均衡策略")
        if key == "intervalSec" and not 60 <= value <= 3600:
            raise ValueError("均衡间隔应为 60 至 3600 秒")


def _account_key(slot):
    if slot.get("loggedIn") is False:
        return
    routing = slot.get("workspaceRouting")
    routed_id = routing.get("chatgptAccountId") if isinstance(routing, dict) else None
    account = slot.get("account")
    for value in (slot.get("accountId"), routed_id,
                  account.get("accountId") if isinstance(account, dict) else None):
        if isinstance(value, str) and value.strip():
            return value.strip()
    if not isinstance(account, dict):
        return
    email = account.get("email")
    if slot.get("loggedIn") is True and isinstance(email, str) and email.strip():
        return f"email:{email.strip().lower()}|{account.get('workspaceName') or ''}"


def _duplicate_groups(slots):
    groups = {}
    for item in slots:
        key = _account_key(item)
        if key:
            groups.setdefault(key, []).append(item)
    result = []
    for key, items in groups.items():
        if len(items) < 2:
            continue
        group_id = hashlib.sha256(key.encode()).hexdigest()[:16]
        names = [s["slot"] for s in items]
        enabled = [s["slot"] for s in items if not s["disabled"]]
        for item in items:
            item.update(accountGroupKey=group_id,
                        duplicatePeers=[n for n in names if n != item["slot"]],
                        duplicateEnabledPeers=[n for n in enabled if n != item["slot"]])
        result.append(dict(groupId=group_id, slots=names, enabledSlots=enabled,
                           activeConflict=len(enabled) >= 2))
    return result


def _identity_changed(previous, current):
    old, new = _account_key(previous), _account_key(current)
    if previous.get("userId") and current.get("userId") and previous["userId"] != current["userId"]:
        return True
    if old and new and not old.startswith("email:") and not new.startswith("email:"):
        return old != new
    a, b = previous.get("account") or {}, current.get("account") or {}
    for key in ("email", "workspaceName", "id"):
        left, right = a.get(key), b.get(key)
        if left and right and str(left).strip().casefold() != str(right).strip().casefold():
            return True
    return False


@dataclass
class ProbeHistory:
    # Only one worker may update a slot at a time. Scheduling reads this
    # object only after the corresponding Future has completed.
    switched_at: float = 0
    identity_since: float = 0
    good: dict | None = None
    failures: int = 0
    retry_at: float = 0

    @property
    def minimum(self):
        return max(self.switched_at, self.identity_since)

    def observe(self, result):
        now = time.time()
        data = dict(result)
        source = data.get("source") or data.get("quotaSource")
        error = data.get("probeError") or data.get("warning")
        logged_out = data.get("loggedIn") is False
        if logged_out or self.good and _identity_changed(self.good, data):
            self.good = None
            self.identity_since = now
            self.failures = 0
        if source == "rollout_cache":
            stamp = snapshot_epoch(data.get("snapshotTimestamp"))
            if stamp is None or stamp < max(self.minimum, now - SNAPSHOT_MAX_AGE):
                data = {k: v for k, v in data.items() if k not in
                        ("rateLimits", "rateLimitsByLimitId", "snapshotTimestamp")}
                source = data["source"] = None
                error = "离线快照已过期或早于账号切换，已跳过"
        limits = data.get("rateLimits") or {}
        values = [(limits.get(k) or {}).get("usedPercent") for k in ("fiveHour", "weekly")]
        valid = any(type(n) in (int, float) and math.isfinite(n) for n in values)
        live = valid and (source in ("rpc", "live") or not source and not error) and not logged_out
        if live:
            self.good = dict(data, lastGoodAt=data.get("refreshedAt") or int(now))
            self.failures = self.retry_at = 0
        elif not logged_out and (error or self.good or source or data.get("loggedIn")):
            error = error or "实时额度不可用"
            self.failures = min(self.failures + 1, 6)
            self.retry_at = time.monotonic() + min(300, 10 * 2 ** (self.failures - 1))
            if self.good:
                # Do not let partial responses or offline estimates overwrite
                # a successful observation. Keep the latest diagnostic.
                data = self.good.copy()
                if result.get("snapshotNote"):
                    data["snapshotNote"] = result["snapshotNote"]
                source = data.get("source") or data.get("quotaSource") or "rpc"
                data["refreshedAt"] = result.get("refreshedAt") or int(now)
            data["warning"] = error
        else:
            self.failures = self.retry_at = 0
        data.update(stale=bool(not live and (self.good or source == "rollout_cache")),
                    probeError=error, quotaSource=source,
                    lastGoodAt=self.good["lastGoodAt"] if self.good else None,
                    lastAttemptAt=result.get("refreshedAt") or int(now))
        return data


class Service:
    def __init__(self, paths, ttl=60, timeout=12, max_workers=4):
        self.paths = paths
        self.state = DispatchState(paths)
        self.config = ConfigStore(paths)
        self.pool = ThreadPoolExecutor(max_workers=max_workers, thread_name_prefix="probe")
        self.ttl, self.timeout = ttl, timeout
        self.lock = threading.RLock()
        self.cache = {}
        self.history = {}
        self.logins = LoginSessionManager(paths.codex_bin, self.invalidate,
                                          primary=paths.slot_home("acc1"))
        self.version = None
        self._balance_lock = threading.RLock()
        self._wake = threading.Event()
        self._closing = threading.Event()
        self._worker = None
        self._balance = self._load_balance()
        if self._balance["enabled"]:
            self._start_worker()

    def _version(self):
        try:
            with tempfile.TemporaryDirectory() as tmp:
                code, version = cli_command(Path(tmp), self.paths.codex_bin, ["--version"], cancel=self._closing)
                if code == 0:
                    return version.splitlines()[0][:80]
        except (IndexError, *RPC_FAILURES):
            pass
        return "codex-cli 不可用"

    def invalidate(self, slot):
        with self.lock:
            self._wait_probes(slot)
            self.cache.pop(slot, None)
            self.history.pop(slot, None)

    def _wait_probes(self, *slots):
        for slot in slots:
            cached = self.cache.get(slot)
            if cached and not cached[2].done():
                cached[2].result()

    def _probe(self, slot):
        try:
            home = self.paths.require_home(slot)
            return probe_slot(home, self.paths.codex_bin, self.timeout, cancel=self._closing,
                              min_snapshot_epoch=self.history[slot].minimum)
        except RPC_FAILURES:
            return {"warning": "无法读取槽位，请检查目录和配置权限", "loggedIn": None}

    def _attempt(self, slot, history):
        try:
            result = self._probe(slot)
            if not isinstance(result, dict):
                raise ValueError("探测结果无效")
        except (*RPC_FAILURES, RuntimeError, TypeError, AttributeError):
            result = {"warning": "实时查询不可用", "loggedIn": None}
        return history.observe(result)

    def _future(self, item, refresh, automatic=False, minimum=0):
        slot = item["canonical"]
        with self.lock:
            now = time.monotonic()
            cached = self.cache.get(slot)
            history = self.history.get(slot)
            if cached:
                identity, expires, job = cached
                if identity == item["identity"] and (not history or minimum == history.switched_at):
                    if not job.done():
                        return job
                    cached_ok = not refresh and expires > now
                    backoff = (automatic or not refresh) and history and history.retry_at > now
                    if not job.exception() and (cached_ok or backoff):
                        payload = job.result()
                        if payload.get("quotaSource") != "rollout_cache":
                            return job
                        stamp = snapshot_epoch(payload.get("snapshotTimestamp"))
                        if stamp is not None and stamp >= max(minimum, time.time() - SNAPSHOT_MAX_AGE):
                            return job
                else:
                    history = None
                self._wait_probes(slot)
            self.history[slot] = history = history or ProbeHistory(minimum)
            job = self.pool.submit(self._attempt, slot, history)
            self.cache[slot] = item["identity"], now + self.ttl, job
            return job

    def overview(self, refresh=False, only=None, *, automatic=False):
        # Schedule against one inventory snapshot. A mutation must see every
        # outstanding probe for the old home before it can move that directory.
        with self.lock:
            result, jobs = self._schedule(refresh, only, automatic)
        for item, future in jobs:
            slot = item["canonical"]
            item["command"] = f"CODEX_HOME={shlex.quote(item['home'])} codex"
            try:
                item["config"] = self.config.get(slot, full=False)
            except (OSError, ValueError):
                item["config"] = {"quick": {}, "error": "无法读取配置"}
            # Routing and path fields always come from the current inventory.
            item.update({k: v for k, v in future.result().items() if k not in item})
        result["version"] = self.version.result()
        if only:
            return result["slots"][0]
        result["duplicateGroups"] = _duplicate_groups(result["slots"])
        result["autoBalance"] = self.auto_balance()
        return result

    def _schedule(self, refresh, only, automatic):
        with self.state.locked():
            result = self.state._inventory()
            try:
                cutoffs, result["switchWarning"] = switch_snapshot(self.paths)
                floor = 0
            except (OSError, ValueError, RecursionError):
                cutoffs, floor = {}, math.inf
                result["switchWarning"] = "无法读取账号切换记录，已暂停使用离线快照。"
        if only is not None:
            self.paths.require_home(only)
            result["slots"] = [s for s in result["slots"] if only in (s["slot"], s["canonical"])]
            if not result["slots"]:
                raise FileNotFoundError("槽位不存在")
        if self.version is None:
            self.version = self.pool.submit(self._version)
        jobs = [(item, self._future(item, refresh, automatic, cutoffs.get(item["canonical"], floor)))
                for item in result["slots"]]
        return result, jobs

    def _load_balance(self):
        defaults = dict(BALANCE_SETTINGS, lastRunAt=None, lastOrder=[], lastChanged=False,
                        lastReason=None, lastError=None)
        if not os.path.lexists(self.paths.manager):
            return defaults
        try:
            path = private_dir(self.paths.manager) / "auto_balance.json"
            saved = json.loads(read_text(path, "{}"))
            if not isinstance(saved, dict) or saved.keys() - defaults.keys():
                raise ValueError
            _validate_settings({k: v for k, v in saved.items() if k in BALANCE_SETTINGS})
            data = defaults | saved
            if (type(data["lastChanged"]) is not bool
                    or not isinstance(data["lastOrder"], list)
                    or not all(map(valid_slot_name, data["lastOrder"]))
                    or type(data["lastRunAt"]) not in (int, type(None))
                    or any(type(data[k]) not in (str, type(None)) for k in ("lastError", "lastReason"))):
                raise ValueError
            return data
        except (OSError, ValueError, RecursionError):
            return dict(defaults, lastError="自动均衡设置无法读取，已暂停，请检查后重新保存")

    def auto_balance(self):
        with self.lock:
            return dict(self._balance, lastOrder=self._balance["lastOrder"].copy())

    def _save_balance(self, **changes):
        with self.lock, self.state.locked():
            data = self._balance | changes
            path = private_dir(self.paths.manager) / "auto_balance.json"
            atomic_write(path, json.dumps(data, ensure_ascii=False, indent=2) + "\n")
            self._balance = data
        return self.auto_balance()

    def _start_worker(self):
        if self._worker is None:
            self._worker = threading.Thread(target=self._balance_loop, name="auto-balance", daemon=True)
            self._worker.start()

    def _balance_loop(self):
        while not self._closing.is_set():
            with self._balance_lock:
                self._wake.clear()
                if self._closing.is_set():
                    return
                interval = self._balance["intervalSec"] if self._balance["enabled"] else None
            if self._wake.wait(interval):
                continue
            with self._balance_lock:
                if self._wake.is_set() or self._closing.is_set():
                    continue
                try:
                    self.run_auto_balance(refresh=True, automatic=True)
                except OSError:
                    # A failed status write must not kill future scheduled runs.
                    with self.lock:
                        self._balance = dict(self._balance, lastError="无法保存均衡状态，请检查文件权限")

    def update_auto_balance(self, settings, *, run_now=False):
        _validate_settings(settings)
        with self._balance_lock:
            status = self._save_balance(**settings)
            if status["enabled"]:
                self._start_worker()
            self._wake.set()
            return self.run_auto_balance(refresh=True) if run_now else status

    def run_auto_balance(self, refresh=True, *, automatic=False):
        # Serialize settings and runs, but never hold state.flock during RPC.
        with self._balance_lock:
            status = dict(lastRunAt=int(time.time()), lastChanged=False, lastReason=None, lastError=None)
            if self.state.paths.priority or os.environ.get("CODEX_PRIORITY"):
                status["lastError"] = PRIORITY_OVERRIDE
                return self._save_balance(**status)
            try:
                data = self.overview(refresh=refresh, automatic=True) if automatic else self.overview(refresh=refresh)
                if self._closing.is_set():
                    return self.auto_balance()
                settings = self._balance
                preferred = data["preferred"] if settings["respectPreferred"] else None
                order = quota_order(data["slots"], settings["mode"], preferred, settings["demoteDuplicates"])
                changed = order != data["priority"]
                if changed:
                    self.state.save_priority(order, snapshot=data)
                status.update(lastOrder=order, lastChanged=changed,
                              lastReason="已更新优先级" if changed else "当前顺序已最优")
            except Conflict as exc:
                status["lastError"] = str(exc)
            except Exception:
                status["lastError"] = "均衡失败，请检查槽位、调度文件及权限"
            return self._save_balance(**status)

    def batch_quick(self, slots, changes, revisions=None, *, preview=False):
        if not isinstance(slots, list) or not slots:
            raise ValueError("请至少选择一个槽位")
        names = dict.fromkeys(validate_slot(s) for s in slots)
        validate_quick(changes)
        if not changes:
            raise ValueError("请至少选择一个快捷配置字段")
        if revisions is not None and not isinstance(revisions, dict):
            raise ValueError("配置版本应为槽位与 SHA-256 的映射")
        updated, failed, items = [], [], []
        for name in names:
            try:
                with self.lock, self.state.locked():
                    self.paths.require_home(name)
                    if preview:
                        items.append(self.config.preview_quick(name, changes))
                        continue
                    revision = revisions.get(name) if revisions is not None else None
                    if revisions is not None and not isinstance(revision, str):
                        raise Conflict("缺少有效配置版本，请重新预览")
                    result = self.config.update_quick_config(name, changes, revision)
                    self.invalidate(name)
                updated.append(dict(slot=name, backup=result["backup"]))
                continue
            except FileNotFoundError:
                error = "槽位或配置目录不存在"
            except (Forbidden, ValueError, Conflict) as exc:
                error = str(exc)
            except (OSError, RecursionError):
                error = "无法处理配置，请检查文件权限和 TOML 格式"
            if preview:
                items.append(dict(slot=name, ok=False, changed=False, revision=None, diffs=[], error=error))
            else:
                failed.append(dict(slot=name, error=error))
        if preview:
            return dict(ok=True, items=items)
        return dict(ok=not failed, updated=updated, failed=failed)

    def login(self, slot, mode):
        with self.logins.lock:
            return self.logins.start_login(slot, self.paths.require_home(slot), mode)

    def logout(self, slot):
        with self.logins.lock:
            home = self.paths.require_home(slot)
            if any(self.logins.sessions[sid]["slot"] == slot for sid in self.logins.workers):
                raise Conflict("该槽位正在登录，请先取消登录")
            logout_slot(home, self.paths.codex_bin, slot=slot, primary=self.paths.slot_home("acc1"))
            self.invalidate(slot)

    def _check_logins(self, homes):
        for session in self.logins.sessions.values():
            if session["status"] != "pending":
                continue
            name = session["slot"]
            if name in homes or directory_identity(self.paths.slot_home(name)) in homes.values():
                raise Conflict("该槽位正在登录，请先取消登录")

    def activate_default(self, slot, mode="swap", restart_daemon=False):
        if mode not in ("swap", "copy") or type(restart_daemon) is not bool:
            raise ValueError("切换模式应为 swap 或 copy，重启开关应为布尔值")
        with self.logins.lock, self.lock:
            self._wait_probes("acc1", slot)
            with self.state.locked():
                source = self.paths.mutable_slot(slot)
                primary = self.paths.require_home("acc1")
                source_id = real_directory(source, primary)
                primary_id = directory_identity(primary)
                homes = {slot: source_id, "acc1": primary_id}
                self._check_logins(homes)
                self.state.check_leases(homes)
                source_store = self.config.credentials_store(slot)
                primary_store = self.config.credentials_store("acc1")
                if source_store == "keyring":
                    raise ValueError("来源槽位使用系统钥匙串（keyring），请改为 file 并重新登录后再切换")
                if primary_store == "keyring" and (mode == "swap" or not os.path.lexists(primary / "auth.json")):
                    raise ValueError("acc1 使用系统钥匙串（keyring），无法互换或接收首次登录，请改为 file 后重试")
                transaction = SwitchRecord(self.paths, slot, mode)
                try:
                    switch_credentials(primary, source, primary_id, source_id, self.paths.manager,
                                       mode, record=transaction.record)
                    transaction.record("completed")
                except BaseException:
                    if transaction.entry["stage"] not in (None, "rolled_back"):
                        with suppress(OSError):
                            transaction.record("failed")
                    raise
                finally:
                    if transaction.entry["stage"]:
                        self.invalidate("acc1")
                        self.invalidate(slot)
            restarted, note = False, None
            if restart_daemon:
                restarted, note = restart_app_daemon(primary, self.paths.codex_bin)
            return dict(ok=True, slot=slot, primary="acc1", mode=mode,
                        daemonRestarted=restarted, daemonNote=note)

    @contextmanager
    def _locked_slot(self, slot):
        # Same lock order as login completion. Block new login workers and
        # probe scheduling until the change has committed.
        with self.logins.lock, self.lock:
            self._wait_probes(slot)
            with self.state.locked():
                source = self.paths.mutable_slot(slot)
                identity = real_directory(source, self.paths.slot_home("acc1"))
                self._check_logins({slot: identity})
                yield source, identity

    def rename_slot(self, slot, new_slot):
        primary = self.paths.slot_home("acc1")
        with self._locked_slot(slot) as (source, identity):
            validate_slot(new_slot)
            if new_slot == "acc1" or new_slot == slot or len(new_slot) > 248:
                raise ValueError("新名称不能为 acc1、原名称或超过 248 个字符")
            dest = self.paths.slot_home(new_slot)
            if os.path.lexists(dest) or primary.resolve() == dest.resolve():
                raise ValueError("目标槽位或目录已存在或被主账号占用")
            commit = self.state.prepare_change(slot, new_slot, identity)
            metadata = slot_metadata(self.paths)
            migrate = self.config.prepare_migration(slot, new_slot)
            if real_directory(self.paths.mutable_slot(slot), primary) != identity:
                raise Forbidden("槽位目录已变化")
            if os.path.lexists(dest):
                raise ValueError("目标槽位或目录已存在")
            os.rename(source, dest)
            try:
                move_metadata(self.paths, metadata, slot, new_slot)
                if migrate:
                    migrate()
            except Exception:
                if not os.path.lexists(source) and real_directory(dest, primary) == identity:
                    os.rename(dest, source)
                    move_metadata(self.paths, slot_metadata(self.paths), new_slot, slot)
                raise
            cached = self.cache.get(slot)
            self.invalidate(slot)
            self.invalidate(new_slot)
            # Only the CLI payload is cached. The next overview derives slot,
            # canonical, home and command from the new inventory.
            if (cached and cached[0] == directory_identity_key(dest)
                    and not cached[2].result().get("stale")):
                self.cache[new_slot] = cached
            return dict(ok=True, oldSlot=slot, slot=new_slot, home=str(dest), warnings=commit())

    def delete_slot(self, slot, confirm, delete_backups=False, auto_logout=False):
        primary = self.paths.slot_home("acc1")
        with self._locked_slot(slot) as (source, identity):
            if confirm != slot:
                raise ValueError("请准确输入要删除的槽位名称")
            commit = self.state.prepare_change(slot, None, identity)
            metadata = slot_metadata(self.paths)
            backup = self.config.existing_backups(slot) if delete_backups else None
            if backup:
                backup_id = check_removal(backup, primary)
            if auto_logout:
                if real_directory(source, primary) != identity:
                    raise Forbidden("槽位目录已变化")
                auth = source / "auth.json"
                if os.path.lexists(auth) and not auth.is_symlink():
                    logout_slot(source, self.paths.codex_bin, slot=slot, primary=primary)
                    self.invalidate(slot)
            if check_removal(source, primary) != identity:
                raise Forbidden("槽位目录已变化")
            remove_tree(self.paths.mutable_slot(slot), primary, identity)
            self.invalidate(slot)
            move_metadata(self.paths, metadata, slot)
            warnings = commit()
            if backup and self.config.existing_backups(slot) == backup:
                remove_tree(backup, primary, backup_id)
            return dict(ok=True, slot=slot, deleted=True, warnings=warnings)

    def close(self):
        self._closing.set()
        self._wake.set()
        if self._worker:
            self._worker.join()
        self.logins.shutdown_all()
        self.pool.shutdown(wait=True, cancel_futures=True)
