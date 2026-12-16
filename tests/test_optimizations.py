import json
import os
import time
from datetime import datetime, timezone
from unittest import TestCase
from unittest.mock import patch

from codex_manager.codex_rpc import probe_slot, rollout_cache
from codex_manager.dispatch_state import quota_order
from codex_manager.paths import Forbidden
from codex_manager.service import Service
from support import Isolated


def event(stamp, used=90):
    return json.dumps(dict(timestamp=stamp, type="event_msg", payload=dict(
        type="token_count", rate_limits=dict(primary=dict(window_minutes=300, used_percent=used)))))


def rollout(home, *events):
    folder = home / "sessions/2026/12/01"
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "rollout-demo.jsonl").write_text("\n".join(events))


def quota(slot, five=None, week=None, reset=None, **fields):
    return dict(slot=slot, loggedIn=True, rateLimits=dict(
        fiveHour=None if five is None else dict(usedPercent=100-five),
        weekly=None if week is None else dict(usedPercent=100-week, resetsAt=reset)), **fields)


class RankingTests(TestCase):
    def test_exhaustion_and_missing_in_every_mode(self):
        slots = [quota("disabled", 0, 0, disabled=True), quota("five", 0, 99),
                 quota("week", 99, 0), quota("negative", -1, 50), quota("none"),
                 quota("both", 1, 1), quota("onlyWeek", None, 6), quota("onlyFive", 7),
                 quota("limit", 50, 55, ordinaryUsageAllowed=False),
                 dict(slot="out", loggedIn=False), dict(slot="null", rateLimits=None)]
        for mode in ("weekly", "weeklyReset", "fiveHour", "combined"):
            with self.subTest(mode=mode):
                result = quota_order(slots, mode, None, False)
                self.assertEqual(result[-6:], ["five", "week", "negative", "limit", "out", "disabled"])
                self.assertLess(result.index("both"), result.index("none"))
                self.assertEqual(quota_order(slots, mode, "week", False)[0], "week")

    @patch("codex_manager.dispatch_state.time.time", return_value=100)
    def test_weekly_reset_ties_threshold_and_tiers(self, clock):
        group = dict(accountGroupKey="g")
        slots = [quota("off", 100, 100, 101, disabled=True),
                 quota("low", 19, 100, 101), quota("expired", 100, 100, 100),
                 quota("invalid", 90, 90, float("inf")), quota("missing", 80, 80),
                 quota("onlyFive", 50), quota("onlyWeek", None, 50),
                 quota("late", 100, 100, 103), quota("smallWeek", 100, 5, 102),
                 quota("threshold", 20, 6, 102), quota("largerFive", 30, 6, 102),
                 quota("same", 30, 6, 102), quota("noFive", None, 6, 102),
                 quota("early", None, 1, 101, **group), quota("dup", 80, 99, 102, **group),
                 quota("cool", 99, 99, 101, cooldown={"until": 110}),
                 quota("zero", 100, 0, 101), quota("unknown"),
                 dict(slot="out", loggedIn=False)]
        self.assertEqual(quota_order(slots, "weeklyReset", None, True),
                         ["early", "largerFive", "same", "threshold", "noFive", "smallWeek", "late",
                          "expired", "invalid", "missing", "onlyWeek", "onlyFive", "low",
                          "unknown", "dup", "cool", "zero", "out", "off"])
        clock.assert_called_once()
        pinned = quota_order(slots, "weeklyReset", "dup", True)
        self.assertEqual(pinned[0], "dup")
        self.assertEqual(pinned[-5], "early")


