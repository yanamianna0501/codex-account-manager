"""Exercise the public dispatch entrypoint with isolated account pools and Git repos."""

import base64
import json
import os
from pathlib import Path
import shlex
import shutil
import stat
import subprocess
import sys
import time
import unittest

if __package__:
    from .test_dispatch import DispatchCase, RUNNER, WAIT
else:
    from test_dispatch import DispatchCase, RUNNER, WAIT


UUID = "01111111-2222-4333-8444-555555555555"
LIMIT = {"code": 23, "stderr": "ERROR: usage limit for model astra\n"}


class WorkflowCase(DispatchCase):
    def command(self, *args, expected=0, **kwargs):
        return self.finish(self.launch(*args, **kwargs), expected)

    def report(self, *args, **kwargs):
        out, err = self.command(*args, "--json", **kwargs)
        self.assertNotIn("WARNING:", out)
        self.assertFalse(err)
        return json.loads(out)

    def execute(self, *args, request="request", **kwargs):
        self.finish(self.start_worker(*args, request=request, **kwargs))
        record, = self.records(request)
        self.assertEqual(record["cwd"], str(self.workspace))
        self.assertEqual(record["env"]["CLI_WORKER_DISPATCH_ACTIVE"], "1")
        self.assertEqual(base64.b64decode(record["stdin_b64"]), request.encode())
        return record["argv"]


class LauncherTests(WorkflowCase):
    def test_relative_and_absolute_links_and_bytecode_cache(self):
        self.add_slot("acc1")
        first = self.bin / "first link"
        first.symlink_to(RUNNER)
        link = self.root / "dispatch link"
        link.symlink_to("bin/first link")
        env = dict(self.env, CDPATH=str(self.bin), PRIVATE_TOKEN="unrecorded")
        env.pop("PYTHONDONTWRITEBYTECODE")
        self.command("codex", "--prompt", "test", runner=link, env=env)
        record, = self.records()
        self.assertNotIn("unrecorded", json.dumps(record))
        cache = self.state / "pycache"
        self.assertEqual(record["env"]["PYTHONPYCACHEPREFIX"], str(cache))
        for path in (self.state, cache):
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o700)
        self.assertTrue(list(cache.rglob("cli.*.pyc")))

    def test_link_or_file_cache_falls_back_to_B(self):
        python = self.bin / "python3"
        python.unlink()
        python.write_text('#!/bin/sh\nif [ "$2" != -c ]; then echo "$1" >&2; fi\n'
                          'exec ' + shlex.quote(sys.executable) + ' "$@"\n')
        python.chmod(0o755)
        target = self.root / "untouched"
        target.mkdir()
        self.state.symlink_to(target)
        self.assertEqual(self.command("--version")[1], "-B\n")
        self.state.unlink()
        self.state.mkdir()
        cache = self.state / "pycache"
        cache.symlink_to(target)
        self.assertEqual(self.command("--version")[1], "-B\n")
        cache.unlink()
        cache.touch()
        self.assertEqual(self.command("--version")[1], "-B\n")
        self.assertFalse(list(target.iterdir()))

    def test_missing_and_old_python(self):
        for name in ("bash", "dirname"):
            (self.bin / name).symlink_to(shutil.which(name))
        python = self.bin / "python3"
        python.unlink()
        env = dict(self.env, PATH=str(self.bin))
        self.assertIn("python3 not found", self.command("--help", env=env, expected=1)[1])
        python.write_text("#!/bin/sh\nexit 1\n")
        python.chmod(0o755)
        self.assertIn(">= 3.9", self.command("--help", env=env, expected=1)[1])


