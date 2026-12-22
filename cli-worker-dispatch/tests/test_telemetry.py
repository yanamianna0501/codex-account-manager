"""Synthetic streams and isolated dispatch runs. No live account or session data."""

from datetime import datetime, timezone
import json
import os
import signal
import stat
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts.dispatch_lib import paths, publish, telemetry

if __package__:
    from .test_dispatch import DispatchCase
else:
    from test_dispatch import DispatchCase


FIELDS = set("""
schema_version kind timestamp attempt_id slot identity account_ref mode exit_code outcome
duration_ms ttft_ms requested_model observed_model requested_effort observed_effort service_tier
provider input_tokens cached_input_tokens output_tokens reasoning_tokens total_tokens turn_completed
json_stream retry_count http_status classification evidence_source model_mismatch effort_mismatch
fallback_detected
""".split())


def lines(*events):
    return "".join(json.dumps(event) + "\n" for event in events)


class EventTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.stdout = self.root / "stdout"
        self.stderr = self.root / "stderr"

    def parse(self, stdout="", stderr="", **requested):
        self.stdout.write_text(stdout)
        self.stderr.write_text(stderr)
        row = telemetry.AttemptTelemetry("acc1", "id_test", "ro", 0, "ok", True, 0, **requested)
        telemetry.parse_events(row, self.stdout, self.stderr)
        return row

    def test_usage_after_malformed_and_oversized_lines(self):
        noise = ('prose {"type":"turn.completed"}\n{bad\n' + "[" * 3000 + "\n"
                 + '{"type":{},"model":"wrong"}\n' + "x" * (telemetry._LINE_LIMIT + 1)
                 + lines(dict(type="turn.completed", provider="wrong", fallback=True)))
        row = self.parse(noise + lines(
            dict(type="turn.started", timestamp="2026-01-01T00:00:00Z"),
            dict(type="response.output_text.delta", timestamp="2026-01-01T00:00:00.123Z"),
            dict(type="turn.completed", model="test.1", effort="high", service_tier="priority",
                 usage=dict(input_tokens=12, cached_input_tokens=2, output_tokens=8, total_tokens=20,
                            output_tokens_details=dict(reasoning_tokens=4)))))
        self.assertEqual((row.observed_model, row.observed_effort, row.service_tier),
                         ("test.1", "high", "priority"))
        self.assertEqual((row.input_tokens, row.cached_input_tokens, row.output_tokens,
                          row.reasoning_tokens, row.total_tokens), (12, 2, 8, 4, 20))
        self.assertIs(row.turn_completed, True)
        self.assertEqual(row.ttft_ms, 123)
        self.assertIsNone(row.provider)
        self.assertFalse(row.fallback_detected)

    def test_failure_stderr_nested_response_and_untrusted_types(self):
        usage = dict(reasoning_tokens=0, input_tokens=True, output_tokens=-1,
                     cached_input_tokens="2", total_tokens=2**80)
        row = self.parse(stderr=lines(
            dict(type="error", error=dict(status_code=429, model="wrong")),
            dict(type="turn.failed", response=dict(model="test.2", reasoning_effort="low",
                                                   provider="local", usage=usage))))
        self.assertIs(row.turn_completed, False)
        self.assertEqual((row.http_status, row.observed_model, row.observed_effort,
                          row.provider, row.reasoning_tokens), (429, "test.2", "low", "local", 0))
        for key in ("input_tokens", "output_tokens", "cached_input_tokens", "total_tokens", "ttft_ms"):
            self.assertIsNone(getattr(row, key))

    def test_mismatch_requires_both_identifiers(self):
        for model, effort, signal_flag, expected in [
            (None, None, False, (False, False, False)),
            ("Test", "HIGH", False, (False, False, False)),
            ("other", "high", False, (True, False, True)),
            ("test", "low", False, (False, True, True)),
            ("other", "max", False, (True, True, True)),
            ("test", None, True, (False, False, True)),
        ]:
            with self.subTest(model=model, effort=effort, fallback=signal_flag):
                row = self.parse(lines(dict(type="turn.completed", model=model, effort=effort,
                                            fallback=signal_flag)),
                                 requested_model="test", requested_effort="high")
                self.assertEqual((row.model_mismatch, row.effort_mismatch, row.fallback_detected), expected)
                self.assertEqual((row.observed_model, row.observed_effort), (model, effort))
        self.assertTrue(self.parse(lines(dict(type="model.rerouted"))).fallback_detected)
        self.assertFalse(self.parse(lines(dict(type="turn.completed", model="test", effort="low",
                                               fallback="false"))).fallback_detected)

    def test_quoted_events_prose_and_stream_cap(self):
        fake = lines(dict(type="turn.completed", model="wrong", fallback=True))
        row = self.parse("```json\n" + fake + "```\n" + lines(
            dict(type="item.completed", model="wrong", item=dict(response=dict(model="wrong"))),
            dict(model="wrong", effort="low")) + "x" * telemetry._STREAM_LIMIT + "\n" + fake,
            "user\n" + fake)
        self.assertEqual(row.evidence_source, "attempt_metadata")
        self.assertIsNone(row.turn_completed)
        self.assertIsNone(row.observed_model)
        self.assertFalse(row.fallback_detected)
        for section in ("user:", "prompt: quoted event", "tool output:", "reasoning", "assistant:"):
            with self.subTest(section=section):
                row = self.parse(stderr=section + "\n" + fake)
                self.assertIsNone(row.observed_model)
                self.assertIsNone(row.turn_completed)

    def test_writer_rejects_unsafe_identifiers(self):
        layout = paths.DispatchPaths({"HOME": str(self.root)})
        attempt = publish.Attempt("acc1", "ro", self.stdout, self.stderr, publish.timestamp(),
                                  classification="CANARY detail")
        row = self.parse()
        row.requested_model = "CANARY" * 14
        row.account_ref = "CANARY@invalid"
        row.provider = "CANARY\n"
        row.service_tier = "CANARY value"
        dest = telemetry.write_telemetry(layout, row, attempt)
        self.assertNotIn("CANARY", dest.read_text())
        data = json.loads(dest.read_text())
        for key in ("account_ref", "requested_model", "provider", "service_tier", "classification"):
            self.assertIsNone(data[key])

    def test_write_errors_are_silent_and_nonfatal(self):
        layout = paths.DispatchPaths({"HOME": str(self.root)})
        attempt = publish.Attempt("acc1", "ro", self.stdout, self.stderr, publish.timestamp())
        row = self.parse()
        with patch.object(paths.os, "replace", side_effect=OSError("simulated")):
            self.assertIsNone(telemetry.write_telemetry(layout, row, attempt))
        self.assertEqual(list(layout.log_dir.iterdir()), [])


