import json
import os
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from dataclasses import replace
from types import SimpleNamespace
from unittest.mock import patch

from codex_manager.config_toml import Conflict
from codex_manager.dispatch_state import quota_order
from codex_manager.paths import Forbidden
from codex_manager.service import Service
from support import Isolated


class ServiceTests(Isolated):
    def setUp(self):
        super().setUp()
        self.service = Service(self.paths)
        self.addCleanup(self.service.close)

    def test_duplicate_groups_and_login_boundaries(self):
        svc = self.service
        for name in ("email", "other", "unknown", "out"):
            self.paths.slot_home(name).mkdir()
        account = dict(email="User@Example.invalid", workspaceName="team")
        probes = dict(acc1=dict(loggedIn=True, accountId="primary", account=account),
                      acc3=dict(loggedIn=None, accountId=" ", workspaceRouting={"chatgptAccountId":"primary"}),
                      acc2=dict(loggedIn=True, account=account),
                      email=dict(loggedIn=True, account=dict(account, email=account["email"].lower())),
                      other=dict(loggedIn=True, account=dict(account, workspaceName="other")),
                      unknown=dict(loggedIn=None, account=account),
                      out=dict(loggedIn=False, accountId="primary", account=account))
        with patch.object(svc, "_probe", side_effect=probes.get):
            data = svc.overview()
            primary, fallback = data["duplicateGroups"]
            self.assertEqual(primary["slots"], ["acc3", "acc1"])
            self.assertEqual(fallback["slots"], ["acc2", "email"])
            self.assertTrue(primary["activeConflict"])
            self.assertNotEqual(primary["groupId"], fallback["groupId"])
            self.assertRegex(fallback["groupId"], "^[0-9a-f]{16}$")
            svc.state.set_disabled("acc3", True)
            svc.state.save_priority(["acc1", "email"])
            again = svc.overview(True)
            group = again["duplicateGroups"][0]
            self.assertEqual(group["groupId"], primary["groupId"])
            self.assertFalse(group["activeConflict"])
            self.assertEqual(group["enabledSlots"], ["acc1"])
            first = again["slots"][0]
            self.assertEqual(first["accountGroupKey"], group["groupId"])
            self.assertEqual(first["duplicatePeers"], ["acc3"])
            self.assertEqual(first["duplicateEnabledPeers"], [])
            self.assertEqual(again["slots"][1]["accountGroupKey"], fallback["groupId"])

    def test_balance_persistence_validation_and_idle_shutdown(self):
        svc = self.service
        for bad in ({"enabled":1}, {"mode":"invalid"}, {"mode":[]}, {"respectPreferred":None},
                    {"demoteDuplicates":"true"}, {"intervalSec":59}, {"intervalSec":3601},
                    {"intervalSec":60.0}, {"intervalSec":True}, {"lastOrder":[]}):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                svc.update_auto_balance(bad)
        self.assertIsNone(svc._worker)
        status = svc.update_auto_balance(dict(enabled=True, mode="weekly", intervalSec=3600,
                                              respectPreferred=False, demoteDuplicates=False))
        self.assertTrue(svc._worker.is_alive())
        path = self.paths.manager / "auto_balance.json"
        self.assertEqual(json.loads(path.read_text()), status)
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(path.parent.stat().st_mode & 0o777, 0o700)
        svc.close()
        self.assertFalse(svc._worker.is_alive())
        again = Service(self.paths)
        self.addCleanup(again.close)
        self.assertEqual(again.auto_balance(), status)
        self.assertTrue(again._worker.is_alive())
        again.update_auto_balance({"enabled":False})
        again.close()
        self.assertFalse(again._worker.is_alive())

    def test_scheduled_run_cancels_slow_cli_on_close(self):
        svc = self.service
        (self.a / "timeout").touch()
        wait = svc._wake.wait
        def short_interval(seconds):
            self.assertEqual(seconds, 60)
            return wait(.02)

        with patch.object(svc._wake, "wait", side_effect=short_interval):
            svc.update_auto_balance(dict(enabled=True, intervalSec=60))
            for _ in range(200):
                if (self.a / "child").exists():
                    break
                time.sleep(.01)
            self.assertTrue((self.a / "child").exists())
            start = time.monotonic()
            svc.close()
            self.assertLess(time.monotonic() - start, 2)
            self.assertFalse(svc._worker.is_alive())
            self.assertFalse(self.state.priority.exists())

    def test_balance_scores_pin_duplicates_and_noop(self):
        svc = self.service
        values = dict(acc1=(10,90), acc2=(25,25), acc3=(80,5))
        def probe(slot):
            five, week = values[slot]
            return dict(loggedIn=True, accountId=slot, rateLimits=dict(
                fiveHour=dict(usedPercent=five), weekly=dict(usedPercent=week)))

        with patch.object(svc, "_probe", side_effect=probe):
            for mode, expected in (("fiveHour", ["acc1","acc2","acc3"]),
                                   ("weekly", ["acc3","acc2","acc1"]),
                                   ("combined", ["acc2","acc1","acc3"])):
                svc.update_auto_balance(dict(mode=mode))
                result = svc.run_auto_balance()
                self.assertTrue(result["lastChanged"], result)
                self.assertEqual(result["lastOrder"], expected)
                self.assertEqual(self.state.priority.read_text().splitlines(), expected)
                with patch.object(svc.state, "save_priority") as save:
                    same = svc.run_auto_balance(refresh=False)
                    save.assert_not_called()
                    self.assertFalse(same["lastChanged"])
                    self.assertEqual(same["lastReason"], "当前顺序已最优")
            svc.state.pin_slot("acc3")
            self.assertEqual(svc.run_auto_balance()["lastOrder"][0], "acc3")
            svc.update_auto_balance(dict(respectPreferred=False, mode="fiveHour"))
            self.assertEqual(svc.run_auto_balance()["lastOrder"][0], "acc1")
        with patch.object(svc, "_probe", side_effect=lambda s: dict(probe(s), accountId="pair" if s!="acc3" else s)):
            self.assertEqual(svc.run_auto_balance()["lastOrder"], ["acc1","acc3","acc2"])
            svc.update_auto_balance(dict(demoteDuplicates=False))
            self.assertEqual(svc.run_auto_balance()["lastOrder"], ["acc1","acc2","acc3"])
            svc.state.pin_slot("acc2")
            svc.update_auto_balance(dict(demoteDuplicates=True, respectPreferred=True))
            self.assertEqual(svc.run_auto_balance()["lastOrder"], ["acc2","acc3","acc1"])

    def test_balance_tiers_and_combined_fallback(self):
        def slot(name, used=None, week=None, **kw):
            return dict(slot=name, rateLimits=dict(fiveHour=dict(usedPercent=used),
                                                   weekly=dict(usedPercent=week)), **kw)

        slots = [slot("disabled", 0, disabled=True), slot("out", 0, loggedIn=False),
                 slot("cool", 0, cooldown=dict(until=time.time()+60)),
                 slot("limited", 0, ordinaryUsageAllowed=False),
                 dict(slot="spent", rateLimits=dict(spendControlReached=True)),
                 slot("none"), slot("dup", 5, accountGroupKey="pair"),
                 slot("first", 1, accountGroupKey="pair"), slot("weekly", week=15),
                 slot("a", 30, 25), slot("b", 30, 20), slot("c", 30, 20)]
        tail = ["cool", "limited", "spent", "out", "disabled"]
        self.assertEqual(quota_order(slots, "combined", None, True),
                         ["first","weekly","b","c","a","none","dup",*tail])
        self.assertEqual(quota_order(slots, "fiveHour", None, True),
                         ["first","b","c","a","none","weekly","dup",*tail])

    def test_balance_override_and_concurrent_manual_priority(self):
        svc = self.service
        self.state.save_priority(["acc2"])
        override = Service(replace(self.paths, priority="acc1,acc3"))
        self.addCleanup(override.close)
        with patch.object(override.state, "save_priority") as save:
            status = override.run_auto_balance()
            self.assertFalse(status["lastChanged"])
            self.assertIn("CODEX_PRIORITY", status["lastError"])
            self.assertTrue(status["lastRunAt"])
            save.assert_not_called()
            self.assertEqual(json.loads((self.paths.manager/"auto_balance.json").read_text()), status)
        before = svc.overview()
        self.state.save_priority(["acc1"])
        with patch.object(svc, "overview", return_value=before):
            self.assertIn("调度状态", svc.run_auto_balance()["lastError"])
        self.assertEqual(self.state.priority.read_text(), "acc1\n")

    def test_balance_serializes_overlapping_runs(self):
        svc = self.service
        entered, release = threading.Event(), threading.Event()
        overview = svc.overview

        def slow_overview(refresh):
            entered.set()
            release.wait(3)
            return overview(refresh)

        with patch.object(svc, "overview", side_effect=slow_overview) as calls, \
                ThreadPoolExecutor(max_workers=2) as pool:
            first = pool.submit(svc.run_auto_balance)
            self.assertTrue(entered.wait(2))
            second = pool.submit(svc.run_auto_balance)
            with self.assertRaises(TimeoutError):
                second.result(timeout=.08)
            self.assertEqual(calls.call_count, 1)
            release.set()
            self.assertTrue(first.result(timeout=3)["lastChanged"])
            self.assertFalse(second.result(timeout=3)["lastChanged"])

    def test_balance_rejects_symlink_settings_and_priority(self):
        svc = self.service
        target = self.home / "outside"
        target.write_text("unchanged")
        self.paths.manager.mkdir()
        settings = self.paths.manager / "auto_balance.json"
        settings.symlink_to(target)
        with self.assertRaises(Forbidden):
            svc.update_auto_balance(dict(enabled=True))
        self.assertFalse(svc.auto_balance()["enabled"])
        settings.unlink()
        self.state.priority.symlink_to(target)
        self.assertTrue(svc.run_auto_balance()["lastError"])
        self.assertEqual(target.read_text(), "unchanged")

    def test_parallel_refresh_and_shared_inflight_results(self):
        started = threading.Barrier(4)
        release = threading.Event()

        def probe(slot):
            started.wait(timeout=4)
            release.wait(timeout=4)
            return {"loggedIn": True}

        with patch.object(self.service, "_probe", side_effect=probe) as mock:
            with ThreadPoolExecutor(max_workers=2) as callers:
                first = callers.submit(self.service.overview, True)
                started.wait(timeout=4)
                item = self.service.state.inventory()["slots"][0]
                shared = self.service._future(item, True)
                self.assertFalse(shared.done())
                release.set()
                self.assertEqual(len(first.result(timeout=4)["slots"]), 3)
                self.assertTrue(shared.result()["loggedIn"])
                self.service.overview(False)
                self.assertEqual(mock.call_count, 3)

    def test_ttl_and_replaced_directory(self):
        with patch.object(self.service, "_probe", return_value={"loggedIn": False}) as mock:
            self.service.ttl = .05
            self.service.overview(only="acc2")
            time.sleep(.06)
            self.service.overview(only="acc2")
            self.assertEqual(mock.call_count, 2)
            self.b.rename(self.home / "old")
            self.b.mkdir()
            self.service.overview(only="acc2")
            self.assertEqual(mock.call_count, 3)

    def test_logout_during_login(self):
        (self.c / "pending").touch()
        session = self.service.login("acc3", "chatgpt")
        with self.assertRaises(Conflict):
            self.service.logout("acc3")
        self.service.logins.cancel_session(session["sessionId"])
        self.service.logout("acc3")
        self.assertTrue((self.c / "logged-out").exists())

    def test_explicit_alias_is_protected_in_ui(self):
        self.service.state.save_priority(["alias", "acc2"])
        item = self.service.overview()["slots"][0]
        self.assertEqual(item["slot"], "alias")
        self.assertEqual(item["canonical"], "acc1")
        self.assertTrue(item["protected"])
        self.assertTrue(item["loggedIn"])

    def test_mutations_wait_for_dispatch_lock_and_recheck_leases(self):
        svc = self.service
        for change in (lambda: svc.rename_slot("acc2","dev"),
                       lambda: svc.delete_slot("acc2","acc2")):
            lease = self.state.leases / f"acc2@{os.getpid()}.new.lease"
            with ThreadPoolExecutor(max_workers=1) as pool:
                with self.state.locked():
                    future = pool.submit(change)
                    with self.assertRaises(TimeoutError):
                        future.result(timeout=.08)
                    lease.touch()
                with self.assertRaises(Conflict):
                    future.result(timeout=2)
            lease.unlink()
            self.assertTrue(self.b.is_dir())

    def test_change_rechecks_home_before_mutating(self):
        svc = self.service
        prepare = svc.state.prepare_change
        saved = self.home / "saved"

        def swap(*args):
            commit = prepare(*args)
            self.b.rename(saved)
            self.b.symlink_to(self.a)
            return commit

        with patch.object(svc.state, "prepare_change", side_effect=swap):
            for change in (lambda: svc.rename_slot("acc2","dev"),
                           lambda: svc.delete_slot("acc2","acc2")):
                with self.assertRaises(Forbidden):
                    change()
                self.assertTrue(self.b.is_symlink())
                self.assertTrue(self.a.is_dir())
                self.b.unlink()
                saved.rename(self.b)

    def test_credential_name_aborts_before_removal(self):
        # Simulate only a directory entry name. Never create or access a credential.
        nested = self.b / "nested"
        nested.mkdir()
        self.state.pref.write_text("acc2\n")
        scan = os.scandir
        lexists = os.path.lexists

        def exists(path):
            return path == target / "auth.json" or lexists(path)

        def entries(path):
            if isinstance(path, int) and os.path.samestat(os.fstat(path), target.stat()):
                return nullcontext([SimpleNamespace(name="auth.json")])
            return scan(path)

        for target, options in ((self.b, {}), (self.b, {"auto_logout":False}),
                                (nested, {"auto_logout":True}), (self.b, {"auto_logout":True})):
            with self.subTest(target=target, options=options), patch("os.scandir", side_effect=entries), \
                    patch("os.path.lexists", side_effect=exists), patch("codex_manager.service.logout_slot") as logout:
                with self.assertRaisesRegex(Forbidden, "凭据"):
                    self.service.delete_slot("acc2","acc2", **options)
                self.assertEqual(logout.call_count, int(target == self.b and options.get("auto_logout", False)))
        self.assertTrue(nested.is_dir())
        self.assertEqual(self.state.pref.read_text(),"acc2\n")

    def test_swap_and_copy_only_credentials(self):
        primary, source = self.a / "auth.json", self.b / "auth.json"
        original, incoming = bytes(range(256)), b"\x00\xff\xfe"
        primary.write_bytes(original)
        source.write_bytes(incoming)
        others = {}
        for home in (self.a, self.b):
            home.chmod(0o755)
            for name in ("config.toml", "plugins", "mcp_servers", "projects", "sessions",
                         ".codex-global-state.json"):
                path = home / name
                path.write_text(home.name)
                others[path] = path.stat().st_ino
        self.service.activate_default("acc2")
        self.assertTrue(primary.read_bytes() == incoming and source.read_bytes() == original)
        folder = self.paths.manager / "auth-backups"
        backup, = folder.iterdir()
        self.assertTrue(backup.read_bytes() == original)
        for path in (self.a, self.b, folder.parent, folder):
            self.assertEqual(path.stat().st_mode & 0o777, 0o700)
        for path in (primary, source, backup):
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        before = source.stat()
        for _ in range(11):
            self.service.activate_default("acc2", "copy")
        self.assertEqual(len(list(folder.iterdir())), 10)
        self.assertFalse(backup.exists())
        self.assertTrue(primary.read_bytes() == source.read_bytes() == original)
        self.assertTrue(os.path.samestat(before, source.stat()))
        self.assertEqual(before.st_mtime_ns, source.stat().st_mtime_ns)
        for path, inode in others.items():
            self.assertEqual(path.stat().st_ino, inode)
            self.assertEqual(path.read_text(), path.parent.name)

    def test_swap_logged_out_and_failed_unlink(self):
        primary, source = self.a / "auth.json", self.b / "auth.json"
        source.write_bytes(b"fixture")
        unlink = os.unlink

        def fail_source(name, *, dir_fd):
            if name == "auth.json" and os.path.samestat(os.fstat(dir_fd), self.b.stat()):
                raise OSError()
            unlink(name, dir_fd=dir_fd)

        with patch("os.unlink", side_effect=fail_source), self.assertRaises(OSError):
            self.service.activate_default("acc2")
        self.assertTrue(source.exists())
        self.assertFalse(primary.exists())
        self.service.activate_default("acc2")
        self.assertTrue(primary.read_bytes() == b"fixture")
        self.assertEqual(primary.stat().st_mode & 0o777, 0o600)
        self.assertFalse(source.exists())
        self.assertFalse((self.paths.manager / "auth-backups").exists())

    def test_rollback_on_second_replace(self):
        primary, source = self.a / "auth.json", self.b / "auth.json"
        primary.write_bytes(b"first")
        source.write_bytes(b"second")
        replace = os.replace

        def fail_source(src, dst, **kwargs):
            if os.path.samestat(os.fstat(kwargs["dst_dir_fd"]), self.b.stat()):
                raise OSError()
            replace(src, dst, **kwargs)

        with patch("os.replace", side_effect=fail_source), self.assertRaises(OSError):
            self.service.activate_default("acc2")
        self.assertTrue(primary.read_bytes() == b"first" and source.read_bytes() == b"second")
        self.assertEqual(list(self.a.iterdir()), [primary])
        self.assertEqual(list(self.b.iterdir()), [source])

    def test_switch_waits_for_probes_and_dispatch_lock(self):
        svc = self.service
        (self.b / "auth.json").touch()
        for slot in ("acc1", "acc2"):
            release = threading.Event()
            with patch.object(svc, "_probe", side_effect=lambda _: release.wait(3)), \
                    ThreadPoolExecutor(max_workers=1) as pool:
                item = next(s for s in svc.state.inventory()["slots"] if s["slot"] == slot)
                probe = svc._future(item, True)
                future = pool.submit(svc.activate_default, "acc2", "copy")
                with self.assertRaises(TimeoutError):
                    future.result(timeout=.08)
                release.set()
                self.assertTrue(probe.result())
                self.assertTrue(future.result(timeout=2)["ok"])
                self.assertNotIn(slot, svc.cache)
        with ThreadPoolExecutor(max_workers=1) as pool:
            with self.state.locked():
                future = pool.submit(svc.activate_default, "acc2")
                with self.assertRaises(TimeoutError):
                    future.result(timeout=.08)
                (self.state.leases / f"acc1@{os.getpid()}.live.lease").touch()
            with self.assertRaises(Conflict):
                future.result(timeout=2)

    def test_switch_rejects_directory_change_during_staging(self):
        primary, source = self.a / "auth.json", self.b / "auth.json"
        primary.write_bytes(b"first")
        source.write_bytes(b"second")
        saved = self.home / "moved"
        fsync = os.fsync

        def redirect(fd):
            fsync(fd)
            if not saved.exists():
                self.b.rename(saved)
                self.b.symlink_to(self.c)

        with patch("os.fsync", side_effect=redirect), self.assertRaises(Forbidden):
            self.service.activate_default("acc2")
        self.assertTrue(primary.read_bytes() == b"first")
        self.assertTrue((saved / "auth.json").read_bytes() == b"second")
        self.assertFalse(list(self.c.iterdir()))
        self.assertEqual(list(saved.iterdir()), [saved / "auth.json"])

    def test_swap_preserves_new_login_between_replaces(self):
        primary, source = self.a / "auth.json", self.b / "auth.json"
        primary.write_bytes(b"original")
        source.write_bytes(b"incoming")
        replacement = self.b / "replacement"
        replacement.write_bytes(b"new login")
        replace = os.replace

        def concurrent_login(src, dst, **kwargs):
            replace(src, dst, **kwargs)
            if replacement.exists():
                replace(replacement, source)

        with patch("os.replace", side_effect=concurrent_login), self.assertRaises(Forbidden):
            self.service.activate_default("acc2")
        self.assertTrue(primary.read_bytes() == b"original")
        self.assertTrue(source.read_bytes() == b"new login")