class AccountTests(WorkflowCase):
    def test_display_name_across_commands(self):
        home = self.add_slot("acc1")
        self.add_slot("acc3")
        (home.parent / ".codex-alias").symlink_to(home)
        index = self.state.parent / "codex-account-manager" / "slot_account_names.json"
        index.parent.mkdir()
        name = "研究 Team"
        index.write_text(json.dumps({"schemaVersion": 1, "slots": {
            "alias": {"accountName": f"  {name} "}, "stale": {"accountName": name}}}))

        out, _ = self.command("codex", "--dry-run", "--account", name, "--prompt", "test")
        self.assertIn(f"CODEX_HOME={shlex.quote(str(home))} ", out)
        route = self.report("route", "--explain", "--account", f" {name} ")
        self.assertEqual((route["slot"], route["home"]), ("acc1", str(home)))
        self.command("account", name)
        self.assertEqual(self.preferred.read_text(), "acc1\n")
        rows = self.report("doctor", "--fast", "--slot", name, "--slot", "alias")["slots"]
        self.assertEqual([row["slot"] for row in rows], ["acc1"])
        self.assertEqual(self.command("config", "validate", "--slot", name)[0], "acc1: valid\n")
        self.assertIn("invalid slot name", self.command("init", name, expected=1)[1])

        self.command("account", "disable", name)
        self.assertEqual(self.disabled.read_text(), "acc1\n")
        self.assertTrue(self.report("doctor", "--fast", "--slot", name)["slots"][0]["disabled"])
        err = self.command("route", "--explain", "--account", name, expected=1)[1]
        self.assertIn("slot 'acc1' is disabled", err)
        self.command("account", "enable", name)
        self.assertEqual(self.disabled.read_text(), "")

    def test_pre_disable_future_slot_and_reject_ambiguous_policy(self):
        self.command("account", "disable", "future-slot")
        self.assertEqual(self.disabled.read_text(), "future-slot\n")
        self.command("account", "enable", "future-slot")
        self.add_slot("acc3")
        self.add_slot("acc1")
        index = self.state.parent / "codex-account-manager" / "slot_account_names.json"
        index.parent.mkdir()
        index.write_text(json.dumps({"schemaVersion": 1, "slots": {
            name: {"accountName": "shared"} for name in ("acc3", "acc1")}}))
        err = self.command("account", "disable", "shared", expected=1)[1]
        self.assertIn("acc1, acc3", err)
        self.assertEqual(self.disabled.read_text(), "")

    def test_init_http_defaults_priority_and_validation(self):
        env = self.make_env("owner's space")
        for name, flags in (("normal", ()), ("fast", ("--fast",)), ("tier", ("--tier", "priority"))):
            with self.subTest(name=name):
                out, _ = self.command("init", name, "--validate", *flags, env=env, request=name)
                home = Path(env["HOME"]) / (".codex-" + name)
                config = home / "config.toml"
                self.assertEqual(stat.S_IMODE(config.stat().st_mode), 0o600)
                body = config.read_text()
                for line in ('model = "gpt-6.3-astra"', 'model_reasoning_effort = "max"',
                             'cli_auth_credentials_store = "file"', 'model_provider = "chatgpt-http"',
                             '[model_providers.chatgpt-http]', 'supports_websockets = false'):
                    self.assertIn(line, body.splitlines())
                self.assertEqual('service_tier = "priority"' in body, bool(flags))
                self.assertIn(f"next step: CODEX_HOME={shlex.quote(str(home))} codex login\n", out)
                self.assertIn("codex login --device-auth", out)
                check, = self.calls(name, "validate")
                self.assertEqual(check["env"]["CODEX_HOME"], str(home))
                self.assertEqual(check["stdin_b64"], "")

    def test_init_ws_custom_options_and_existing_config_refusal(self):
        self.command("init", "ws", "--tier", "default", "--transport", "ws",
                     "--model", "custom", "--effort", "persistent")
        config = Path(self.env["HOME"]) / ".codex-ws/config.toml"
        original = config.read_text()
        self.assertIn('model = "custom"', original)
        self.assertIn('model_reasoning_effort = "persistent"', original)
        for key in ("service_tier", "model_provider", "supports_websockets"):
            self.assertNotIn(key, original)
        self.assertIn("config already exists", self.command("init", "ws", expected=1)[1])
        self.assertEqual(config.read_text(), original)

    def test_primary_protection_and_idempotent_repair(self):
        primary = self.add_slot("acc1")
        (primary / "rules").mkdir()
        (primary / "AGENTS.md").touch()
        (primary.parent / ".codex-alias").symlink_to(primary)
        for slot in ("acc1", "alias"):
            for flags in ((), ("--repair",)):
                self.assertIn("primary", self.command("init", slot, *flags, expected=1)[1])
        self.assertFalse((primary / "config.toml").exists())
        home = self.add_slot("repair")
        config = home / "config.toml"
        config.write_text("# untouched\n")
        home.chmod(0o755)
        for _ in range(2):
            self.command("init", "repair", "--repair", "--validate")
            self.assertEqual(stat.S_IMODE(home.stat().st_mode), 0o700)
            for leaf in ("rules", "AGENTS.md"):
                self.assertTrue((home / leaf).is_symlink())
                self.assertTrue((home / leaf).samefile(primary / leaf))
            self.assertEqual(config.read_text(), "# untouched\n")
        self.command("init", "repair", "--repair", "--fast", expected=1)
        self.command("init", "missing", "--repair", expected=1)

    def test_config_validate_pass_fail_and_filter(self):
        self.add_slot("acc1")
        self.add_slot("acc3")
        bad = {"acc3": {"invalid": True}}
        out, _ = self.command("config", "validate", scenarios=bad, expected=1)
        self.assertEqual(out, "acc3: invalid\nacc1: valid\n")
        out, _ = self.command("config", "validate", "--slot", "acc1", scenarios=bad)
        self.assertEqual(out, "acc1: valid\n")
        _, err = self.command("init", "bad", "--validate", scenarios={"*": {"invalid": True}}, expected=1)
        self.assertIn("config validation failed", err)
        self.assertFalse(self.records())

    def test_doctor_json_schema_labels_and_stderr(self):
        for name in ("acc1", "acc2", "acc3", "parked"):
            self.add_slot(name, logged_in=name != "acc2")
        self.command("account", "disable", "parked")
        warnings = ["first secret", "second secret"]
        out, err = self.command("doctor", "--json", scenarios={
            "acc3": {"warnings": warnings, "login": "Logged in using an API key - secret"},
            "acc2": {"warnings": warnings}, "acc1": {"login": "unrecognized secret"}})
        self.assertNotIn("secret", out + err)
        self.assertIn("warning: acc1: Probe error", err)
        report = json.loads(out)
        self.assertEqual(set(report), {"codex", "version", "preferred", "slots"})
        self.assertEqual(report["version"], "codex-cli 0.177.3")
        self.assertEqual(report["codex"], str(self.bin / "codex"))
        self.assertIsNone(report["preferred"])
        rows = report["slots"]
        self.assertEqual([(r["slot"], r["status"], r["logged_in"]) for r in rows],
                         [("acc3", "Logged in", True), ("acc1", "Probe error", False),
                          ("acc2", "Not logged in", False), ("parked", "DISABLED", None)])
        for row in rows:
            self.assertEqual(set(row), {"slot", "home", "disabled", "identity", "aliases", "status",
                                        "metadata", "logged_in", "probe_ms", "active_leases", "cooldown"})
            self.assertRegex(row["identity"], r"^id_[0-9a-f]{20}$")
            self.assertEqual(row["active_leases"], 0)
            self.assertIsNone(row["cooldown"])
            if not row["disabled"]:
                self.assertIsInstance(row["probe_ms"], int)
        self.assertNotIn("parked", self.probes())

    def test_doctor_parallel_refresh_fast_cache_slot_and_deep(self):
        names = [f"acc{i}" for i in range(1, 9)]
        for name in names:
            self.add_slot(name)
        cold = self.report("doctor", "--fast", request="cold")
        self.assertEqual({r["status"] for r in cold["slots"]}, {"Unknown"})
        self.assertFalse(self.calls("cold"))
        process = self.launch("doctor", "--refresh", "--jobs", "4", "--json", request="refresh",
                              scenarios={"*": {"hold_login": True}})
        self.wait_for(lambda: len(self.probes("refresh")) >= 4, process)
        self.assertEqual(len(self.probes("refresh")), 4)
        (self.root / "refresh.login-release").touch()
        full = json.loads(self.finish(process)[0])
        self.assertCountEqual(self.probes("refresh"), names)
        cached = self.report("doctor", "--fast", request="cached")
        self.assertEqual(cached["slots"], full["slots"])
        self.assertFalse(self.probes("cached"))
        deep = self.report("doctor", "--slot", "acc5", "--deep", "--refresh", request="deep")
        row, = deep["slots"]
        self.assertEqual(row["doctor"], {"healthy": True, "slot": "acc5"})
        self.assertEqual(self.probes("deep"), ["acc5"])
        self.assertEqual(len(self.calls("deep", "doctor")), 1)