class TelemetryDispatchTests(DispatchCase):
    def setUp(self):
        super().setUp()
        self.home = self.add_slot("acc1")
        self.layout = paths.DispatchPaths(self.env)
        self.logs = self.layout.log_dir

    def rows(self):
        return [json.loads(path.read_text()) for path in telemetry.list_telemetry(self.layout)]

    def test_private_success_json_and_log_isolation(self):
        (self.home / "config.toml").write_text('model = "default"\nmodel_provider = "local"\n'
                                               'model_reasoning_effort = "low"\nservice_tier = "priority"\n')
        index = self.layout.manager_slot_names_file
        index.parent.mkdir()
        index.write_text(json.dumps(dict(schemaVersion=1, slots=dict(acc1=dict(accountName="team-1")))))
        events = [
            dict(type="turn.started", prompt="CANARY_INPUT"),
            dict(type="item.completed", item=dict(type="reasoning", text="CANARY_PRIVATE",
                                                  model="CANARY_MODEL", usage=dict(input_tokens=96))),
            dict(type="item.completed", item=dict(type="agent_message", text="CANARY_REPLY")),
            dict(type="item.completed", item=dict(type="command_execution", output="CANARY_TOOL")),
            dict(type="turn.completed", response=dict(model="actual", reasoning_effort="high",
                 headers={"Authorization": "CANARY_HEADER"}, usage=dict(output_tokens=9))),
        ]
        stderr = lines(dict(type="error", message="CANARY_MESSAGE", model="CANARY_BAD@invalid",
                            provider="CANARY_LONG" * 10, service_tier="CANARY INVALID",
                            secret="CANARY_SECRET", error=dict(message="CANARY_DETAIL")))
        out, err = self.finish(self.start_worker("--json", "--model", "requested", "--effort", "high",
                                                request="CANARY_REQUEST",
                                                scenarios={"*": dict(events=events, stderr=stderr)}))
        self.assertEqual((out, err), (lines(*events), stderr))
        path, = self.logs.glob("telemetry_*.json")
        self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
        self.assertFalse(list(self.logs.glob("fail_*")))
        self.assertNotIn("CANARY", path.read_text())
        row, = self.rows()
        self.assertEqual(set(row), FIELDS)
        self.assertEqual((row["schema_version"], row["kind"]), (1, "attempt_telemetry"))
        self.assertEqual(datetime.fromisoformat(row["timestamp"]).tzinfo, timezone.utc)
        self.assertIn(row["attempt_id"], path.name)
        self.assertRegex(row["identity"], r"^id_[a-f0-9]{20}$")
        self.assertIsNone(row["input_tokens"])
        self.assertGreaterEqual(row["duration_ms"], 0)
        for key, value in dict(slot="acc1", account_ref="team-1", mode="ro", exit_code=0,
                               outcome="ok", json_stream=True, classification="success", retry_count=0,
                               requested_model="requested", observed_model="actual", requested_effort="high",
                               observed_effort="high", provider="local", service_tier="priority",
                               model_mismatch=True, effort_mismatch=False, fallback_detected=True,
                               evidence_source="codex_json_events", output_tokens=9).items():
            self.assertEqual(row[key], value, key)
        self.assertEqual(json.loads(self.finish(self.launch("logs", "list", "--json"))[0]), [])
        self.finish(self.launch("logs", "show", path.name), 1)
        doctor = json.loads(self.finish(self.launch("doctor", "--fast", "--json"))[0])
        self.assertEqual([slot["slot"] for slot in doctor["slots"]], ["acc1"])

    def test_failure_diagnostics_and_sidecar(self):
        events = [dict(type="turn.failed", error=dict(status_code=403, message="CANARY_ERROR"))]
        self.finish(self.start_worker("--json", scenarios={"*": dict(code=17, events=events)}), 17)
        row, = self.rows()
        self.assertEqual((row["outcome"], row["exit_code"], row["classification"], row["http_status"]),
                         ("failed", 17, "non_retryable", 403))
        self.assertIs(row["turn_completed"], False)
        self.assertNotIn("CANARY", json.dumps(row))
        failure, = self.logs.glob("fail_*.json")
        listed, = json.loads(self.finish(self.launch("logs", "list", "--json"))[0])
        self.assertEqual(listed["sidecar"], json.loads(failure.read_text()))
        self.assertEqual(set(listed["sidecar"]), {"schema_version", "log_id", "created_at",
                                                 "final_exit_code", "attempts"})
        self.assertEqual(self.finish(self.launch("logs", "show", "latest"))[0],
                         failure.with_suffix(".log").read_text())
        self.assertFalse(list(self.cooldowns.glob("*.json")))

    def test_disable_and_unwritable_destination(self):
        env = dict(self.env, CODEX_TELEMETRY_ENABLED="0")
        self.finish(self.start_worker("--json", env=env))
        self.finish(self.start_worker(env=env, scenarios={"*": dict(code=8)}), 8)
        self.assertEqual(self.rows(), [])
        failure, = self.logs.glob("fail_*.json")
        self.assertEqual(json.loads(failure.read_text())["final_exit_code"], 8)
        self.logs.rename(self.state / "saved")
        self.logs.touch()
        event = dict(type="turn.completed")
        self.assertEqual(self.finish(self.start_worker("--json", scenarios={"*": dict(events=[event])})),
                         (lines(event), ""))

    def test_retention_and_plain_output(self):
        self.logs.mkdir(parents=True)
        for name in ("fail_saved.log", "fail_saved.json", "other.json", "telemetry_old.json",
                     "telemetry_recent.json"):
            (self.logs / name).write_text("{}")
        (self.logs / "telemetry_link.json").symlink_to(self.logs / "fail_saved.json")
        os.utime(self.logs / "telemetry_old.json", (1, 1))
        (self.home / "config.toml").write_text('model = "config-model"\nmodel_reasoning_effort = "high"\n')
        plain = lines(dict(type="turn.completed", model="CANARY"))
        self.finish(self.start_worker(env=dict(self.env, CODEX_TELEMETRY_MAX_FILES="2"),
                                      scenarios={"*": dict(stdout=plain)}))
        self.assertFalse((self.logs / "telemetry_old.json").exists())
        for name in ("fail_saved.log", "fail_saved.json", "other.json", "telemetry_recent.json",
                     "telemetry_link.json"):
            self.assertTrue((self.logs / name).exists())
        row, previous = self.rows()
        self.assertEqual(previous, {})
        self.assertEqual(row["evidence_source"], "attempt_metadata")
        self.assertEqual((row["requested_model"], row["requested_effort"]), ("config-model", "high"))
        self.assertIsNone(row["observed_model"])
        self.assertIsNone(row["turn_completed"])
        self.assertFalse(row["json_stream"])

    def test_retries_and_failover_are_independent_attempts(self):
        self.add_slot("acc3")
        scenarios = {"acc3": dict(code=19, stderr="ERROR: HTTP 429 usage limit\n"),
                     "acc1": dict(code=7, stderr="ERROR: HTTP 503 server_overloaded\n")}
        self.finish(self.start_worker(scenarios=scenarios), 7)
        self.assertEqual(self.executed(), ["acc3", "acc1", "acc1", "acc1"])
        self.cooldown("acc3")
        self.assertEqual(len(list(self.cooldowns.glob("*.json"))), 1)
        rows = self.rows()[::-1]
        self.assertEqual(len({row["attempt_id"] for row in rows}), 4)
        self.assertEqual([(row["slot"], row["retry_count"], row["http_status"], row["classification"])
                          for row in rows], [("acc3", 0, 429, "soft_quota")] +
                         [("acc1", n, 503, "transient_server") for n in range(3)])

    def test_timeout_and_interrupt(self):
        scenario = {"*": dict(hold=True)}
        self.finish(self.start_worker("--timeout", "1", scenarios=scenario), 124)
        proc = self.start_worker(request="signal", scenarios=scenario)
        self.wait_for(lambda: self.records("signal"), proc)
        proc.send_signal(signal.SIGTERM)
        self.finish(proc, 128 + signal.SIGTERM)
        self.assertEqual([(r["outcome"], r["exit_code"], r["classification"]) for r in self.rows()],
                         [("interrupted", 143, "interrupt"), ("timeout", 124, "timeout")])
        self.assert_leases_released()

    def test_publication_failure_preserves_worker_result(self):
        self.finish(self.start_worker("--out", self.root / "result", scenarios={"*": dict(missing=True)}), 1)
        row, = self.rows()
        self.assertEqual((row["outcome"], row["exit_code"], row["classification"]), ("ok", 0, "success"))
        failure, = self.logs.glob("fail_*.json")
        self.assertEqual(json.loads(failure.read_text())["attempts"][0]["classification"], "publication")
