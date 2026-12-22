"""Exercise dispatch.sh using real subprocesses, locks and an isolated Codex mock."""

from __future__ import annotations

import calendar
import hashlib
import json
import os
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path

if os.name == "posix":
    import fcntl


SKILL_ROOT = Path(__file__).resolve().parents[1]
RUNNER = Path(os.environ.get("DISPATCH_TEST_RUNNER", SKILL_ROOT / "scripts" / "dispatch.sh")).resolve()
BASH = shutil.which("bash")
WAIT = 15
DEACTIVATED_WORKSPACE_ERROR = (
    "ERROR: unexpected status 402 Payment Required: Payment Required, "
    "url: https://chatgpt.com/backend-api/codex/responses, cf-ray: mock, "
    "auth error: 402, auth error code: deactivated_workspace\n"
)

MOCK_CODEX = Path(__file__).with_name("mock_codex.py").resolve()


@unittest.skipUnless(os.name == "posix" and BASH, "dispatch.sh requires Bash and POSIX locks")
class DispatchCase(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="dispatch-regression-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.bin = self.root / "bin"
        self.bin.mkdir()
        mock = self.bin / "codex"
        mock.symlink_to(MOCK_CODEX)
        (self.bin / "python3").symlink_to(sys.executable)
        self.workspace = self.root / "workspace"
        self.workspace.mkdir()
        self.tmpdir = self.root / "tmp"
        self.tmpdir.mkdir()
        self.env = self.make_env("primary")
        self.state = Path(self.env["XDG_CACHE_HOME"]) / "cli-worker-dispatch"
        self.config = Path(self.env["XDG_CONFIG_HOME"]) / "cli-worker-dispatch"
        self.disabled = self.config / "disabled"
        self.preferred = self.state / "preferred_codex_slot"
        self.cooldowns = self.state / "cooldowns"
        self.leases = self.state / "leases"
        self.processes = []
        self.addCleanup(self.clean_processes)

    def make_env(self, namespace="primary"):
        base = self.root / namespace
        for subdir in ("home", "cache", "config"):
            (base / subdir).mkdir(parents=True, exist_ok=True)
        return {
            "HOME": str(base / "home"),
            "XDG_CACHE_HOME": str(base / "cache"),
            "XDG_CONFIG_HOME": str(base / "config"),
            "PATH": os.pathsep.join((str(self.bin), str(Path(BASH).parent), os.defpath)),
            "TMPDIR": str(self.tmpdir),
            "MOCK_ROOT": str(self.root),
            "CLI_WORKER_DISPATCH_WLOCK_DIR": str(self.root / "locks"),
            "PYTHONDONTWRITEBYTECODE": "1",
            "LC_ALL": "C",
            "PYTHONUTF8": "1",
            "TZ": "UTC",
        }

    def add_slot(self, name, *, logged_in=True, env=None):
        home = Path((env or self.env)["HOME"])
        slot = home / (".codex" if name == "acc1" else f".codex-{name}")
        slot.mkdir()
        if logged_in:
            (slot / ".mock-logged-in").touch()
        return slot

    def launch(self, *args, request="request", scenarios=None, env=None, stdin=subprocess.DEVNULL, runner=RUNNER):
        (self.root / f"{request}.settings").write_text(json.dumps(scenarios or {}), encoding="utf-8")
        process = subprocess.Popen(
            [str(runner), *map(str, args)],
            cwd=self.workspace,
            env={**(env or self.env), "MOCK_REQUEST": request},
            stdin=stdin,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            start_new_session=True,
        )
        self.processes.append((request, process))
        return process

    def start_worker(self, *args, request="request", scenarios=None, env=None):
        return self.launch("codex", "--prompt", request, *args, request=request, scenarios=scenarios, env=env)

    def finish(self, process, expected=0):
        stdout, stderr = process.communicate(timeout=WAIT)
        self.assertEqual(process.returncode, expected, (stdout[:500], stderr[:500]))
        return stdout, stderr

    def clean_processes(self):
        for request, process in self.processes:
            if process.poll() is None:
                self.release(request)
                (self.root / f"{request}.login-release").touch()
                process.terminate()
            try:
                process.communicate(timeout=4)
            except subprocess.TimeoutExpired:
                process.kill()
                process.communicate(timeout=3)

    def calls(self, request="*", kind=None):
        records = (json.loads(path.read_text()) for path in self.root.glob(f"{request}.*.call.json"))
        return sorted((r for r in records if kind is None or r["kind"] == kind),
                      key=lambda r: r["time"])

    def records(self, request="*"):
        return self.calls(request, "worker")

    def probes(self, request="*"):
        return [r["slot"] for r in self.calls(request, "login")]

    def executed(self, request="request"):
        return [record["slot"] for record in self.records(request)]

    def wait_for(self, condition, process=None):
        deadline = time.monotonic() + WAIT
        while time.monotonic() < deadline:
            if value := condition():
                return value
            if process is not None and process.poll() is not None:
                if value := condition():
                    return value
                self.fail(f"dispatch exited before the expected event: {process.communicate()!r}")
            time.sleep(0.02)
        self.fail("timed out waiting for the expected mock event")

    def release(self, request):
        (self.root / f"{request}.release").touch()

    def assert_leases_released(self):
        self.assertFalse(list(self.leases.glob("*.lease")))

    def cooldown(self, slot):
        home = Path(self.env["HOME"]) / (".codex" if slot == "acc1" else ".codex-" + slot)
        info = home.stat()
        key = hashlib.sha256(f"{info.st_dev}:{info.st_ino}".encode()).hexdigest()[:20]
        record = json.loads((self.cooldowns / f"id_{key}.json").read_text())
        self.assertEqual(record["identity"], "id_" + key)
        self.assertEqual(record["schema_version"], 2)
        self.assertEqual(record["slot"], slot)
        return record

    def assert_cooldown_duration(self, slot, start, duration):
        record = self.cooldown(slot)
        expires, recorded = record["until"], record["recorded_at"]
        self.assertEqual(record["category"], "hard_auth" if duration == 86400 else "soft_quota")
        self.assertLessEqual(start, recorded)
        self.assertLessEqual(recorded, int(time.time()))
        self.assertEqual(expires, recorded + duration)

    def assert_default_cooldown(self, slot, start):
        self.assert_cooldown_duration(slot, start, 600)

    def assert_log(self, path, *attempts):
        log = path.read_text()
        blocks = re.split(r"(?m)^=== attempt ", log)
        self.assertEqual(len(blocks), len(attempts) + 1)
        def terminated(text):
            return text + "\n" if text and not text.endswith("\n") else text

        for i, (slot, code, stdout, stderr) in enumerate(attempts, 1):
            block = blocks[i]
            self.assertTrue(block.startswith(f"{i} | slot={slot} | started="))
            header, body = block.split("\n", 1)
            self.assertIn("mode=", header)
            streams, end = body.rsplit(f"=== end attempt {i} | ", 1)
            self.assertIn(f"exit_code={code} | classification=", end)
            self.assertIn("duration=", end)
            self.assertEqual(streams, f"[stdout]\n{terminated(stdout)}[stderr]\n{terminated(stderr)}")


class DispatchTests(DispatchCase):
    def test_slot_validation_and_empty_pool(self):
        for index, name in enumerate(("../escape", ".", "..", "-oops", "default", "bad name", "bad,slot")):
            with self.subTest(name=name):
                _, err = self.finish(self.start_worker("--account", name, request=f"invalid{index}"), 1)
                self.assertIn("expected one argument" if name == "-oops" else "invalid slot name", err)
        self.add_slot("acc3", logged_in=False)
        _, err = self.finish(self.start_worker(), 1)
        self.assertIn("no logged-in codex account slots", err)
        self.assertEqual(self.records(), [])

    def test_slot_discovery_priority_and_canonical_deduplication(self):
        primary = self.add_slot("acc1")
        self.add_slot("acc3")
        self.add_slot("lab.dev-7")
        self.add_slot("offline", logged_in=False)
        self.add_slot("default")
        (primary.parent / ".codex-alias").symlink_to(primary, target_is_directory=True)
        env = dict(self.env, CODEX_PRIORITY="missing,acc1\r\nalias lab.dev-7,acc1")
        out, _ = self.finish(self.launch("doctor", env=env))
        self.assertEqual(re.findall(r"^  - ([\w.-]+) \(", out, re.M), ["acc1", "lab.dev-7", "acc3", "offline"])
        self.assertIn("Not logged in", out)
        self.finish(self.start_worker("--account", "alias", env=env))
        self.assertEqual(self.executed(), ["acc1"])
        self.assert_leases_released()

    def test_config_priority_accepts_unterminated_last_line(self):
        self.add_slot("acc1")
        self.add_slot("acc3")
        self.add_slot("research")
        priority = Path(self.env["XDG_CONFIG_HOME"]) / "cli-worker-dispatch" / "priority"
        priority.parent.mkdir()
        priority.write_bytes(b"# fixture\r\nresearch")
        out, _ = self.finish(self.launch("doctor"))
        self.assertEqual(re.findall(r"^  - ([\w.-]+) \(", out, re.M), ["research", "acc3", "acc1"])

    def test_account_preference_and_explicit_home(self):
        self.add_slot("acc1")
        explicit = self.add_slot("research")
        self.finish(self.launch("account", "research"))
        self.finish(self.start_worker(request="preferred"))
        self.assertEqual(self.executed("preferred"), ["research"])
        self.finish(self.launch("account", "auto"))
        self.finish(self.start_worker(request="reset"))
        self.assertEqual(self.executed("reset"), ["acc1"])
        self.finish(self.start_worker("--home", explicit, request="explicit"))
        self.assertEqual(self.executed("explicit"), ["research"])

    def test_disable_and_enable_restore_auto_routing_and_clear_preference_and_cooldown(self):
        self.add_slot("acc1")
        acc3 = self.add_slot("acc3")
        self.finish(self.launch("account", "acc3"))
        self.assertEqual(self.preferred.read_text(), "acc3\n")
        self.config.mkdir()
        self.disabled.write_text("# keep this comment\n")
        self.disabled.chmod(0o644)
        with self.disabled.open() as old:
            out, _ = self.finish(self.launch("account", "disable", "acc3"))
            self.assertIn("disabled slot 'acc3'", out)
            self.assertEqual(old.read(), "# keep this comment\n")
        self.assertEqual(self.disabled.read_text(), "# keep this comment\nacc3\n")
        self.assertEqual(stat.S_IMODE(self.disabled.stat().st_mode), 0o600)
        self.assertFalse(self.preferred.exists())

        out, _ = self.finish(self.launch("doctor", request="doctor"))
        self.assertIn(f"  - acc3 ({acc3}): DISABLED [re-enable via: dispatch.sh account enable acc3]", out)
        self.assertLess(out.index("  - acc1 ("), out.index("  - acc3 ("))
        self.assertNotIn("acc3", self.probes("doctor"))
        message = "codex slot 'acc3' is disabled (re-enable via: dispatch.sh account enable acc3)"
        for args in (("account", "acc3"), ("codex", "--account", "acc3", "--prompt", "blocked"),
                     ("codex", "--account", "acc3", "--prompt", "blocked", "--dry-run")):
            with self.subTest(args=args):
                _, err = self.finish(self.launch(*args, request="blocked"), 1)
                self.assertIn(message, err)
        self.assertNotIn("acc3", self.probes("blocked"))
        self.assertEqual(self.executed("blocked"), [])

        self.finish(self.launch("account", "auto"))
        self.assertIn("acc3\n", self.disabled.read_text())
        self.finish(self.start_worker("--account", "auto", request="disabled"))
        self.assertEqual(self.executed("disabled"), ["acc1"])
        self.assertNotIn("acc3", self.probes("disabled"))

        now = int(time.time())
        self.cooldowns.mkdir(exist_ok=True)
        (self.cooldowns / "acc3").write_text(f"{now + 86400}\n{now}\n")
        with self.disabled.open() as old:
            out, _ = self.finish(self.launch("account", "enable", "acc3"))
            self.assertIn("enabled slot 'acc3'", out)
            self.assertIn("acc3\n", old.read())
        self.assertEqual(self.disabled.read_text(), "# keep this comment\n")
        self.assertEqual(stat.S_IMODE(self.disabled.stat().st_mode), 0o600)
        self.assertFalse(list(self.cooldowns.glob("*")))
        self.finish(self.start_worker(request="enabled"))
        self.assertEqual(self.executed("enabled"), ["acc3"])

    def test_disabled_file_and_environment_apply_together(self):
        for slot in ("acc1", "acc2", "acc3", "research"):
            self.add_slot(slot)
        self.config.mkdir()
        self.disabled.write_bytes(b" # fixture\r\n\tacc3 # expired workspace\r\nmissing")
        env = dict(self.env, CODEX_DISABLED="research,\r\n acc2\tacc3")
        self.finish(self.start_worker(request="configured", env=env))
        self.assertEqual(self.executed("configured"), ["acc1"])
        self.assertEqual(self.probes("configured"), ["acc1"])
        out, _ = self.finish(self.launch("account", env=env, request="doctor"))
        self.assertEqual(re.findall(r"^  - ([\w.-]+) \([^\n]+\): DISABLED", out, re.M),
                         ["acc3", "research", "acc2"])
        _, err = self.finish(self.start_worker("--account", "acc2", env=env, request="pinned"), 1)
        self.assertIn("codex slot 'acc2' is disabled", err)
        out, _ = self.finish(self.launch("account", "enable", "acc3", env=env))
        self.assertIn("still disabled by CODEX_DISABLED", out)
        self.assertEqual(self.disabled.read_bytes(), b" # fixture\r\nmissing")
        self.finish(self.start_worker(request="without-env"))
        self.assertEqual(self.executed("without-env"), ["acc3"])

    def test_disable_applies_to_aliases_in_both_directions(self):
        self.add_slot("acc1")
        acc3 = self.add_slot("acc3")
        (acc3.parent / ".codex-alias").symlink_to(acc3, target_is_directory=True)
        env = dict(self.env, CODEX_PRIORITY="alias,acc3")
        self.finish(self.launch("account", "alias", env=env))
        self.assertEqual(self.preferred.read_text(), "alias\n")
        self.finish(self.launch("account", "disable", "alias"))
        self.assertEqual(self.disabled.read_text(), "acc3\n")
        self.assertFalse(self.preferred.exists())
        self.finish(self.start_worker(env=env, request="skipped-alias"))
        self.assertEqual(self.executed("skipped-alias"), ["acc1"])
        self.assertNotIn("acc3", self.probes("skipped-alias"))
        _, err = self.finish(self.start_worker("--account", "alias", request="pinned-alias"), 1)
        self.assertIn("codex slot 'alias' is disabled", err)

        self.disabled.write_text("alias\n")
        self.finish(self.start_worker(request="skipped-canonical"))
        self.assertEqual(self.executed("skipped-canonical"), ["acc1"])
        now = int(time.time())
        self.cooldowns.mkdir(exist_ok=True)
        for name in ("alias", "acc3"):
            (self.cooldowns / name).write_text(f"{now + 86400}\n{now}\n")
        self.finish(self.launch("account", "enable", "acc3"))
        self.assertEqual(self.disabled.read_text(), "")
        self.assertEqual(list(self.cooldowns.iterdir()), [])
        self.finish(self.start_worker("--account", "alias", request="enabled-alias"))
        self.assertEqual(self.executed("enabled-alias"), ["acc3"])

    def test_symlinked_disabled_file_is_ignored_and_protected(self):
        self.add_slot("acc3")
        self.config.mkdir()
        target = self.root / "target"
        target.write_text("acc3\n")
        self.disabled.symlink_to(target)
        self.finish(self.start_worker())
        self.assertEqual(self.executed(), ["acc3"])
        for action in ("disable", "enable"):
            _, err = self.finish(self.launch("account", action, "acc3"), 1)
            self.assertIn("refusing symlink path", err)
        self.assertTrue(self.disabled.is_symlink())
        self.assertEqual(target.read_text(), "acc3\n")

    def test_disabled_slot_validation(self):
        self.add_slot("acc1")
        for action in ("disable", "enable"):
            _, err = self.finish(self.launch("account", action, "../escape"), 1)
            self.assertIn("invalid slot name", err)
        _, err = self.finish(self.start_worker(env=dict(self.env, CODEX_DISABLED="acc1,default")), 1)
        self.assertIn("invalid slot name 'default' in CODEX_DISABLED", err)
        self.config.mkdir()
        self.disabled.write_text("auto\n")
        _, err = self.finish(self.start_worker(), 1)
        self.assertIn(f"invalid slot name 'auto' in {self.disabled}", err)
        self.assertEqual(self.records(), [])

    def test_pst_midnight_and_noon_cooldowns_fail_over(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        pst = timezone(timedelta(hours=-8))
        tomorrow = datetime.now(pst) + timedelta(days=1)
        for hour, suffix in ((0, "AM"), (12, "PM")):
            with self.subTest(suffix=suffix):
                target = tomorrow.replace(hour=hour, minute=13, second=0, microsecond=0)
                retry = f"{calendar.month_abbr[target.month]} {target.day}, {target.year} 12:13 {suffix} PST"
                log = self.root / f"trace-{suffix}.log"
                scenarios = {
                    "acc3": {"stderr": f"ERROR: usage limit exceeded; try again at {retry}\n", "code": 23},
                    "acc1": {"stdout": "successful fallback\n"},
                }
                out, err = self.finish(self.start_worker("--log", log, request=suffix, scenarios=scenarios))
                self.assertEqual(self.executed(suffix), ["acc3", "acc1"])
                self.assertEqual(out, "successful fallback\n")
                self.assertIn("failing over", err)
                self.assertEqual(self.cooldown("acc3")["until"], int(target.timestamp()))
                self.assert_log(log, ("acc3", 23, "", scenarios["acc3"]["stderr"]), ("acc1", 0, out, ""))
                self.finish(self.launch("account", "auto"))
        self.assert_leases_released()

    def test_credits_without_timestamp_use_default_and_skip_cooling_slot(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        start = int(time.time())
        scenarios = {"acc3": {"stdout": '{"type":"error","message":"Out of credits"}\n', "code": 9}}
        self.finish(self.start_worker(scenarios=scenarios))
        self.assertEqual(self.executed(), ["acc3", "acc1"])
        self.assert_default_cooldown("acc3", start)
        self.finish(self.start_worker(request="later"))
        self.assertEqual(self.executed("later"), ["acc1"])

    def test_all_cooling_uses_soonest_then_expiry_restores_priority(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        self.cooldowns.mkdir(parents=True)
        now = int(time.time())
        # Legacy records only have second precision. Both must unambiguously
        # predate the attempt for a successful run to clear them.
        for slot, expires in (("acc3", now + 600), ("acc1", now + 300)):
            (self.cooldowns / slot).write_text(f"{expires}\n{now - 10}\n")
        self.finish(self.start_worker())
        self.assertEqual(self.executed(), ["acc1"])
        self.assertEqual(list(self.cooldowns.iterdir()), [self.cooldowns / "acc3"])
        (self.cooldowns / "acc3").write_text(f"{now - 1}\n{now - 10}\n")
        self.finish(self.start_worker(request="expired"))
        self.assertEqual(self.executed("expired"), ["acc3"])
        self.assertFalse(list(self.cooldowns.glob("*")))

    def test_write_and_explicit_no_failover_record_credits_without_retry(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        scenarios = {"acc3": {"stderr": "ERROR: out of credits\n", "code": 29}}
        for request, flags in (("write", ("--mode", "write")), ("disabled", ("--no-failover",))):
            with self.subTest(request=request):
                start = int(time.time())
                _, err = self.finish(self.start_worker(*flags, request=request, scenarios=scenarios), 29)
                self.assertEqual(self.executed(request), ["acc3"])
                self.assertIn("out of credits", err)
                self.assertEqual("refusing auto-failover" in err, request == "write")
                self.assert_default_cooldown("acc3", start)
                self.finish(self.launch("account", "auto"))
        self.assert_leases_released()

    def test_quoted_quota_message_does_not_trigger_failover(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        prompt = "ERROR: out of credits"
        scenarios = {"acc3": {"stderr": f"--------\nheader\n--------\nuser\n{prompt}\n", "code": 9}}
        self.finish(self.start_worker(request=prompt, scenarios=scenarios), 9)
        self.assertEqual(self.executed(prompt), ["acc3"])
        self.assertFalse(list(self.cooldowns.glob("*")))

    def test_payment_required_fails_over_in_ro_and_sets_hard_cooldown(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        start = int(time.time())
        scenarios = {
            "acc3": {"stderr": f"--------\nheader\n--------\nuser\nrequest\n{DEACTIVATED_WORKSPACE_ERROR}",
                     "code": 23},
            "acc1": {"stdout": "successful fallback\n"},
        }
        out, err = self.finish(self.start_worker("--mode", "ro", scenarios=scenarios))
        self.assertEqual(self.executed(), ["acc3", "acc1"])
        self.assertEqual(out, "successful fallback\n")
        self.assertIn("failing over", err)
        self.assert_cooldown_duration("acc3", start, 86400)
        self.finish(self.start_worker(request="later"))
        self.assertEqual(self.executed("later"), ["acc1"])
        self.finish(self.launch("account", "acc3"))
        self.assertFalse(list(self.cooldowns.glob("*")))
        self.finish(self.start_worker(request="reset"))
        self.assertEqual(self.executed("reset"), ["acc3"])
        self.assert_leases_released()

    def test_payment_required_records_hard_cooldown_without_write_failover(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        start = int(time.time())
        scenarios = {"acc3": {"stderr": DEACTIVATED_WORKSPACE_ERROR, "code": 23}}
        _, err = self.finish(self.start_worker("--mode", "write", scenarios=scenarios), 23)
        self.assertEqual(self.executed(), ["acc3"])
        self.assertIn("refusing auto-failover in --mode write", err)
        self.assertIn("deactivated_workspace", err)
        self.assert_cooldown_duration("acc3", start, 86400)
        self.finish(self.launch("account", "auto"))
        self.assertFalse(list(self.cooldowns.glob("*")))
        self.assert_leases_released()

    def test_hard_auth_diagnostic_variants_default_to_24_hours(self):
        self.add_slot("acc3")
        for index, message in enumerate((
            "HTTP/2 402",
            "exceeded retry limit, last status: 402",
            "auth error: 402",
            "unexpected status 403, auth error code: workspace_deactivated",
            "auth error: 403, account_deactivated",
            "deactivated_workspace",
            "account_suspended",
            "auth error code: billing_not_active",
            "refresh token was already used",
            "refresh token was revoked",
            "refresh token was rejected",
            "reauthorization required",
            "please log out and sign in again",
            "401 Unauthorized",
        )):
            with self.subTest(message=message):
                request = f"hard{index}"
                if index == 0:
                    event = json.dumps({"type": "turn.failed", "error": {"message": message}})
                    scenario = {"stdout": event + "\n", "code": 23}
                else:
                    scenario = {"stderr": f"user\n{request}\nERROR: {message}\n", "code": 23}
                start = int(time.time())
                self.finish(self.start_worker(request=request, scenarios={"acc3": scenario}), 23)
                self.assert_cooldown_duration("acc3", start, 86400)
                self.finish(self.launch("account", "auto"))

    def test_explicit_retry_timestamp_takes_precedence_for_hard_auth_error(self):
        self.add_slot("acc3")
        deadline = datetime.now(timezone.utc).replace(microsecond=0) + timedelta(minutes=42)
        message = f"ERROR: 402 Payment Required, try again after {deadline.isoformat()}\n"
        self.finish(self.start_worker(scenarios={"acc3": {"stderr": message, "code": 23}}), 23)
        expires = self.cooldown("acc3")["until"]
        self.assertEqual(expires, int(deadline.timestamp()))
        self.assertEqual(self.cooldown("acc3")["retry_source"], "iso8601")

    def test_quoted_payment_error_and_403_prose_do_not_trigger_failover(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        for status in (402, 403):
            with self.subTest(status=status):
                request = f"quote{status}"
                prompt = f"Analyze this quoted diagnostic:\nERROR: unexpected status {status}"
                if status == 402:
                    prompt += " Payment Required, auth error code: deactivated_workspace"
                stderr = f"Investigating HTTP 403 in application logs.\n--------\nheader\n--------\nuser\n{prompt}\n"
                self.finish(self.launch("codex", "--prompt", prompt, request=request,
                                        scenarios={"acc3": {"stderr": stderr, "code": 9}}), 9)
                self.assertEqual(self.executed(request), ["acc3"])
                self.assertFalse(list(self.cooldowns.glob("*")))

    def test_atomic_lease_selection_spreads_live_pids_and_discards_stale_leases(self):
        for slot in ("acc3", "acc1", "acc2"):
            self.add_slot(slot)
        self.leases.mkdir(parents=True)
        stale = self.leases / ("id_" + "0" * 20 + ".1.stale.lease")
        stale.touch()
        flock = self.state / "state.flock"
        requests = ["concurrent1", "concurrent2", "concurrent3"]
        running = [self.start_worker(request=r, scenarios={"*": {"hold_login": True, "hold": True}})
                   for r in requests]
        for request, process in zip(requests, running):
            self.wait_for(lambda: self.probes(request), process)
        # All three have ranked acc3, and none can reserve it until the mutex is released.
        with flock.open("r") as handle:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
            for request in requests:
                self.assertEqual(self.probes(request), ["acc3"])
                (self.root / f"{request}.login-release").touch()
            self.assertFalse(self.records())
            self.assertFalse(list(self.leases.glob("*.lease")))
        for request, process in zip(requests, running):
            self.wait_for(lambda: self.records(request), process)
        self.assertCountEqual([r["slot"] for r in self.records()], ["acc3", "acc1", "acc2"])
        leases = list(self.leases.glob("*.lease"))
        metadata = [json.loads(lease.read_text()) for lease in leases]
        self.assertCountEqual([m["pid"] for m in metadata], [proc.pid for proc in running])
        self.assertCountEqual([m["slot"] for m in metadata], ["acc3", "acc1", "acc2"])
        for lease, info in zip(leases, metadata):
            self.assertTrue(lease.name.startswith(f"{info['identity']}.{info['pid']}."))
            self.assertEqual(info["cwd"], str(self.workspace))
            self.assertEqual(info["mode"], "ro")
            with lease.open() as handle, self.assertRaises(BlockingIOError):
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        self.assertEqual(stat.S_IMODE(flock.stat().st_mode), 0o600)
        self.assertTrue(all(stat.S_IMODE(lease.stat().st_mode) == 0o600 for lease in leases))
        self.assertFalse(stale.exists())

        # An equal lease count reuses the healthiest slot by configured priority.
        self.finish(self.start_worker(request="reuse"))
        self.assertEqual(self.executed("reuse"), ["acc3"])
        for request, process in zip(requests, running):
            self.release(request)
            self.finish(process)
        self.assert_leases_released()

    def test_no_spread_keeps_priority_while_slot_has_live_lease(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        holder = self.start_worker(request="holder", scenarios={"*": {"hold": True}})
        self.wait_for(lambda: self.records("holder"), holder)
        self.finish(self.start_worker("--no-spread"))
        self.assertEqual(self.executed("holder"), ["acc3"])
        self.assertEqual(self.executed(), ["acc3"])
        self.release("holder")
        self.finish(holder)
        self.assert_leases_released()

    def test_shared_write_lock_rejects_alias_and_allows_retry_after_release(self):
        self.add_slot("acc1")
        other_env = self.make_env("secondary")
        self.add_slot("acc1", env=other_env)
        alias = self.root / "alias"
        alias.symlink_to(self.workspace, target_is_directory=True)
        separate = self.root / "other-workspace"
        separate.mkdir()

        holder = self.start_worker("--mode", "write", request="holder", scenarios={"*": {"hold": True}})
        self.wait_for(lambda: self.records("holder"), holder)
        _, err = self.finish(self.start_worker("--mode", "write", "--dir", alias, env=other_env), 1)
        self.assertIn("another --mode write worker is already active on this workspace", err)
        self.assertEqual(self.executed(), [])
        self.finish(self.start_worker("--mode", "write", "--dir", separate, request="independent", env=other_env))
        self.assertEqual(self.executed("independent"), ["acc1"])

        self.release("holder")
        self.finish(holder)
        self.finish(self.start_worker("--mode", "write", "--dir", alias, request="retry", env=other_env))
        self.assertEqual(self.executed("retry"), ["acc1"])
        self.assertEqual(self.env["CLI_WORKER_DISPATCH_WLOCK_DIR"], other_env["CLI_WORKER_DISPATCH_WLOCK_DIR"])
        self.assertTrue(list((self.root / "locks").glob("*.lock")))
        self.assert_leases_released()

    def test_idle_timeout_renews_on_stdout_and_stderr_bytes_without_newline(self):
        self.add_slot("acc1")
        for stream, expected in (("stdout", ("0123", "")), ("stderr", ("", "0123"))):
            with self.subTest(stream=stream):
                start = time.monotonic()
                process = self.start_worker("--idle-timeout", 1, request=stream, scenarios={
                    "*": {"ticks": 4, "tick_stream": stream},
                })
                self.assertEqual(self.finish(process), expected)
                self.assertGreater(time.monotonic() - start, 1)
        self.assert_leases_released()

    def test_silent_worker_group_is_terminated_with_exit_124(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        log = self.root / "timeout.log"
        process = self.start_worker("--idle-timeout", 2, "--log", log, scenarios={"*": {"hang": True}})
        self.wait_for(lambda: (self.root / "request.child-ready").exists(), process)
        self.wait_for(lambda: (self.root / "request.parent-ready").exists(), process)
        out, err = self.finish(process, 124)
        self.assertEqual(out, "")
        self.assertIn("worker idle timed out after 2s (no output)", err)
        self.assertEqual((self.root / "request.child-stopped").read_text(), str(signal.SIGTERM))
        self.assertTrue((self.root / "request.child-reaped").is_file())
        self.assertEqual(self.executed(), ["acc3"])
        self.assertFalse(list(self.cooldowns.glob("*")))
        self.assert_leases_released()
        self.assert_log(log, ("acc3", 124, "", err))
        self.assertEqual(stat.S_IMODE(log.stat().st_mode), 0o600)

    def test_quiet_log_atomically_replaces_old_inode_at_mode_0600(self):
        self.add_slot("acc1")
        log = self.root / "worker log.txt"
        result = self.root / "worker result.txt"
        log.write_text("old log\n")
        log.chmod(0o644)
        for request, args in (("dry", ("--dry-run",)), ("real", ())):
            scenarios = {"*": {"stdout": "stdout!\n", "stderr": "stderr!\n", "hold": True}}
            with log.open() as old:
                process = self.start_worker("--quiet", "--log", log, "--out", result, *args,
                                            request=request, scenarios=scenarios)
                if request == "dry":
                    out, _ = self.finish(process)
                    self.assertIn("[dry-run]", out)
                    self.assertFalse(result.exists())
                    self.assertEqual(log.read_text(), "old log\n")
                    self.assertEqual(self.records(), [])
                    continue
                self.wait_for(lambda: self.records(request), process)
                self.assertEqual(log.read_text(), "old log\n")
                self.release(request)
                self.assertEqual(self.finish(process), ("", ""))
                self.assertNotEqual(log.stat().st_ino, os.fstat(old.fileno()).st_ino)
                self.assertEqual(old.read(), "old log\n")
        self.assert_log(log, ("acc1", 0, "stdout!\n", "stderr!\n"))
        self.assertEqual(stat.S_IMODE(log.stat().st_mode), 0o600)
        self.assertEqual(result.read_text(), "result from acc1\n")
        self.assertEqual(list(self.root.glob(".dispatch-log.*")), [])

    def test_failure_streams_keep_last_80_lines_each_and_save_full_log(self):
        self.add_slot("acc1")
        stdout = [f"stdout {number}\n" for number in range(100)]
        stderr = [f"stderr {number}\n" for number in range(100)]
        out, err = self.finish(self.start_worker("--quiet", scenarios={
            "*": {"stdout": "".join(stdout), "stderr": "".join(stderr), "code": 31},
        }), 31)
        self.assertEqual(out, "".join(stdout[-80:]))
        self.assertTrue(err.startswith("".join(stderr[-80:])))
        logs = list((self.state / "logs").glob("fail_*.log"))
        self.assertEqual(len(logs), 1)
        self.assertIn(f"failure output truncated (saved full log to: {logs[0]})", err)
        self.assert_log(logs[0], ("acc1", 31, "".join(stdout), "".join(stderr)))
        self.assertEqual(stat.S_IMODE(logs[0].stat().st_mode), 0o600)

    def test_failure_streams_cap_bytes_for_single_oversized_lines(self):
        self.add_slot("acc1")
        log = self.root / "large.log"
        stdout = "old-out " + "é" * 16000 + " end-out\n"
        stderr = "old-err " + "界" * 11000 + " end-err"
        out, err = self.finish(self.start_worker("--log", log, scenarios={
            "*": {"stdout": stdout, "stderr": stderr, "code": 31},
        }), 31)
        self.assert_log(log, ("acc1", 31, stdout, stderr))
        stderr_tail, marker, _ = err.partition("\n[dispatch] failure output truncated")
        self.assertTrue(marker, err[-500:])
        self.assertLessEqual(len(out.encode()) + len(stderr_tail.encode()), 20 * 1024)
        for actual, stream in ((out, stdout), (stderr_tail, stderr)):
            expected = stream.encode("utf-8")[-10 * 1024:].decode("utf-8", errors="ignore")
            self.assertEqual(actual, expected)

    def test_skill_usage_and_parser_list_the_same_wrapper_options(self):
        from scripts.dispatch_lib.cli import grammar

        root = grammar()
        flags = r"(?<![\w-])(?:--[a-z][a-z-]*|-[a-z])(?![\w-])"
        accepted = set()

        def check(parser, *args):
            usage, err = self.finish(self.launch(*args, "--help"))
            self.assertFalse(err)
            self.assertEqual(usage, parser.format_help())
            parser_flags = set(parser._option_string_actions)
            self.assertEqual(set(re.findall(flags, usage)), parser_flags)
            accepted.update(parser_flags)
            for name, nested in parser.subcommands().items():
                if name == "help":
                    self.assertEqual(self.finish(self.launch("help"))[0], root.format_help())
                else:
                    check(nested, *args, name)

        check(root)
        docs = "\n".join((SKILL_ROOT / name).read_text() for name in ("SKILL.md", "references/usage.md"))
        # The sandbox policy example quotes the underlying Codex CLI.
        docs = docs.replace("`-a never -s <sandbox> -c 'approval_policy=\"never\"'`", "")
        self.assertFalse(set(re.findall(flags, docs)) - accepted)


if __name__ == "__main__":
    sys.path.insert(0, str(SKILL_ROOT))
    unittest.main()
