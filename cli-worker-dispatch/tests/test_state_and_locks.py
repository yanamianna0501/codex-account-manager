from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import threading
import time
import unittest
from unittest.mock import Mock, patch

from scripts.dispatch_lib import (
    AllCoolingError, LockContendedError, PoolExhaustedError, StateError, UsageError,
    codex_cli, discovery, locks, paths, state,
)
from scripts.dispatch_lib.diagnostics import DiagnosticResult
from scripts.dispatch_lib.discovery import discover_slots, set_slot_disabled, slot_home
from scripts.dispatch_lib.paths import (
    DispatchPaths, atomic_write_bytes, atomic_write_text, canonical_dir_identity,
    ensure_private_dir, paths_refer_to_same_target,
)

SOFT = DiagnosticResult("soft_quota", "usage_limit")
HARD = DiagnosticResult("hard_auth", "unauthorized", http_status=401)
YES = codex_cli.LoginStatus(True, "Logged in")
NO = codex_cli.LoginStatus(False, "Not logged in")


class Fixture(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.p = DispatchPaths({"HOME": str(self.home),
                                "CLI_WORKER_DISPATCH_WLOCK_DIR": str(self.home / "locks")})
        self.probe = Mock(return_value=YES)

    def slots(self, *names):
        for name in names or ("acc1", "acc2", "acc3"):
            slot_home(self.home, name).mkdir()
        return discover_slots(self.p)

    def select(self, **kwargs):
        plan = state.select_and_acquire_lease(self.p, probe=self.probe, **kwargs)
        self.addCleanup(plan.lease.close)
        return plan


class PathTests(Fixture):
    def test_layout(self):
        self.assertEqual(self.p.state_dir, self.home / ".cache/cli-worker-dispatch")
        self.assertEqual(self.p.config_dir, self.home / ".config/cli-worker-dispatch")
        self.assertEqual(self.p.wlock_dir, self.home / "locks")
        p = DispatchPaths(dict(HOME="/h", XDG_CACHE_HOME="/x", XDG_CONFIG_HOME="/y"))
        self.assertEqual(p.state_lock_file, Path("/x/cli-worker-dispatch/state.flock"))
        self.assertEqual(p.disabled_lock_file, Path("/y/cli-worker-dispatch/.disabled.lock"))
        self.assertEqual(p.wlock_dir, Path(f"/tmp/.cli-worker-dispatch-wlocks-{os.getuid()}"))

    def test_private_dir_repair_and_verify(self):
        d = self.home / "state"
        d.mkdir()
        d.chmod(0o755)
        with patch.object(os, "fchmod"):
            with self.assertRaises(StateError):
                ensure_private_dir(d)
        ensure_private_dir(d)
        self.assertEqual(stat.S_IMODE(d.stat().st_mode), 0o700)
        with patch.object(os, "getuid", return_value=os.getuid() + 1):
            with self.assertRaises(StateError):
                ensure_private_dir(d)

    def test_reject_symlinks_and_directories(self):
        link = self.home / "link"
        link.symlink_to(self.home / "absent")
        with self.assertRaises(StateError):
            ensure_private_dir(link)
        for dest in (link, self.home):
            with self.assertRaises(StateError):
                atomic_write_text(dest, "unsafe")
        self.assertTrue(link.is_symlink())

    def test_atomic_replace_and_permissions(self):
        dest = self.home / "file"
        dest.write_text("before")
        with dest.open() as old:
            atomic_write_bytes(dest, b"after")
            self.assertEqual(old.read(), "before")
        self.assertEqual(dest.read_bytes(), b"after")
        self.assertEqual(stat.S_IMODE(dest.stat().st_mode), 0o600)

    def test_atomic_failures_leave_no_staging_files(self):
        dest = self.home / "file"
        dest.write_text("before")
        for op in ("fsync", "replace", "fchmod"):
            with self.subTest(op=op), patch.object(os, op, side_effect=OSError):
                with self.assertRaises(OSError):
                    atomic_write_text(dest, "after")
                self.assertEqual(list(self.home.iterdir()), [dest])
                self.assertEqual(dest.read_text(), "before")
        with patch.object(os, "fsync", side_effect=[None, OSError]):
            atomic_write_text(dest, "ok")
        self.assertEqual(dest.read_text(), "ok")

    def test_identity_and_target_equivalence(self):
        alias = self.home / "alias"
        alias.symlink_to(self.home)
        info = self.home.stat()
        key = hashlib.sha256(f"{info.st_dev}:{info.st_ino}".encode()).hexdigest()[:20]
        self.assertEqual(canonical_dir_identity(alias), (self.home, "id_" + key))
        a, b = self.home / "One", alias / "one"
        self.assertTrue(paths_refer_to_same_target(a, alias / "One"))
        with patch.object(paths, "_case_sensitive", return_value=False):
            self.assertTrue(paths_refer_to_same_target(a, b))
        with patch.object(paths, "_case_sensitive", return_value=True):
            self.assertFalse(paths_refer_to_same_target(a, b))
        expected = paths_refer_to_same_target(a, b)
        a.touch()
        self.assertEqual(expected, b.exists())
        os.link(a, self.home / "hard")
        self.assertTrue(paths_refer_to_same_target(a, self.home / "hard"))

    def test_lock_validation_and_deadline(self):
        lock = self.p.state_lock_file
        with state.bounded_flock(lock):
            with self.assertRaises(LockContendedError):
                with state.bounded_flock(lock, 0.01):
                    self.fail()
        lock.unlink()
        lock.symlink_to("absent")
        with self.assertRaises(StateError):
            with state.bounded_flock(lock):
                self.fail()


class DiscoveryTests(Fixture):
    def test_slot_and_alias_precedence_and_display_identity(self):
        _, primary = self.slots("acc3", "acc1")
        slot_home(self.home, "alias").symlink_to(primary.home)
        index = self.p.manager_slot_names_file
        self.assertEqual(index, self.home / ".cache/codex-account-manager/slot_account_names.json")
        index.parent.mkdir(parents=True)
        names = {"acc1": {"accountName": "团队 A"}, "alias": {"accountName": "团队 A"}}
        for ref in ("acc1", "alias", "团队 A"):
            names["acc3"] = {"accountName": ref}
            index.write_text(json.dumps({"schemaVersion": 1, "slots": names}))
            if ref == "团队 A":
                with self.assertRaisesRegex(UsageError, "ambiguous.*acc1, acc3"):
                    discovery.resolve_account_ref(self.p, ref)
            else:
                for key in (ref, "团队 A"):
                    self.assertEqual(discovery.resolve_account_ref(self.p, key).identity, primary.identity)

    def test_unusable_name_index_is_ignored(self):
        self.slots("acc1")
        index = self.p.manager_slot_names_file
        index.parent.mkdir(parents=True)
        slots = {"acc1": {"accountName": "team"}}
        valid = json.dumps({"schemaVersion": 1, "slots": slots})

        def check_missing():
            with self.assertRaisesRegex(UsageError, "slot directory does not exist"):
                discovery.resolve_account_ref(self.p, "team")

        check_missing()
        for data in ("{", "[]", json.dumps(dict(schemaVersion=2, slots=slots)),
                     json.dumps(dict(schemaVersion=True, slots=slots)),
                     json.dumps(dict(schemaVersion=1, slots=slots, invalid=float("nan"))),
                     '{"schemaVersion":1,"slots":[]}', valid + " " * (256 * 1024)):
            index.write_text(data)
            check_missing()
        source = index.rename(index.with_name("source"))
        source.write_text(valid)
        index.symlink_to(source)
        check_missing()
        index.unlink()
        os.mkfifo(index)
        check_missing()
        index.unlink()
        index.mkdir()
        check_missing()

    def test_reference_validation(self):
        for ref in (" ", "auto", "ENABLE", "name\n", "a\x00b", "a\x7fb", "a" * 65):
            with self.subTest(ref=ref), self.assertRaises(UsageError):
                discovery.validate_account_ref(ref)

    def test_names(self):
        for bad in ("", ".", "..", "../a", "a/b", "-a", "_a", "a b", "a\n", "Ｍ", "a"*65,
                    "auto", "enable", "disable", "list", "status", "cleanup", "help", "all",
                    "default", "validate", "show", "explain"):
            with self.subTest(bad=bad), self.assertRaises(UsageError):
                discovery.validate_slot_name(bad)
        for good in ("a", "Z-0._", "9"*64):
            self.assertTrue(discovery.valid_slot_name(good))

    def test_priority_and_single_stat(self):
        self.slots("acc2", "acc3", "acc1", "extra", "alpha", "beta")
        ensure_private_dir(self.p.state_dir)
        ensure_private_dir(self.p.config_dir)
        self.p.priority_file.write_text("beta # comment\nacc2")
        self.p.preferred_slot_file.write_text("extra\n")
        with patch.object(os, "stat", wraps=os.stat) as observed:
            slots = discover_slots(self.p)
        self.assertEqual([s.name for s in slots], ["extra", "beta", "acc2", "acc3", "acc1", "alpha"])
        for slot in slots:
            self.assertEqual(sum(Path(c.args[0]) == slot.home for c in observed.call_args_list), 1)
        self.p.env["CODEX_PRIORITY"] = "acc1,alpha\tacc3"
        self.assertEqual([s.name for s in discover_slots(self.p)],
                         ["extra", "acc1", "alpha", "acc3", "acc2", "beta"])

    def test_metadata_allowlist(self):
        slot, = self.slots("acc1")
        path = slot.home / "config.toml"
        path.write_text("""model = 'test-model' # comment
model_reasoning_effort = "persistent"
service_tier = "priority"
model_provider = 'chatgpt-http'
unrelated = "private"
[profile]
model = "other"
""")
        expected = dict(model="test-model", model_reasoning_effort="persistent",
                        service_tier="priority", model_provider="chatgpt-http")
        self.assertEqual(discover_slots(self.p)[0].metadata, expected)
        with patch.object(discovery, "tomllib", None):
            self.assertEqual(discover_slots(self.p)[0].metadata, expected)
        path.unlink()
        path.symlink_to("missing")
        self.assertEqual(discover_slots(self.p)[0].metadata, {})

    def test_alias_disabled_file_env_and_enable(self):
        first, *rest = self.slots()
        slot_home(self.home, "alias").symlink_to(first.home)
        self.assertEqual(len(discover_slots(self.p)), 3)
        ensure_private_dir(self.p.config_dir)
        self.p.disabled_file.write_bytes(b"# keep\r\nalias # disabled\r\n")
        self.p.env["CODEX_DISABLED"] = "acc2, missing"
        self.assertEqual(discover_slots(self.p), [rest[0]])
        self.assertFalse(set_slot_disabled(self.p, "acc3", False))
        self.assertEqual(self.p.disabled_file.read_bytes(), b"# keep\r\n")
        self.assertTrue(set_slot_disabled(self.p, "alias"))
        self.assertEqual(self.p.disabled_file.read_bytes(), b"# keep\r\nacc3\n")
        self.assertEqual(stat.S_IMODE(self.p.disabled_file.stat().st_mode), 0o600)
        self.p.env["CODEX_PRIORITY"] = "alias"
        self.assertEqual([s.name for s in discover_slots(self.p)], ["acc1"])
        self.assertTrue(set_slot_disabled(self.p, "acc2", False))

    def test_disabled_symlink_and_invalid_input(self):
        self.slots()
        ensure_private_dir(self.p.config_dir)
        target = self.home / "blocked"
        target.write_text("acc1")
        self.p.disabled_file.symlink_to(target)
        self.assertEqual(len(discover_slots(self.p)), 3)
        with self.assertRaises(StateError):
            set_slot_disabled(self.p, "acc1", False)
        self.p.disabled_file.unlink()
        self.p.disabled_file.write_text("ac c1")
        with self.assertRaises(UsageError):
            discover_slots(self.p)

    def test_disabled_alias_created_after_snapshot(self):
        slot, = self.slots("acc1")
        slot_home(self.home, "later").symlink_to(slot.home)
        self.p.env["CODEX_DISABLED"] = "later"
        with self.assertRaises(PoolExhaustedError):
            self.select(slots=[slot])
        self.probe.assert_not_called()
        with self.assertRaises(UsageError):
            state.acquire_lease(self.p, slot)

    def test_cross_cache_mutex(self):
        self.slots()
        other = DispatchPaths(dict(self.p.env, XDG_CACHE_HOME=str(self.home / "other")))
        with state.bounded_flock(self.p.disabled_lock_file):
            with self.assertRaises(LockContendedError):
                set_slot_disabled(other, "acc1", timeout=0)
        with ThreadPoolExecutor(2) as pool:
            a = pool.submit(set_slot_disabled, self.p, "acc1")
            b = pool.submit(set_slot_disabled, other, "acc2")
            self.assertTrue(a.result() and b.result())
        self.assertEqual(discovery.load_disabled(self.p), {"acc1", "acc2"})

    def test_lock_timeout_leaves_configuration_unchanged(self):
        self.slots()
        with state.bounded_flock(self.p.state_lock_file):
            with self.assertRaises(LockContendedError):
                set_slot_disabled(self.p, "acc1", timeout=0)
        self.assertFalse(self.p.disabled_file.exists())


class CooldownTests(Fixture):
    def test_coexisting_legacy_and_current(self):
        slot, = self.slots("acc1")
        old = state.record_cooldown(self.p, slot, HARD, 0)
        legacy = self.p.cooldown_dir / slot.name
        legacy.write_text(f"{old.until - 300}\n{old.recorded_at - 1}\n")
        self.assertEqual(state.read_cooldown(self.p, slot), old)
        state.record_cooldown(self.p, slot, SOFT, 0)
        self.assertFalse(legacy.exists())
        self.assertEqual(state.read_cooldown(self.p, slot).until, old.until)

    def test_legacy_and_alias_migration(self):
        slot, = self.slots("acc1")
        slot_home(self.home, "alias").symlink_to(slot.home)
        slot, = discover_slots(self.p)
        ensure_private_dir(self.p.cooldown_dir)
        old = self.p.cooldown_dir / "alias"
        expiry = int(time.time()) + 50000
        old.write_text(f"{expiry}\n100\n")
        self.assertEqual(state.read_cooldown(self.p, slot).schema_version, 1)
        record = state.record_cooldown(self.p, slot, SOFT, 0)
        self.assertEqual(record.until, expiry)
        self.assertFalse(old.exists())
        path = self.p.cooldown_dir / (slot.identity + ".json")
        raw = json.loads(path.read_text())
        self.assertEqual(raw["schema_version"], 2)
        self.assertEqual(set(raw), {"schema_version", "identity", "slot", "until", "recorded_at",
                                    "recorded_ns", "generation", "category", "reason", "scope", "retry_source"})
        self.p.env["CODEX_PRIORITY"] = "alias"
        self.assertEqual(state.read_cooldown(self.p, discover_slots(self.p)[0]), record)

    def test_reset_race(self):
        slot, = self.slots("acc1")
        for generation, reset in enumerate((lambda: state.prioritize_slot(self.p, slot),
                                             lambda: set_slot_disabled(self.p, slot.name, False),
                                             lambda: state.account_auto(self.p))):
            plan = self.select()
            self.assertEqual(plan.generation, generation)
            state.record_cooldown(self.p, slot, HARD, generation)
            reset()
            self.assertEqual(state.reset_generation(self.p), generation + 1)
            self.assertIsNone(state.record_cooldown(self.p, slot, HARD, generation))
            self.assertIsNone(state.read_cooldown(self.p, slot))
        self.assertFalse(self.p.preferred_slot_file.exists())

    def test_same_second_and_longer_deadline(self):
        slot, = self.slots("acc1")
        ns = int(time.time()) * 10**9
        old = state.record_cooldown(self.p, slot, HARD, 0, recorded_ns=ns+1)
        self.assertEqual(old.until - old.recorded_at, 86400)
        item = state.record_cooldown(self.p, slot, SOFT, 0, recorded_ns=ns+5)
        self.assertEqual(item.until, old.until)
        self.assertEqual(item.recorded_ns, ns+5)
        for start in (ns, ns+4, ns+5):
            self.assertFalse(state.clear_cooldown_if_older(self.p, slot, start, 0))
        self.assertTrue(state.clear_cooldown_if_older(self.p, slot, ns+6, 0))
        self.assertIsNone(state.read_cooldown(self.p, slot))

    def test_disabled_preference_and_explicit_time(self):
        slot, = self.slots("acc1")
        state.prioritize_slot(self.p, slot)
        expiry = int(time.time()) + 1200
        d = DiagnosticResult("soft_quota", "usage_limit", explicit_retry_until=expiry, retry_source="epoch")
        self.assertEqual(state.record_cooldown(self.p, slot, d, 1).until, expiry)
        set_slot_disabled(self.p, slot.name)
        self.assertFalse(self.p.preferred_slot_file.exists())
        with self.assertRaises(UsageError):
            state.prioritize_slot(self.p, slot)
        set_slot_disabled(self.p, slot.name, False)
        self.assertIsNone(state.read_cooldown(self.p, slot))

    def test_no_cooldown_for_transient_or_nonretryable(self):
        slot, = self.slots("acc1")
        for category in ("non_retryable", "transient_server", "unknown"):
            self.assertIsNone(state.record_cooldown(self.p, slot, DiagnosticResult(category), 0))
        self.assertFalse(self.p.cooldown_dir.exists())


class LeaseTests(Fixture):
    def test_descriptor_liveness_and_stale_cleanup(self):
        slots = self.slots()
        with patch.object(subprocess, "run", side_effect=AssertionError("unexpected ps")):
            plan = self.select()
            lease = plan.lease
            self.assertFalse(os.get_inheritable(lease.fd))
            meta = json.loads(lease.path.read_text())
            self.assertEqual(meta["identity"], plan.slot.identity)
            self.assertEqual(meta["pid"], os.getpid())
            self.assertEqual(state.scan_leases(self.p, slots)[plan.slot.identity], 1)
            os.close(lease.fd)
            lease.fd = -1
            self.assertFalse(state.scan_leases(self.p, slots))
            self.assertTrue(lease.path.exists())
            self.select()
            self.assertFalse(lease.path.exists())

    def test_legacy_pid_signature_and_ps_failure(self):
        slot, = self.slots("acc1")
        d = ensure_private_dir(self.p.lease_dir)
        a = d / f"acc1@{os.getpid()}.nonce.lease"
        b = d / "acc1.lease"
        a.write_text("test sig\n")
        b.write_text(f"{os.getpid()}\ttest sig\n")
        for failure in (OSError(), subprocess.TimeoutExpired("ps", 2)):
            with patch.object(subprocess, "run", side_effect=failure):
                self.assertEqual(state.scan_leases(self.p, [slot])[slot.identity], 2)
        result = subprocess.CompletedProcess([], 0, stdout="  test   sig\n")
        with patch.object(subprocess, "run", return_value=result) as ps:
            self.assertEqual(state.scan_leases(self.p, [slot])[slot.identity], 2)
            env = ps.call_args.kwargs["env"]
            self.assertEqual((env["LC_ALL"], env["TZ"]), ("C", "UTC"))
            result.returncode = 1
            self.assertEqual(state.scan_leases(self.p, [slot])[slot.identity], 2)
            result.returncode, result.stdout = 0, "other"
            with state.bounded_flock(self.p.state_lock_file):
                self.assertFalse(state.scan_leases(self.p, [slot], cleanup=True))
            self.assertFalse(a.exists() or b.exists())

    def test_quarantine_malformed_pid(self):
        slots = self.slots()
        d = ensure_private_dir(self.p.lease_dir)
        invalid = ("-1", "0", "4194305", "１２", "bad", "9"*100)
        for pid in invalid:
            (d / f"acc1@{pid}.n.lease").write_text("sig")
        (d / "acc2.lease").write_text("-1\tsig")
        with patch.object(os, "kill") as kill, patch.object(subprocess, "run") as ps:
            self.select()
            ps.assert_not_called()
            kill.assert_not_called()
        self.assertEqual(len(list(d.glob(".invalid-*"))), len(invalid) + 1)

    def test_concurrent_selection_and_no_spread(self):
        self.slots()
        barrier = threading.Barrier(2)

        def probe(*args, **kwargs):
            if args[1].name == ".codex-acc3":
                barrier.wait(timeout=5)
            return YES

        self.probe.side_effect = probe
        with ThreadPoolExecutor(2) as pool:
            plans = list(pool.map(lambda _: self.select(), range(2)))
        self.assertEqual({p.slot.name for p in plans}, {"acc1", "acc3"})
        self.assertEqual(self.select(no_spread=True).slot.name, "acc3")
        self.assertEqual(self.select().slot.name, "acc2")


class RoutingTests(Fixture):
    def test_priority_change_during_probe(self):
        _, second, _ = self.slots()

        def probe(*args, **kwargs):
            if self.probe.call_count == 1:
                state.prioritize_slot(self.p, second)
            return YES

        self.probe.side_effect = probe
        plan = self.select()
        self.assertEqual(plan.slot, second)
        self.assertEqual(plan.generation, 1)
        self.assertEqual(self.probe.call_count, 2)

    def test_read_only_and_lazy(self):
        self.slots()
        self.probe.side_effect = [NO, YES]
        plan = state.select_routing_plan(self.p, probe=self.probe)
        self.assertEqual(plan.slot.name, "acc1")
        self.assertIsNone(plan.lease)
        self.assertEqual(self.probe.call_count, 2)
        self.assertFalse(self.p.state_dir.exists())
        self.assertFalse(self.p.config_dir.exists())

    def test_cooling_and_fail_fast(self):
        a, b, c = self.slots()
        for slot in (a, c):
            state.record_cooldown(self.p, slot, HARD, 0)
        earliest = state.record_cooldown(self.p, b, SOFT, 0)
        with self.assertRaises(AllCoolingError) as ctx:
            self.select(fail_fast_cooling=True)
        self.assertEqual(ctx.exception.exit_code, 75)
        self.assertEqual(ctx.exception.until, earliest.until)
        self.assertEqual(self.select().slot, b)
        with self.assertRaises(PoolExhaustedError):
            self.select(excluded={"acc1", "acc2", a.identity})

    def test_model_specific_scope(self):
        a, b, _ = self.slots()
        state.record_cooldown(self.p, a, DiagnosticResult("soft_quota", "usage_limit", "model:test"), 0)
        self.assertEqual(self.select(model="test").slot, b)
        self.assertEqual(self.select(model="other").slot, a)

    def test_one_scan_and_probe_outside_mutex(self):
        slots = self.slots()
        ensure_private_dir(self.p.lease_dir)

        def probe(*args, **kwargs):
            with state.bounded_flock(self.p.state_lock_file, timeout=0):
                return YES

        self.probe.side_effect = probe
        with patch.object(state, "scan_leases", wraps=state.scan_leases) as scan:
            self.select(slots=slots)
            self.assertEqual(scan.call_count, 1)
        self.probe.assert_called_once_with("codex", slots[0].home, timeout=10.0)

    def test_ttl_refresh_and_auth_invalidation(self):
        slot, = self.slots("acc1")
        with patch.object(time, "time", return_value=100):
            self.select()
        with patch.object(time, "time", return_value=159):
            self.select()
            self.assertEqual(self.probe.call_count, 1)
        with patch.object(time, "time", return_value=160):
            self.select()
            self.assertEqual(self.probe.call_count, 2)
            state.probe_logins(self.p, [slot], refresh=True, probe=self.probe)
            self.assertEqual(self.probe.call_count, 3)
            state.record_cooldown(self.p, slot, HARD, 0)
            self.assertIsNone(state.probe_logins(self.p, [slot], fast=True)[slot.identity])
            self.select()
            set_slot_disabled(self.p, slot.name, False)
            self.assertIsNone(state.probe_logins(self.p, [slot], fast=True)[slot.identity])
            self.p.env["CODEX_LOGIN_CACHE_TTL"] = "0"
            self.select()
            self.select()
            self.assertEqual(self.probe.call_count, 6)

    def test_doctor_bounded_concurrency(self):
        slots = self.slots(*(f"acct{i}" for i in range(8)))
        barrier = threading.Barrier(2)
        threads = set()

        def probe(*args, **kwargs):
            threads.add(threading.get_ident())
            barrier.wait(timeout=5)
            return YES

        results = state.probe_logins(self.p, slots, jobs=2, probe=probe)
        self.assertEqual(len(threads), 2)
        self.assertEqual(len(results), 8)
        self.assertTrue(all(item.logged_in for item in results.values()))
        self.assertEqual(state.probe_logins(self.p, slots, fast=True), results)


class CodexTests(Fixture):
    def test_fresh_argv(self):
        schema = self.home / "schema"
        schema.write_text("{}")
        argv = codex_cli.build_codex_argv(mode="write", cwd=self.home, web_search="live",
                                          model="example", profile="dev", effort="persistent",
                                          network=True, is_json=True, ephemeral=True,
                                          add_dirs=["a", "b"], images=["1", "2"], output_schema=schema)
        self.assertEqual(argv[:5], ["codex", "-a", "never", "-s", "workspace-write"])
        self.assertLess(argv.index("--search"), argv.index("exec"))
        self.assertIn('model_reasoning_effort="persistent"', argv)
        self.assertIn("sandbox_workspace_write.network_access=true", argv)
        self.assertEqual(argv.count("-i"), 2)
        self.assertEqual(argv.count("--add-dir"), 2)
        self.assertEqual(argv[argv.index("--color")+1], "never")
        self.assertEqual(argv[-2:], ["--", "-"])
        for mode in ("indexed", "cached", "disabled"):
            self.assertIn(f'web_search="{mode}"', codex_cli.build_codex_argv(web_search=mode))

    def test_resume_fork(self):
        for opts, command, tail in (
            (dict(resume="last", resume_all=True), "resume", ["--", "-"]),
            (dict(resume="name"), "resume", ["--", "name", "-"]),
            (dict(resume_id="last"), "resume", ["--", "last", "-"]),
            (dict(fork="id"), "fork", ["--", "id", "-"]),
        ):
            argv = codex_cli.build_codex_argv(web_search="live", **opts)
            self.assertEqual(argv[argv.index("exec")+1], command)
            self.assertNotIn("--color", argv)
            self.assertEqual("--all" in argv, bool(opts.get("resume_all")))
            self.assertEqual("--last" in argv, opts.get("resume") == "last")
            self.assertEqual(argv[-len(tail):], tail)

    def test_argv_rejections(self):
        bad = self.home / "schema"
        bad.write_text('{"bad": NaN}')
        for opts in (dict(add_dirs=["x"]), dict(network=True), dict(effort="wrong"),
                     dict(mode="write", add_dirs=["x"], resume="abc"), dict(output_schema=bad),
                     dict(mode="worktree", ephemeral=True), dict(mode="worktree", resume="last"),
                     dict(resume="name", fork="id"), dict(resume_all=True), dict(web_search="no")):
            with self.subTest(opts=opts), self.assertRaises(UsageError):
                codex_cli.build_codex_argv(**opts)

    def test_sanitized_probe(self):
        for rc, raw, expected in (
            (0, "WARNING: first\nWARNING: second\nLogged in using ChatGPT", YES),
            (0, "Logged in using an API key - private", YES), (1, "Not logged in", NO),
            (1, "Logged in using ChatGPT", (False, "Probe error")),
            (0, "random private output", (False, "Probe error")),
        ):
            proc = subprocess.CompletedProcess([], rc, "", raw)
            with patch.object(subprocess, "run", return_value=proc):
                self.assertEqual(codex_cli.probe_login_status("codex", self.home), expected)
        with patch.object(subprocess, "run", side_effect=subprocess.TimeoutExpired("codex", 1)):
            self.assertEqual(codex_cli.probe_login_status("codex", self.home), (False, "Probe timeout"))

    def test_catalog_cache_and_config(self):
        def run(argv, *args):
            if "--version" in argv:
                return subprocess.CompletedProcess(argv, 0, "codex-cli 0.177.3\n", "")
            if "--strict-config" in argv:
                return subprocess.CompletedProcess(argv, 1, "", "No prompt provided via stdin.\n")
            return subprocess.CompletedProcess(argv, 0, '{"models": []}', "")
        with patch.object(codex_cli, "_run", side_effect=run) as command:
            self.assertEqual(codex_cli.load_bundled_models(self.p), {"models": []})
            self.assertEqual(codex_cli.load_bundled_models(self.p), {"models": []})
            self.assertEqual(command.call_count, 3)
            self.assertTrue(codex_cli.validate_config("codex", self.home))
            self.assertEqual(codex_cli.doctor_json("codex", self.home), {"models": []})
            self.assertEqual(command.call_args.args[0], ["codex", "doctor", "--json"])


class WorkspaceLockTests(Fixture):
    def setUp(self):
        super().setUp()
        self.a, self.b = self.home / "a", self.home / "b"
        self.a.mkdir()
        self.b.mkdir()

    def lock(self, path, *extra, mode="write"):
        return locks.WorkspaceLocks(self.p, mode, path, extra)

    def test_write_locks_primary_and_additions(self):
        alias = self.home / "alias"
        alias.symlink_to(self.b)
        with self.lock(self.a, self.b, alias).acquire() as guard:
            self.assertEqual(len(guard.keys), 2)
            for root in (self.a, self.b, alias):
                with self.assertRaisesRegex(LockContendedError, "already active"):
                    with self.lock(root).acquire():
                        self.fail("contended")
            records = [json.loads(p.read_bytes()) for p in self.p.wlock_dir.glob("*.lock")
                       if p.stat().st_size]
            self.assertEqual(len(records), 2)
            for record in records:
                self.assertEqual(record["pid"], os.getpid())
                self.assertEqual(record["mode"], "write")
                self.assertEqual(record["cwd"], str(self.a))
                self.assertGreater(record["started_at"], 0)
        with self.lock(self.b, self.a).acquire():
            pass

    def test_worktree_only_locks_additions(self):
        with self.lock(self.a, self.b, mode="worktree").acquire():
            with self.lock(self.a).acquire():
                pass
            with self.assertRaises(LockContendedError):
                with self.lock(self.b).acquire():
                    pass

    def test_read_only_rejects_additions_and_creates_no_locks(self):
        with self.assertRaisesRegex(UsageError, "--add-dir"):
            self.lock(self.a, self.b, mode="ro")
        with self.lock(self.a, mode="ro").acquire():
            self.assertFalse(self.p.wlock_dir.exists())

    def test_overlap_within_invocation_and_across_workers(self):
        child = self.a / "child"
        child.mkdir()
        for a, b in [(self.a, child), (child, self.a)]:
            with self.assertRaisesRegex(UsageError, "overlapping"):
                self.lock(a, b)
            with self.lock(a).acquire(), self.assertRaises(LockContendedError):
                with self.lock(b).acquire():
                    pass

    def test_deterministic_order_and_partial_rollback(self):
        with patch.object(locks, "_lock", wraps=locks._lock) as acquire:
            with self.lock(self.a, self.b).acquire():
                pass
            first = [c.args[2] for c in acquire.call_args_list]
            acquire.reset_mock()
            with self.lock(self.b, self.a).acquire():
                pass
            self.assertEqual(first, sorted(first))
            self.assertEqual(first, [c.args[2] for c in acquire.call_args_list])
        with self.lock(self.b).acquire():
            with self.assertRaises(LockContendedError):
                with self.lock(self.a, self.b).acquire():
                    pass
            with self.lock(self.a).acquire():
                pass

    def test_replaced_workspace_after_stdin(self):
        guard = self.lock(self.a, self.b)
        self.b.rename(self.home / "previous")
        self.b.mkdir()
        with self.assertRaisesRegex(StateError, "replaced"):
            guard.verify_identities()

    def test_replacement_during_acquisition(self):
        guard = self.lock(self.a)
        original = locks._lock

        def swap(*args):
            original(*args)
            if args[3]:
                self.a.rename(self.home / "previous")
                self.a.mkdir()

        with patch.object(locks, "_lock", side_effect=swap), self.assertRaises(StateError):
            with guard.acquire():
                pass

    def test_isolated_lock_root_ownership_and_symlink(self):
        self.p.wlock_dir.symlink_to(self.b)
        with self.assertRaises(StateError):
            with self.lock(self.a).acquire():
                pass
        self.p.wlock_dir.unlink()
        self.p.wlock_dir.mkdir()
        with patch.object(os, "getuid", return_value=os.getuid() + 1), self.assertRaises(StateError):
            with self.lock(self.a).acquire():
                pass
