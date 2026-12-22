import json
from datetime import datetime
from pathlib import Path
import subprocess
import tempfile
import unittest

from scripts.dispatch_lib.diagnostics import (
    classify_attempt_files, detect_completed_side_effects, parse_retry_time,
)

NOW = 1767225600  # 2026-01-01 00:00 UTC
MESSAGES = {
    "non_retryable": (
        "context_window_exceeded", "session_budget_exceeded", "model_not_found",
        "invalid config", "invalid flag", "unexpected argument '--anything'",
        "sandbox denied", "policy violation", "403 Forbidden", "unexpected status 403",
        "MCP OAuth: unexpected status 401", "mcp_server: HTTP 402",
        "MCP tool: usage limit exceeded", "third-party OAuth: 429 Too Many Requests",
    ),
    "hard_auth": (
        "unexpected status 401", "401 Unauthorized", "HTTP/1.1 401", "last status: 401",
        "402 Payment Required", "unexpected status 402", "last status: 402", "HTTP/2 402",
        "auth error: 402", "deactivated_workspace", "workspace_deactivated",
        "account_deactivated", "account_suspended", "billing_not_active",
        "unexpected status 403, auth error code: workspace_deactivated",
        "refresh token was already used", "refresh_token_reused", "refresh token was revoked",
        "your refresh token was rejected", "reauthorization required",
        "please log out and sign in again", "workspace_owner_credits_depleted",
        "api_key_spend_limit_exceeded", "project_spend_limit_exceeded",
        "organization_spend_limit_exceeded",
    ),
    "soft_quota": (
        "usage limit exceeded", "You've hit your usage limit for model gpt-6.3-astra.",
        "rate_limit_reached", "Rate limit reached", "rate_limit_exceeded",
        "unexpected status 429", "429 Too Many Requests", "HTTP/2 429",
        "last status: 429", "insufficient_quota", "not logged in", "out of credits",
        "Failed to refresh token", "Your access token could not be refreshed",
    ),
    "transient_server": (
        "server_overloaded", "http_connection_failed", "response_stream_connection_failed",
        "internal_server_error", "unexpected status 503", "HTTP 502",
    ),
}