class RoutingTests(WorkflowCase):
    def test_route_and_dry_run_share_live_ranking(self):
        high = self.add_slot("acc3")
        selected = self.add_slot("acc1")
        self.add_slot("acc2")
        self.add_slot("parked")
        self.add_slot("offline", logged_in=False)
        self.env.update(CODEX_DISABLED="parked", CODEX_PRIORITY="offline,acc3,acc1,acc2")
        self.finish(self.start_worker("--no-failover", request="cool", scenarios={"acc3": LIMIT}), 23)
        holder = self.start_worker(request="busy", scenarios={"*": {"hold": True}})
        self.wait_for(lambda: self.records("busy"), holder)
        self.assertEqual(self.executed("busy"), ["acc1"])
        plan = self.report("route", "--explain")
        self.assertEqual((plan["slot"], plan["active_leases"]), ("acc2", 0))
        candidates = plan["candidates"]
        self.assertEqual([r["slot"] for r in candidates], ["offline", "acc2", "acc1", "acc3", "parked"])
        self.assertEqual(candidates[0]["reason"], "Not logged in")
        self.assertEqual(candidates[2]["active_leases"], 1)
        self.assertEqual(candidates[3]["cooldown"]["scope"], "model:astra")
        self.assertEqual(candidates[3]["cooldown"]["reason"], "usage_limit")
        self.assertEqual(candidates[4]["reason"], "disabled")
        out, _ = self.command("route", "--explain", "--no-spread")
        self.assertIn(f"slot=acc1 home={selected} active_leases=1", out)
        self.assertIn("parked reason=disabled", out)
        secret = "sensitive task"
        for flags, home in (((), high.parent / ".codex-acc2"), (("--no-spread",), selected),
                            (("--model", "different"), high)):
            out, err = self.command("codex", "--prompt", secret, "--dry-run", *flags)
            self.assertIn(f"CODEX_HOME={home} ", out)
            self.assertIn("<redacted>", out)
            self.assertNotIn(secret, out + err)
        out, _ = self.command("codex", "--dry-run", "--prompt", secret, "--show-prompt")
        self.assertIn(shlex.quote(secret), out)
        self.assertEqual(len(list(self.leases.glob("*.lease"))), 1)
        self.assertFalse(self.records("request"))
        self.finish(self.start_worker(request="actual"))
        self.assertEqual(self.executed("actual"), [plan["slot"]])
        self.release("busy")
        self.finish(holder)
        self.assert_leases_released()

    def test_dry_run_explicit_slot_and_home_preflight(self):
        offline = self.add_slot("offline", logged_in=False)
        self.add_slot("acc1")
        for flag, value in (("--account", "missing"), ("--home", self.root / "missing"),
                            ("--account", "offline"), ("--home", offline)):
            self.finish(self.start_worker("--dry-run", flag, value), 1)
        self.finish(self.start_worker("--show-prompt"), 1)
        self.assertFalse(self.records())
        self.assert_leases_released()

    def cool(self, seconds):
        self.cooldowns.mkdir(parents=True, exist_ok=True)
        now = int(time.time())
        for slot, duration in (("acc3", seconds + 60), ("acc1", seconds)):
            (self.cooldowns / slot).write_text(f"{now + duration}\n{now - 10}\n")
        return now + seconds

    def test_all_cooling_fail_fast_recovery_and_default(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        until = self.cool(120)
        plan = self.report("route", "--explain")
        self.assertEqual(plan["reason"], "earliest cooldown")
        self.assertEqual(plan["cooldown"]["until"], until)
        _, err = self.finish(self.start_worker("--fail-fast-cooling"), 75)
        self.assertIn(f"all slots cooling until {until}", err)
        self.assertFalse(self.records())
        self.assert_leases_released()
        self.finish(self.start_worker())
        self.assertEqual(self.executed(), ["acc1"])

    def test_wait_ready_obeys_expiry_and_total_timeout(self):
        self.add_slot("acc3")
        self.add_slot("acc1")
        self.cool(120)
        _, err = self.finish(self.start_worker("--wait-ready", "--total-timeout", 1), 124)
        self.assertIn("total timed out", err)
        self.assertFalse(self.records())
        self.assert_leases_released()
        until = self.cool(2)
        self.finish(self.start_worker("--wait-ready", "--total-timeout", 6))
        self.assertGreaterEqual(time.time(), until)
        self.assertEqual(self.executed(), ["acc1"])


class WorkerTests(WorkflowCase):
    def setUp(self):
        super().setUp()
        self.home = self.add_slot("acc1")

    def test_effort_alias_model_and_web_search_matrix(self):
        efforts = ("low", "medium", "high", "xhigh", "max", "ultra", "persistent", "high")
        searches = ("live", "indexed", "cached", "disabled", "live", "cached", "indexed", "disabled")
        for i, (effort, mode) in enumerate(zip(efforts, searches)):
            with self.subTest(effort=effort, search=mode):
                search = ["--search"] if i == 4 else ["--web-search", mode]
                option = "--reasoning" if i == 7 else "--effort"
                argv = self.execute(option, effort, "--model", "astra", "--profile", "local",
                                    "--ephemeral", *search, request=f"case{i}")
                root = ["-a", "never", "-s", "read-only", "-p", "local"]
                if mode == "live":
                    root += ["--search"]
                root += ["-c", 'approval_policy="never"',
                         "-c", 'shell_environment_policy.set.CLI_WORKER_DISPATCH_ACTIVE="1"',
                         "-c", f'model_reasoning_effort="{effort}"']
                if mode != "live":
                    root += ["-c", f'web_search="{mode}"']
                self.assertEqual(argv, root + ["exec", "-C", str(self.workspace), "--color", "never",
                                              "--skip-git-repo-check", "-m", "astra", "--ephemeral", "--", "-"])

    def test_network_and_multiple_writable_roots(self):
        first, second = self.root / "other", self.root / "extra dir"
        first.mkdir()
        second.mkdir()
        argv = self.execute("--mode", "write", "--network", "--add-dir", first, "--add-dir", second)
        self.assertIn("sandbox_workspace_write.network_access=true", argv[:argv.index("exec")])
        self.assertEqual(argv[3], "workspace-write")
        self.assertEqual([argv[i+1] for i, arg in enumerate(argv) if arg == "--add-dir"],
                         [str(first), str(second)])
        self.assertTrue(list((self.root / "locks").glob("*.lock")))
        self.finish(self.start_worker("--network"), 1)
        self.finish(self.start_worker("--add-dir", first), 1)
        self.finish(self.start_worker("--mode", "write", "--add-dir", first, "--account", "acc1",
                                      "--resume", "last"), 1)
        self.assertEqual(len(self.records()), 1)

    def test_repeated_images_schema_session_forms_and_fork(self):
        images = [self.workspace / "a.png", self.workspace / "b photo.png"]
        for path in images:
            path.touch()
        schema = self.workspace / "schema.json"
        schema.write_text('{"type":"object"}')
        for i, (session, action, target) in enumerate((
            ([], "fresh", None),
            (["--resume", UUID], "resume", UUID),
            (["--resume", "my session"], "resume", "my session"),
            (["--resume", "last", "--resume-all"], "resume", None),
            (["--resume-id", "last"], "resume", "last"),
            (["--resume-id", UUID, "--resume-all"], "resume", UUID),
            (["--fork", UUID], "fork", UUID),
        )):
            with self.subTest(session=session):
                argv = self.execute("--account", "acc1", "--mode", "write", "--network", "--search",
                                    "--image", images[0].name, "--image", images[1].name,
                                    "--output-schema", schema.name, *session, request=f"session{i}")
                index = argv.index("exec")
                self.assertIn("--search", argv[:index])
                self.assertIn("sandbox_workspace_write.network_access=true", argv[:index])
                self.assertEqual(argv[index+1], "-C" if action == "fresh" else action)
                self.assertEqual("--color" in argv, action == "fresh")
                self.assertEqual("--all" in argv, "--resume-all" in session)
                self.assertEqual("--last" in argv, action == "resume" and not target)
                self.assertEqual(argv[argv.index("--"):], ["--", target, "-"] if target else ["--", "-"])
                self.assertEqual(argv[argv.index("--output-schema")+1], str(schema))
                self.assertEqual([argv[i+1] for i, arg in enumerate(argv) if arg == "-i"], list(map(str, images)))

    def test_invalid_schema_rejected_before_login_or_lease(self):
        schema = self.workspace / "schema"
        for text in ("{", "NaN", '{"bad":Infinity}', "{} {}"):
            schema.write_text(text)
            _, err = self.finish(self.start_worker("--output-schema", schema), 1)
            self.assertIn("invalid JSON", err)
            self.assertFalse(self.leases.exists())
            self.assertFalse(self.calls())

    def test_delayed_stdin_no_lease_and_byte_exact_failover(self):
        import select
        self.add_slot("acc3")
        data = b"\x00\xff\r\nnon-utf8\n" + "多行".encode() + b"\n\n"
        reader, writer = os.pipe()
        with os.fdopen(reader, "rb") as source, os.fdopen(writer, "wb", buffering=0) as sink:
            sink.write(data[:5])
            process = self.launch("codex", "--prompt", "-", stdin=source, scenarios={"acc3": LIMIT})
            # A drained pipe with its writer still open proves stdin staging has started.
            self.wait_for(lambda: not select.select([source], [], [], 0)[0], process)
            self.assertFalse(self.calls())
            self.assertFalse(self.leases.exists())
            sink.write(data[5:])
        self.finish(process)
        self.assertEqual(self.executed(), ["acc3", "acc1"])
        self.assertEqual([base64.b64decode(r["stdin_b64"]) for r in self.records()], [data, data])
        self.assert_leases_released()

    def test_timeout_resets_for_each_attempt(self):
        self.add_slot("acc3")
        scenarios = {"acc3": dict(LIMIT, delay=1.15), "acc1": {"delay": 1.15, "stdout": "done"}}
        out, _ = self.finish(self.start_worker("--timeout", 2, scenarios=scenarios))
        self.assertEqual(out, "done")
        self.assertEqual(self.executed(), ["acc3", "acc1"])
        self.assert_leases_released()

    def test_total_timeout_caps_attempt_and_preserves_log(self):
        self.add_slot("acc3")
        log = self.root / "all.log"
        scenarios = {"acc3": LIMIT, "acc1": {"hold": True}}
        proc = self.start_worker("--timeout", 8, "--total-timeout", 2, "--log", log, scenarios=scenarios)
        self.wait_for(lambda: len(self.records()) == 2, proc)
        _, err = self.finish(proc, 124)
        self.assertIn("total timed out after 2s", err)
        self.assertIn("classification=timeout | reason=total", log.read_text())
        self.assert_leases_released()

    def test_json_events_and_literal_prompt_never_in_worker_argv(self):
        events = [{"type": "thread.started", "thread_id": UUID}, {"type": "turn.completed"}]
        literal = "a literal prompt\nwith 'quotes'\n"
        out, _ = self.command("codex", "--json", "--prompt", literal, scenarios={"*": {"events": events}})
        self.assertEqual([json.loads(line) for line in out.splitlines()], events)
        record, = self.records()
        self.assertIn("--json", record["argv"])
        self.assertNotIn(literal, record["argv"])
        self.assertEqual(base64.b64decode(record["stdin_b64"]), literal.encode())

    def test_mkdir_and_failed_output_preserve_previous_result(self):
        result = self.root / "a/b/out"
        log = self.root / "trace/log"
        flags = ["--out", result, "--log", log]
        self.finish(self.start_worker(*flags), 1)
        self.finish(self.start_worker(*flags, "--mkdir", "--dry-run"))
        self.assertFalse(result.parent.exists())
        self.assertFalse(log.parent.exists())
        self.finish(self.start_worker(*flags, "--mkdir", "-q"))
        self.assertEqual(stat.S_IMODE(result.stat().st_mode), 0o600)
        self.assertEqual(result.read_text(), "result from acc1\n")
        self.assertTrue(log.is_file())
        result.write_text("previous")
        for kind in ("missing", "empty"):
            _, err = self.finish(self.start_worker(*flags, scenarios={"*": {kind: True}}), 1)
            self.assertIn("no non-empty output", err)
            self.assertEqual(result.read_text(), "previous")
            self.assertIn("classification=publication", log.read_text())
            self.assert_leases_released()

    def test_failure_sidecar_and_mixed_log_listing(self):
        self.add_slot("acc3")
        scenarios = {"acc3": {"code": 23, "stdout": "private-output",
                              "stderr": "ERROR: HTTP 429 usage limit for model /private/value Retry-After: 90"},
                     "acc1": {"code": 7, "stderr": "ERROR: HTTP 401 private-detail"}}
        self.finish(self.start_worker(request="private-prompt", scenarios=scenarios), 2)
        folder = self.state / "logs"
        log, = folder.glob("fail_*.log")
        sibling = log.with_suffix(".json")
        for file in (log, sibling):
            self.assertEqual(stat.S_IMODE(file.stat().st_mode), 0o600)
        raw = sibling.read_text()
        for secret in ("private-output", "private-detail", "private-prompt", "/private/value",
                       str(self.workspace)):
            self.assertNotIn(secret, raw)
        data = json.loads(raw)
        self.assertEqual(set(data), {"schema_version", "log_id", "created_at", "final_exit_code", "attempts"})
        self.assertEqual((data["schema_version"], data["log_id"], data["final_exit_code"]), (1, log.stem, 2))
        first, last = data["attempts"]
        for timestamp in (data["created_at"], first["started_at"], last["started_at"]):
            self.assertRegex(timestamp, r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+00:00$")
        self.assertEqual(first, dict(index=1, slot="acc3", mode="ro", started_at=first["started_at"],
                                     exit_code=23, duration_sec=round(first["duration_sec"], 3),
                                     classification="soft_quota", reason="usage_limit", scope="model",
                                     http_status=429, retry_source="retry_after"))
        self.assertEqual((last["index"], last["slot"], last["exit_code"], last["http_status"]),
                         (2, "acc1", 7, 401))

        files = [log]
        for i, kind in enumerate(("legacy", "corrupt", "link", "array"), 1):
            path = folder / f"fail_{kind}.log"
            path.touch()
            stamp = log.stat().st_mtime - i
            os.utime(path, (stamp, stamp))
            files.append(path)
        files[2].with_suffix(".json").write_text("{")
        files[3].with_suffix(".json").symlink_to(sibling)
        files[4].with_suffix(".json").write_text("[]")
        self.assertEqual(self.command("logs", "list")[0], "".join(f"{p.stem} {p}\n" for p in files))
        rows = self.report("logs", "list")
        self.assertEqual([r["path"] for r in rows], list(map(str, files)))
        self.assertEqual([r["sidecar"] for r in rows], [data, None, None, None, None])
        self.assertEqual(rows[0], dict(log_id=log.stem, path=str(log), sidecar_path=str(sibling),
                                       mtime=rows[0]["mtime"], sidecar=data))
        self.assertAlmostEqual(rows[0]["mtime"], log.stat().st_mtime, places=6)

    def test_logs_list_show_latest_and_id(self):
        self.finish(self.start_worker(scenarios={"*": {"code": 8, "stderr": "worker error"}}), 8)
        listing, _ = self.command("logs", "list")
        log_id, path = listing.strip().split(" ", 1)
        self.assertEqual(Path(path).parent, self.state / "logs")
        for args in ((), ("latest",), (log_id,), (Path(path).name,)):
            content, _ = self.command("logs", "show", *args)
            self.assertEqual(content, Path(path).read_text())
            self.assertIn("worker error", content)
        self.command("logs", "show", "../escape", expected=1)

    def test_stalled_consumer_does_not_defeat_hard_timeout(self):
        proc = self.start_worker("--account", "acc1", "--timeout", 2, scenarios={"*": {"stall_stdout": True}})
        self.wait_for(lambda: (self.root / "request.flooded").exists(), proc)
        self.assertEqual(proc.wait(timeout=WAIT), 124)
        _, err = self.finish(proc, 124)
        self.assertIn("downstream stalled", err)
        self.assertIn("worker timed out", err)

    def test_background_descendant_receives_term(self):
        self.finish(self.start_worker(scenarios={"*": {"background": True}}))
        self.assertTrue((self.root / "request.child-stopped").exists())
        self.assert_leases_released()

    def test_term_resistant_child_is_killed(self):
        proc = self.start_worker("--timeout", 1, scenarios={"*": {"resistant": True}})
        self.wait_for(lambda: (self.root / "request.parent-ready").exists(), proc)
        self.finish(proc, 124)
        self.assertTrue((self.root / "request.child-stopped").exists())
        self.assertFalse((self.root / "request.child-reaped").exists())
        self.assert_leases_released()


class WorktreeTests(WorkflowCase):
    def setUp(self):
        super().setUp()
        self.add_slot("acc3")
        self.add_slot("acc1")
        self.git("init", "-q")
        self.git("config", "user.email", "mock@example.invalid")
        self.git("config", "user.name", "Mock Worker")
        self.git("commit", "-q", "--allow-empty", "-m", "base")
        self.head = self.git("rev-parse", "HEAD")

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.workspace, env=self.env,
                                       text=True, timeout=WAIT).strip()

    def entries(self):
        registry = self.report("worktree", "list")
        self.assertEqual(registry, json.loads((self.state / "worktrees.json").read_text()))
        return registry

    def test_registry_list_status_preview_and_apply(self):
        shared = self.root / "extra"
        shared.mkdir()
        events = [{"type": "thread.started", "thread_id": UUID}, "turn.completed"]
        argv = self.execute("--mode", "worktree", "--json", "--add-dir", shared,
                            scenarios={"*": {"events": events}})
        self.assertEqual(argv[3], "workspace-write")
        self.assertIn("--worktree", argv)
        self.assertNotIn("--skip-git-repo-check", argv)
        self.assertEqual(argv[argv.index("--add-dir")+1], str(shared))
        row, = self.entries()
        path = Path(row["worktree_path"])
        self.assertEqual(str(path), self.records()[0]["worktree"])
        self.assertEqual(row["repo_root"], str(self.workspace))
        self.assertEqual(row["base_commit"], self.head)
        self.assertEqual(row["thread_id"], UUID)
        self.assertEqual(row["status"], "clean")
        self.assertEqual(row["slot"], "acc3")
        self.assertEqual(row["exit_code"], 0)
        self.assertIn(str(path), self.git("worktree", "list"))
        listing, _ = self.command("worktree", "list")
        self.assertIn(row["id"], listing)
        self.assertIn(str(path), listing)
        for key in (row["id"], path):
            self.assertEqual(json.loads(self.command("worktree", "status", key)[0]), row)
        preview, _ = self.command("worktree", "cleanup")
        self.assertIn(f"would remove {path}", preview)
        self.command("worktree", "cleanup", "--repo", shared, "--apply")
        self.assertTrue(path.exists())
        self.command("worktree", "cleanup", "--repo", self.workspace, "--apply")
        self.assertFalse(path.exists())
        self.assertFalse(self.entries())
        self.assertEqual(self.git("rev-parse", "HEAD"), self.head)

    def test_cleanup_refuses_active_or_dirty_until_forced(self):
        worker = self.start_worker("--mode", "worktree", scenarios={"*": {"hold": True}})
        self.wait_for(lambda: self.records(), worker)
        self.wait_for(lambda: (self.state / "worktrees.json").exists(), worker)
        row, = self.entries()
        path = Path(row["worktree_path"])
        self.assertEqual(row["pid"], worker.pid)
        for status in ("active", "dirty"):
            with self.subTest(status=status):
                if status == "dirty":
                    self.release("request")
                    self.finish(worker)
                    (path / "changed").touch()
                state, _ = self.command("worktree", "status", row["id"])
                self.assertEqual(json.loads(state)["status"], status)
                out, _ = self.command("worktree", "cleanup", "--apply", expected=1)
                self.assertIn(f"refusing to remove {status}", out)
                out, _ = self.command("worktree", "cleanup", "--force")
                self.assertIn("would remove", out)
                self.assertTrue(path.exists())
        self.command("worktree", "cleanup", "--apply", "--force")
        self.assertFalse(path.exists())
        self.assertFalse(self.entries())

    def test_parallel_isolated_writers(self):
        workers = {}
        for name in ("first", "second"):
            worker = self.start_worker("--mode", "worktree", request=name,
                                       scenarios={"*": {"hold": True, "dirty": True}})
            self.wait_for(lambda: self.records(name), worker)
            workers[name] = worker
        paths = {r["worktree"]: r["slot"] for r in self.records()}
        self.assertEqual(len(paths), 2)
        self.assertEqual(set(paths.values()), {"acc3", "acc1"})
        self.assertTrue(all((Path(p) / "untracked").exists() for p in paths))
        self.assertEqual(self.git("status", "--porcelain"), "")
        for name, worker in workers.items():
            self.release(name)
            self.finish(worker)
        self.assertEqual({e["worktree_path"]: e["slot"] for e in self.entries()}, paths)
        self.assert_leases_released()

    def test_worktree_resume_and_ephemeral_rejected(self):
        for args in (("--ephemeral",), ("--resume", "last"), ("--resume-id", UUID)):
            _, err = self.finish(self.start_worker("--mode", "worktree", "--account", "acc3", *args), 1)
            self.assertIn("worktree cannot be combined", err)
        self.assertFalse(self.calls())

    def test_completed_jsonl_work_stops_failover_even_when_clean(self):
        for action in ("command_execution", "file_change", "mcp_tool_call", "turn.completed"):
            with self.subTest(action=action):
                events = [action, {"type": "turn.failed", "error": {"message": "HTTP 429"}}]
                _, err = self.finish(self.start_worker("--mode", "worktree", "--json", request=action,
                                     scenarios={"acc3": {"events": events, "code": 9}}), 9)
                self.assertEqual(self.executed(action), ["acc3"])
                self.assertIn("refusing auto-failover in --mode worktree", err)
                self.assertEqual(self.cooldown("acc3")["category"], "soft_quota")
                row, = self.entries()
                self.assertEqual((row["status"], row["exit_code"]), ("clean", 9))
                self.assertIn(row["worktree_path"], err)
                self.command("account", "auto")
                self.command("worktree", "cleanup", "--apply")

    def test_git_modifications_stop_failover_without_jsonl_progress(self):
        for change, status in (("dirty", "dirty"), ("commit", "HEAD changed")):
            with self.subTest(change=change):
                _, err = self.finish(self.start_worker("--mode", "worktree", request=change,
                                     scenarios={"acc3": {**LIMIT, change: True}}), 23)
                self.assertEqual(self.executed(change), ["acc3"])
                self.assertIn("refusing auto-failover", err)
                self.assertEqual(self.cooldown("acc3")["reason"], "usage_limit")
                row, = self.entries()
                self.assertEqual(row["status"], status)
                self.command("worktree", "cleanup", "--apply", expected=1)
                self.command("worktree", "cleanup", "--force", "--apply")
                self.command("account", "auto")
                self.assertEqual(self.git("rev-parse", "HEAD"), self.head)

    def test_clean_no_progress_can_fail_over(self):
        error = {"type": "error", "message": "out of credits"}
        self.finish(self.start_worker("--mode", "worktree", "--json",
                                     scenarios={"acc3": {"events": [error], "code": 7}}))
        self.assertEqual(self.executed(), ["acc3", "acc1"])
        self.assertEqual([(r["slot"], r["exit_code"]) for r in self.entries()], [("acc3", 7), ("acc1", 0)])


class ValidationTests(WorkflowCase):
    def test_codex_host_can_inspect_route_and_launch_a_worker(self):
        self.add_slot("acc1")
        env = dict(self.env, CODEX_THREAD_ID=UUID)
        self.assertEqual(self.report("doctor", "--fast", env=env)["slots"][0]["slot"], "acc1")
        self.assertEqual(self.report("route", "--explain", env=env)["slot"], "acc1")
        self.execute("--ephemeral", env=env)
        self.assertEqual(self.executed(), ["acc1"])

    def test_dispatched_workers_allow_only_help_and_version(self):
        for thread in (None, UUID):
            env = dict(self.env, CLI_WORKER_DISPATCH_ACTIVE="1")
            if thread:
                env["CODEX_THREAD_ID"] = thread
            for args in (("--help",), ("-h",), ("help",), ("--version",), ("help", "codex"),
                         ("codex", "--help"), ("doctor", "-h")):
                with self.subTest(thread=thread, allowed=args):
                    self.assertTrue(self.command(*args, env=env)[0])
            for args in (("codex", "--prompt", "nested"), ("doctor",), ("account", "auto"),
                         ("init", "nested"), ("worktree", "list"), ("route", "--explain"),
                         ("logs", "list"), ("config", "validate")):
                with self.subTest(thread=thread, blocked=args):
                    _, err = self.command(*args, env=env, expected=1)
                    self.assertIn("refusing recursive dispatch", err)
        self.assertFalse(self.calls())
        self.assertFalse((Path(self.env["HOME"]) / ".codex-nested").exists())

    def test_strict_arity_and_unknown_options(self):
        cases = ("doctor extra", "doctor --wat", "doctor --ref", "doctor --jobs 0",
                 "doctor --jobs 65", "doctor --fast --deep", "doctor --fast --refresh",
                 "init", "init acc3 extra", "init acc3 --fast --tier priority",
                 "account auto extra", "account acc3 extra", "account enable", "account disable",
                 "account enable acc3 extra", "account disable acc3 extra", "account --unknown",
                 "route", "route --explain extra", "route --explain --unknown", "codex",
                 "codex --prompt p extra", "codex --prompt p --unknown", "worktree", "worktree status",
                 "worktree list extra", "worktree status id extra", "worktree cleanup extra",
                 "logs", "logs list extra", "logs show latest extra", "config", "config validate extra",
                 "config validate --slot", "help unknown", "help doctor extra")
        for case in cases:
            with self.subTest(case=case):
                out, err = self.command(*case.split(), expected=1)
                self.assertFalse(out)
                self.assertTrue(err.startswith("error: "), err)
        self.assertFalse(self.calls())
        self.assertFalse(self.config.exists())

    def test_reserved_and_invalid_slot_names_across_commands(self):
        for command in ("init", "doctor --slot", "account enable", "account disable",
                        "config validate --slot", "route --explain --account", "codex --prompt x --account"):
            for name in ("help", "list", "disable", "enable", "../escape", "auto"):
                if name == "auto" and command.endswith("--account"):
                    continue
                with self.subTest(command=command, name=name):
                    _, err = self.command(*command.split(), name, expected=1)
                    self.assertIn("invalid slot name", err)
        for name in ("status", "cleanup", "all", "default", "validate", "show", "explain",
                     "AUTO", "bad name", "x" * 65, "非ASCII"):
            with self.subTest(name=name):
                self.assertIn("invalid slot name", self.command("account", name, expected=1)[1])
        self.assertFalse(self.calls())
        self.assertFalse(self.config.exists())

    def test_invalid_worker_combinations_and_values(self):
        for flags in (("--resume-all",), ("--resume", "last"), ("--fork", UUID),
                      ("--resume-id", UUID), ("--account", "acc3", "--home", self.root),
                      ("--account", "acc3", "--fork", UUID, "--resume", "last"),
                      ("--wait-ready", "--fail-fast-cooling"), ("--web-search", "offline"),
                      ("--search", "--web-search", "live"), ("--effort", "huge"),
                      ("--profile", ""), ("--model", "  "), ("--timeout", 0),
                      ("--idle-timeout", -1), ("--total-timeout", "1.1"), ("--image", "absent")):
            with self.subTest(flags=flags):
                _, err = self.finish(self.start_worker(*flags), 1)
                self.assertTrue(err.startswith("error: "))
        self.assertFalse(self.calls())
        self.assertFalse(self.leases.exists())

    def test_mock_rejects_misplaced_and_conflicting_codex_arguments(self):
        env = dict(self.env, CODEX_HOME=str(self.add_slot("acc1")), MOCK_REQUEST="contract",
                   CLI_WORKER_DISPATCH_ACTIVE="1")
        (self.root / "contract.settings").write_text("{}")
        root = ["-a", "never", "-s", "workspace-write", "-c", 'approval_policy="never"']
        skip = "--skip-git-repo-check"
        cases = [root[2:] + ["exec", "-a", "never", skip],
                 root[:2] + root[4:] + ["exec", "-s", "workspace-write", skip],
                 root + ["exec", "--search", skip],
                 root + ["exec", "--color", "auto", skip],
                 root + ["exec", "resume", "--last", "--add-dir", ".", skip],
                 root + ["exec", "resume", "--last", "--worktree"],
                 root + ["exec", "--ephemeral", "--worktree"],
                 root + ["exec", "resume", skip],
                 root + ["exec", "fork", "--last", skip]]
        for args in cases:
            with self.subTest(args=args):
                proc = subprocess.run(["codex", *args, "--", "-"], stdin=subprocess.DEVNULL,
                                      cwd=self.workspace, env=env, capture_output=True, timeout=WAIT)
                self.assertEqual(proc.returncode, 2, proc.stderr)
                self.assertIn(b"error:", proc.stderr)
        self.assertEqual(len(self.calls()), len(cases))


if __name__ == "__main__":
    unittest.main()