class ProbeTests(Isolated):
    def setUp(self):
        super().setUp()
        self.svc = Service(self.paths)
        self.addCleanup(self.svc.close)

    def refresh(self, automatic=False):
        return self.svc.overview(True, "acc2", automatic=automatic)

    def test_repeated_errors_offline_recovery_and_independent_timestamps(self):
        live = dict(quota("acc2", 30, 40), accountId="account", source="rpc", refreshedAt=100,
                    usage={"summary": {"lifetimeTokens": 88}}, account={"email": "a@b"})
        offline = dict(quota("acc2", 1, 1), source="rollout_cache", warning="offline",
                       snapshotTimestamp=time.time(), refreshedAt=150, usage=None)
        with patch.object(self.svc, "_probe", side_effect=[
                live, TimeoutError(), offline, dict(loggedIn=True, warning="slow", refreshedAt=200),
                dict(live, refreshedAt=250)]):
            self.assertFalse(self.refresh()["stale"])
            for message in ("实时查询不可用", "offline", "slow"):
                result = self.refresh()
                self.assertTrue(result["stale"])
                self.assertEqual(result["probeError"], message)
                self.assertEqual(result["warning"], message)
                self.assertEqual(result["lastGoodAt"], 100)
                self.assertGreater(result["lastAttemptAt"], 100)
                for key in ("rateLimits", "usage", "account", "accountId", "source"):
                    self.assertEqual(result[key], live[key])
                self.assertEqual(result["quotaSource"], "rpc")
            self.assertEqual(result["lastAttemptAt"], 200)
            result = self.refresh()
            self.assertFalse(result["stale"])
            self.assertIsNone(result["probeError"])
            self.assertEqual(result["lastGoodAt"], 250)

    def test_identity_changes_do_not_restore_previous_quota(self):
        for old, new in [
                (dict(accountId="a"), dict(accountId="b")),
                (dict(account={"accountId": "a"}), dict(account={"accountId": "b"})),
                (dict(workspaceRouting={"chatgptAccountId": "a"}), dict(accountId="b")),
                (dict(account={"email": "one"}), dict(account={"email": "two"})),
                (dict(account={"email": "a", "workspaceName": "w"}), dict(account={"email": "a", "workspaceName": "b"})),
                (dict(userId="old"), dict(userId="new")), ({}, dict(loggedIn=False))]:
            self.svc.invalidate("acc2")
            with self.subTest(new=new), patch.object(self.svc, "_probe", side_effect=[
                    quota("acc2", 30, 30, source="rpc", usage={"old": 1}, **old),
                    dict({"loggedIn": True, "warning": "offline"}, **new),
                    {"warning": "retry"}]):
                self.refresh()
                for _ in range(2):
                    item = self.refresh()
                    self.assertIsNone(item["lastGoodAt"])
                    self.assertFalse(item.get("rateLimits"))
                    self.assertFalse(item.get("usage"))

    def test_mutations_clear_history(self):
        self.refresh()
        self.svc.logout("acc2")
        self.assertNotIn("acc2", self.svc.history)
        (self.b / "logged-out").unlink()
        self.refresh()
        self.svc.rename_slot("acc2", "dev")
        self.assertNotIn("acc2", self.svc.history)
        with patch.object(self.svc, "_probe", return_value={"warning": "no quota"}):
            self.assertIsNone(self.svc.overview(True, "dev")["lastGoodAt"])
        self.svc.delete_slot("dev", "dev")
        self.assertNotIn("dev", self.svc.history)

    def test_concurrency_and_automatic_backoff(self):
        self.assertEqual(self.svc.pool._max_workers, 4)
        custom = Service(self.paths, max_workers=2)
        self.addCleanup(custom.close)
        self.assertEqual(custom.pool._max_workers, 2)
        with patch.object(self.svc, "_probe", return_value={"warning": "retry"}) as mock:
            self.refresh()
            self.refresh(True)
            self.assertEqual(mock.call_count, 1)
            first = self.svc.history["acc2"].retry_at
            self.svc.overview(True, "acc1", automatic=True)
            self.assertEqual(mock.call_count, 2)
            self.refresh()
            self.assertGreater(self.svc.history["acc2"].retry_at, first)
            self.svc.history["acc2"].retry_at = 0
            mock.return_value = quota("acc2", 50)
            self.refresh(True)
            self.assertEqual(mock.call_count, 4)
            self.assertEqual(self.svc.history["acc2"].failures, 0)
            self.refresh(True)
            self.assertEqual(mock.call_count, 5)

    def test_rollout_timestamp_boundary_invalid_and_skipped_notes(self):
        now = 1800000000
        iso = datetime.fromtimestamp(now - 86400, timezone.utc).isoformat()
        rollout(self.b, event(iso, 10), event(now - 86401), event(None), event("bad"))
        notes = []
        with patch("codex_manager.codex_rpc.time.time", return_value=now):
            result = rollout_cache(self.b, now - 86400, notes=notes)
            self.assertEqual(result["rateLimits"]["fiveHour"]["usedPercent"], 10)
            self.assertIn("无效", "".join(notes))
            self.assertIn("切换前", "".join(notes))
            self.assertIsNone(rollout_cache(self.b, max_age_sec=86399))
            (self.b / "no-limits").touch()
            degraded = probe_slot(self.b, self.binary, max_age_sec=60)
            self.assertIn("过期", degraded["snapshotNote"])
            self.assertNotIn("rateLimits", degraded)
            rollout(self.b, event(now-1), event(now-4, 30))
            self.assertEqual(rollout_cache(self.b, now-1)["snapshotTimestamp"], now-1)

    def test_offline_age_checked_even_during_ttl_and_backoff(self):
        rollout(self.b, event(1800000000))
        (self.b / "no-limits").touch()
        with patch("codex_manager.service.time.time", return_value=1800086399) as clock:
            first = self.refresh()
            self.assertEqual(first["quotaSource"], "rollout_cache")
            self.assertTrue(first["stale"])
            clock.return_value += 2
            expired = self.svc.overview(only="acc2")
            self.assertNotIn("rateLimits", expired)
            self.assertIn("过期", expired["probeError"])

    def test_interrupted_swap_blocks_offline_on_both_sides_only(self):
        for home in (self.a, self.b, self.c):
            (home / "no-limits").touch()
            rollout(home, event(time.time()-5))
        self.paths.manager.mkdir(mode=0o700)
        self.paths.switch_journal.write_text(json.dumps([dict(stage="started", slot="acc2", mode="swap")]))
        items = {item["slot"]: item for item in self.svc.overview()["slots"]}
        for name in ("acc1", "acc2"):
            self.assertIn("切换前", items[name]["probeError"])
            self.assertNotIn("rateLimits", items[name])
        self.assertEqual(items["acc3"]["quotaSource"], "rollout_cache")

    def test_switch_guard_survives_restart_rename_delete(self):
        for home in (self.a, self.b):
            (home / "auth.json").touch(mode=0o600)
            rollout(home, event(time.time() - 10))
        self.svc.overview()
        self.svc.activate_default("acc2")
        self.assertNotIn("acc1", self.svc.history)
        self.assertNotIn("acc2", self.svc.history)
        meta = json.loads(self.paths.slot_meta.read_text())
        self.assertEqual(set(meta), {"acc1", "acc2"})
        self.assertEqual(self.paths.slot_meta.stat().st_mode & 0o777, 0o600)
        restarted = Service(self.paths)
        self.addCleanup(restarted.close)
        for name in meta:
            (self.paths.slot_home(name) / "no-limits").touch()
            item = restarted.overview(True, name)
            self.assertIn("切换前", item["probeError"])
            self.assertNotIn("rateLimits", item)
        rollout(self.b, event(time.time()))
        self.assertEqual(restarted.overview(True, "acc2")["source"], "rollout_cache")
        restarted.rename_slot("acc2", "work")
        renamed = json.loads(self.paths.slot_meta.read_text())
        self.assertEqual(renamed, {"work": meta["acc2"], "acc1": meta["acc1"]})
        (self.paths.slot_home("work") / "auth.json").unlink()
        restarted.delete_slot("work", "work")
        self.assertEqual(json.loads(self.paths.slot_meta.read_text()), {"acc1": meta["acc1"]})

    def test_journal_retention_copy_and_permissions(self):
        for home in (self.a, self.b):
            (home / "auth.json").touch(mode=0o600)
        with patch("shutil.copyfileobj", side_effect=AssertionError("unexpected stream copy")):
            for _ in range(21):
                self.svc.activate_default("acc2", "copy")
        path = self.paths.switch_journal
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(path.parent.stat().st_mode & 0o777, 0o700)
        entries = json.loads(path.read_text())
        self.assertEqual(len(entries), 20)
        self.assertEqual(len({e["id"] for e in entries}), 20)
        for entry in entries:
            self.assertEqual(set(entry), {"id","startedAt","updatedAt","slot","mode","backupName","stage","error"})
            self.assertGreaterEqual(entry["updatedAt"], entry["startedAt"])
            self.assertEqual(entry["stage"], "completed")
            self.assertIsNone(entry["error"])
            self.assertRegex(entry["backupName"], r"^\d{8}T\d{6}\.\d{6}Z_acc1\.auth\.bak$")
        self.assertEqual(list(json.loads(self.paths.slot_meta.read_text())), ["acc1"])

    def test_journal_rollback_failure_and_unresolved_warning(self):
        (self.b / "auth.json").touch(mode=0o600)
        unlink = os.unlink
        def fail(name, *, dir_fd):
            if name == "auth.json" and os.path.samestat(os.fstat(dir_fd), self.b.stat()):
                raise OSError("private-fixture-message")
            unlink(name, dir_fd=dir_fd)
        with patch("os.unlink", side_effect=fail), self.assertRaises(OSError):
            self.svc.activate_default("acc2")
        path = self.paths.switch_journal
        self.assertEqual(json.loads(path.read_text())[-1]["stage"], "rolled_back")
        self.assertIn("回滚", self.svc.overview()["switchWarning"])
        with patch("codex_manager.paths._stage", side_effect=OSError("private-fixture-message")), self.assertRaises(OSError):
            self.svc.activate_default("acc2")
        self.assertNotIn("private-fixture-message", path.read_text())
        self.assertEqual(json.loads(path.read_text())[-1]["stage"], "failed")
        self.assertIn("未完成", self.svc.overview()["switchWarning"])
        for stage in ("started", "primary_replaced"):
            path.write_text(json.dumps([dict(stage=stage, slot="acc2", mode="swap")]))
            self.assertIn("未完成", self.svc.overview()["switchWarning"])

    def test_metadata_link_rejection(self):
        target = self.home / "outside"
        target.write_text("untouched")
        self.paths.manager.mkdir()
        (self.b / "auth.json").touch(mode=0o600)
        for path in (self.paths.slot_meta, self.paths.switch_journal):
            for create in (lambda: path.symlink_to(target), lambda: os.link(target, path)):
                create()
                with self.assertRaises(Forbidden):
                    self.svc.activate_default("acc2")
                self.assertFalse((self.a / "auth.json").exists())
                self.assertEqual(target.read_text(), "untouched")
                path.unlink()