class Captures(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out, self.err = self.root / "out", self.root / "err"

    def classify(self, err="", out="", is_json=False):
        self.err.write_text(err)
        self.out.write_text(out)
        return classify_attempt_files(self.out, self.err, is_json, NOW)


class DiagnosticTests(Captures):
    def test_message_matrix(self):
        for category, messages in MESSAGES.items():
            for msg in messages:
                for source, args in {
                    "stderr": (msg,),
                    "transcript": ("--------\nheader\n--------\nuser\nrequest\nERROR: " + msg,),
                    "error": ("", json.dumps(dict(type="error", message=msg)), True),
                    "turn.failed": ("", json.dumps({"type": "turn.failed", "error": {"message": msg}}), True),
                }.items():
                    with self.subTest(source=source, msg=msg):
                        self.assertEqual(self.classify(*args).category, category)

    def test_ignore_prose_matrix(self):
        for messages in MESSAGES.values():
            for msg in messages:
                for prefix in ("user\nERROR: ", "user\nAnalyze this quoted diagnostic:\nERROR: ",
                               "exec\ncommand succeeded in 3ms:\nERROR: ", "tool output\n",
                               "codex\nERROR: ", "assistant\n", "thinking\n", "> ", '"', "prompt: "):
                    with self.subTest(prefix=prefix, msg=msg):
                        self.assertEqual(self.classify(prefix + msg).category, "unknown")

    def test_ignore_untrusted_json_fields(self):
        for kind in ("agent_message", "command_execution", "mcp_tool_call", "reasoning", "file_change"):
            for event in ({"type": kind, "message": "401 Unauthorized"},
                          {"type": "item.completed", "item": {"type": kind, "text": "usage limit"}},
                          {"type": "error", "item": {"type": kind, "code": "account_deactivated"}}):
                with self.subTest(event=event):
                    raw = json.dumps(event)
                    self.assertEqual(self.classify(out=raw, is_json=True).category, "unknown")
                    self.assertEqual(self.classify(err=raw).category, "unknown")

    def test_structured_codes_and_status(self):
        for key, value, expected in (
            ("code", "project_spend_limit_exceeded", "hard_auth"),
            ("codex_error_info", "ContextWindowExceeded", "non_retryable"),
            ("codex_error_info", "server_overloaded", "transient_server"),
            ("codex_error_info", {"type": "SessionBudgetExceeded"}, "non_retryable"),
            ("codexErrorInfo", {"httpConnectionFailed": {"httpStatusCode": 401}}, "hard_auth"),
            ("codex_error_info", {"http_connection_failed": {"http_status_code": 429}}, "soft_quota"),
            ("status", "401", "hard_auth"), ("status_code", 402, "hard_auth"),
            ("http_status", 403, "non_retryable"), ("code", 429, "soft_quota"),
            ("http_status_code", 503, "transient_server"),
        ):
            for kind in ("error", "turn.failed"):
                with self.subTest(kind=kind, value=value):
                    event = {"type": kind, "error": {key: value, "message": "request failed"}}
                    result = self.classify(out=json.dumps(event), is_json=True)
                    self.assertEqual(result.category, expected)

    def test_precedence_and_trailing_disconnect(self):
        messages = ("HTTP 500", "HTTP 429", "HTTP 401", "context_window_exceeded")
        for i, expected in enumerate(("transient_server", "soft_quota", "hard_auth", "non_retryable")):
            for lines in (messages[:i+1], reversed(messages[:i+1])):
                self.assertEqual(self.classify("\n".join(lines) + "\ntimeout\ndisconnected").category,
                                 expected)

    def test_scope_and_deadline(self):
        value = self.classify("ERROR: usage limit for model gpt-6.3-astra. Try again at 2026-01-01T01:00Z")
        self.assertEqual(value.scope, "model:gpt-6.3-astra")
        self.assertEqual(value.explicit_retry_until, NOW + 3600)
        self.assertEqual(self.classify("project_spend_limit_exceeded").scope, "project")
        self.assertEqual(self.classify("organization_spend_limit_exceeded").scope, "org")

    def test_unstructured_json_stdout_is_not_a_diagnostic(self):
        result = self.classify("HTTP 429", 'ERROR: HTTP 401\n{invalid', True)
        self.assertEqual(result.http_status, 429)
        self.assertTrue(result.has_unconfirmed_progress)

    def test_malformed_item_and_quoted_json(self):
        event = '{"type":"item.completed","item":{"type":[]}}'
        self.assertEqual(self.classify(out=event, is_json=True).category, "unknown")
        quoted = '{"type":"error","message":"401 Unauthorized"}'
        for prefix in ("user\n", "exec\n", "codex\n", "--------\n"):
            self.assertEqual(self.classify(err=prefix + quoted).category, "unknown")

    def test_separate_retry_header_and_real_prompt(self):
        result = self.classify("user\nprompt\nERROR: HTTP 429\nRetry-After: 123\ntimeout")
        self.assertEqual(result.explicit_retry_until, NOW + 123)
        self.assertEqual(self.classify("HTTP 429\nexec\nRetry-After: 120").explicit_retry_until, None)
        self.assertEqual(self.classify("MCP startup: no servers\nHTTP 402").category, "hard_auth")

    def test_codex_tracing_error_after_exec_section(self):
        err = (
            "--------\nheader\n--------\nuser\ncheck status\ncodex\nexec\n"
            "some command output\n"
            "2026-12-20T15:51:06.253883Z ERROR codex_login::auth::manager: "
            "Failed to refresh token status=401 Unauthorized\n"
            "ERROR: Your access token could not be refreshed because your refresh token was revoked. "
            "Please log out and sign in again.\n"
            "tokens used\n5,140\n"
        )
        result = self.classify(err=err)
        self.assertEqual(result.category, "hard_auth")
        self.assertEqual(result.http_status, 401)
        tracing = (
            "2026-12-20T15:51:06.253883Z ERROR codex_login::auth::manager: "
            "Failed to refresh token status=401 Unauthorized\n"
        )
        for prefix in ("user\n", "prompt:\n", "codex\n", "assistant\n", "thinking\n", "```\n", "exec\n  "):
            with self.subTest(prefix=prefix):
                self.assertEqual(self.classify(err=prefix + tracing).category, "unknown")

    def test_json_completion_matrix(self):
        for kind in ("command_execution", "file_change", "mcp_tool_call", "agent_message", "reasoning", None):
            with self.subTest(kind=kind):
                event = {"type": "item.completed", "item": {"type": kind}} if kind else {"type": "turn.completed"}
                expected = kind not in ("agent_message", "reasoning")
                value = self.classify(out=json.dumps(event), is_json=True)
                self.assertEqual(value.completed_side_effects, expected)
                self.assertEqual(detect_completed_side_effects(self.out, True), expected)

    def test_unconfirmed_progress(self):
        raw = json.dumps({"type": "item.started", "item": {"type": "command_execution"}})
        self.assertTrue(self.classify(out=raw, is_json=True).has_unconfirmed_progress)
        self.assertTrue(detect_completed_side_effects(self.out, True))
        self.assertTrue(detect_completed_side_effects(self.out, False, self.root))

    def test_git_changes(self):
        repo = self.root / "repo"
        repo.mkdir()

        def git(*args):
            return subprocess.check_output(["git", "-c", "user.name=test", "-c", "user.email=test@example.org",
                                            "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
                                            *args], cwd=repo, text=True).strip()

        git("init", "-q")
        git("commit", "--allow-empty", "-qm", "initial")
        base = git("rev-parse", "HEAD")
        self.assertFalse(detect_completed_side_effects(self.out, False, repo, base))
        (repo / "file").write_text("new")
        self.assertTrue(detect_completed_side_effects(self.out, False, repo, base))
        git("add", "file")
        self.assertTrue(detect_completed_side_effects(self.out, False, repo, base))
        git("commit", "-qm", "second")
        self.assertTrue(detect_completed_side_effects(self.out, False, repo, base))
        self.assertFalse(detect_completed_side_effects(self.out, False, repo, git("rev-parse", "HEAD")))


class RetryTests(unittest.TestCase):
    def test_absolute_forms(self):
        for raw in ("2026-01-01T01:00:00Z", "2026-01-01T03:00+02:00", "2025-12-31 17:00-0800",
                    "2026-01-01T01:00:00.001Z", "Jan 1, 2026 1:00 AM GMT",
                    "Dec 31, 2025 5:00 PM America/Los_Angeles", "Dec 31, 2025 5:00 PM PST",
                    "Jan 1, 2026 10:00 AM JST", "Jan 1, 2026 9:00 AM SGT", str(NOW + 3600),
                    str((NOW + 3600) * 1000)):
            with self.subTest(raw=raw):
                self.assertEqual(parse_retry_time("try\tagain after " + raw, NOW)[0], NOW + 3600)

    def test_midnight_and_noon(self):
        for ampm, hours in (("AM", 8), ("PM", 20)):
            message = "Try again at Jan 1, 2026 12:00 " + ampm + " PST"
            self.assertEqual(parse_retry_time(message, NOW)[0], NOW + hours * 3600)

    def test_local_and_cross_line(self):
        local = "Try again at Jan 2, 2026 1:05 PM"
        expected = (int(datetime(2026, 1, 2, 13, 5).timestamp()), "cli_local_time")
        self.assertEqual(parse_retry_time(local, NOW), expected)
        self.assertEqual(parse_retry_time(local + "\nCST", NOW), expected)
        for raw in ("try again at\n1767229200", "try\nagain at 1767229200",
                    "try again at Jan 1,\n2026 1:00 AM PST", "try again at 2026-01-01T01:00\nZ"):
            self.assertIsNone(parse_retry_time(raw, NOW)[0])

    def test_ambiguous_zone(self):
        self.assertEqual(parse_retry_time("Try again at Jan 1, 2026 1:00 AM CST", NOW),
                         (None, "default_ambiguous_tz:CST"))

    def test_invalid_timestamps(self):
        for raw in ("2026-02-31T01:00Z", "Jan 1, 2026 12:00 AM +2560",
                    "2026-01-01T01:00", "Jan 1, 2026 12:00 AM Not/AZone"):
            self.assertIsNone(parse_retry_time("Try again at " + raw, NOW)[0])

    def test_bounds(self):
        for raw, delta in (("Try again at 2000-01-01T00:00:00Z", 60), ("Retry-After: 15", 60),
                           ("Retry-After: 123", 123), ("Try again at 2030-01-01T00:00Z", 604800)):
            self.assertEqual(parse_retry_time(raw, NOW)[0], NOW + delta)
