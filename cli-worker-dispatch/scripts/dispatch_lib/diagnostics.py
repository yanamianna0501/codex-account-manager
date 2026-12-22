"""Stream worker captures without consulting dispatcher state or taking locks."""

from dataclasses import dataclass, replace
from datetime import datetime, timedelta, timezone
import json
import re
import subprocess
import time
from typing import Optional
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from . import MAX_COOLDOWN_SEC, MIN_EXPLICIT_RETRY_SEC


@dataclass(frozen=True)
class DiagnosticResult:
    category: str = "unknown"
    reason: str = "unknown"
    scope: str = "account"
    http_status: Optional[int] = None
    explicit_retry_until: Optional[int] = None
    retry_source: str = "default"
    completed_side_effects: bool = False
    has_unconfirmed_progress: bool = False


_OFFSETS = dict(UTC=0, GMT=0, Z=0, PST=-8, PDT=-7, EST=-5, EDT=-4, MST=-7, MDT=-6,
                JST=9, SGT=8)
_MONTHS = "january february march april may june july august september october november december".split()
_MONTH_NUMBER = {name: i for i, month in enumerate(_MONTHS, 1) for name in (month, month[:3])}
_RETRY = re.compile(
    r"\b(?:try[ \t]+again[ \t]+(?:at|after)|retry[ \t_-]+after[ \t]*[:=]?)[ \t]+"
    r"(?:(?P<epoch>[0-9]{10}(?:[0-9]{3})?)\b|"
    r"(?P<delay>[0-9]{1,9})(?:[ \t]*(?:seconds?|secs?|s))?(?![\w-])|"
    r"(?:(?P<iso>[0-9]{4}-[0-9]{2}-[0-9]{2}[T \t][0-9]{2}:[0-9]{2}"
    r"(?::[0-9]{2}(?:\.[0-9]+)?)?)|"
    r"(?P<month>[a-z]{3,9})[ \t]+(?P<day>[0-9]{1,2})(?P<ordinal>st|nd|rd|th)?,[ \t]+"
    r"(?P<year>[0-9]{4})[ \t]+(?P<hour>[0-9]{1,2}):(?P<minute>[0-9]{2})[ \t]+(?P<ampm>[AP]M))"
    r"(?:[ \t]*(?P<zone>[+-][0-9]{2}:?[0-9]{2}|[A-Za-z_]+(?:/[\w+-]+)+|[A-Za-z]{1,8})\b)?"
    r"(?![\w+-]))", re.I | re.ASCII)


def _zone(token):
    if "/" in token:
        return ZoneInfo(token)
    if token.upper() in _OFFSETS:
        return timezone(timedelta(hours=_OFFSETS[token.upper()]))
    if token[0] in "+-":
        hours, minutes = int(token[1:3]), int(token[-2:])
        if hours > 23 or minutes > 59:
            raise ValueError
        sign = 1 if token[0] == "+" else -1
        return timezone(sign * timedelta(hours=hours, minutes=minutes))
    return None


def parse_retry_time(text, now=None):
    """Return (explicit epoch or None, source). Missing deadlines use policy defaults."""
    now = int(time.time() if now is None else now)
    match = _RETRY.search(text)
    if not match:
        return None, "default"
    try:
        if match["epoch"]:
            ts = int(match["epoch"][:10])
            source = "epoch"
        elif match["delay"]:
            ts = now + int(match["delay"])
            source = "retry_after"
        else:
            if match["iso"]:
                dt = datetime.fromisoformat(match["iso"][:10] + "T" + match["iso"][11:])
                source = "iso8601"
            else:
                hour = int(match["hour"])
                if not 1 <= hour <= 12:
                    raise ValueError
                hour = hour % 12 + (12 if match["ampm"].upper() == "PM" else 0)
                month = _MONTH_NUMBER.get(match["month"].lower())
                if not month:
                    raise ValueError
                dt = datetime(int(match["year"]), month, int(match["day"]),
                              hour, int(match["minute"]))
                source = "explicit_timezone"
            token = match["zone"]
            if token:
                tz = _zone(token)
                if tz is None:
                    return None, "default_ambiguous_tz:" + token.upper()
                dt = dt.replace(tzinfo=tz)
            elif match["iso"] or match["ordinal"] or len(match["month"]) != 3 or not re.match(
                    r"try[ \t]+again[ \t]+at\b", match[0], re.I):
                return None, "default"
            else:
                source = "cli_local_time"
            ts = int(dt.timestamp())
    except (ValueError, OSError, OverflowError, ZoneInfoNotFoundError):
        return None, "default"
    return max(now + MIN_EXPLICIT_RETRY_SEC, min(ts, now + MAX_COOLDOWN_SEC)), source


_ORDER = ("non_retryable", "hard_auth", "soft_quota", "transient_server", "unknown")
_STATUS = re.compile(
    r"(?:\b(?:http(?:/[0-9.]+)?|status(?:[ _]code)?|code|auth error)[ \t:=]+|^)"
    r"(401|402|403|429|5[0-9]{2})\b|"
    r"\b(401|402|403|429|5[0-9]{2})[ \t]+(?:unauthorized|payment required|forbidden|"
    r"too many requests|internal server error|bad gateway|service unavailable|gateway timeout)\b", re.I)
_MODEL = re.compile(r"""\bfor[ \t]+model[ \t]+['"\x60]?([A-Za-z0-9_.:/-]+)""", re.I)
_MCP = re.compile(r"\bmcp[ _:-]+(?:oauth|server|tool|auth|client)|third[ _-]party[ _-]oauth|"
                  r"(?:github|google|slack)[ _-]oauth|\boauth\b.*\bmcp\b", re.I)
_NON_RETRY = (
    ("context_window_exceeded", r"context window(?: size)? (?:exceeded|limit)|exceeds?.*context window|context length exceeded|ran out of room in .*context window"),
    ("session_budget_exceeded", r"session budget exceeded"),
    ("model_not_found", r"model not found|model .*does not exist|unknown model"),
    ("invalid_config", r"invalid (?:config|flag|argument|option)|unknown (?:flag|option|configuration field)|unexpected argument|error loading config|invalid value .* for"),
    ("policy", r"\bsandbox\b|\bpolicy (?:denied|violation|error|rejection)|blocked by .*policy|violates .*policy"),
)
# Backend compatibility codes can accompany a 403 that would otherwise be generic.
_DEACTIVATION = re.compile(r"\b(deactivated workspace|workspace deactivated|account deactivated|"
                           r"account suspended|billing not active)\b")
_SPEND = re.compile(r"\b(workspace owner credits depleted|(?:api key|project|organization) spend limit exceeded)\b")
_PERMANENT = re.compile(r"refresh token (?:was |has been |is )?(?:already used|has already been used|revoked|reused|rejected)|"
                        r"(?:revoked|reused) refresh token|please log out and sign in again|reauthorization required")
_SOFT = (
    ("usage_limit", r"usage limit|you['’]?ve hit your .*limit|out of credits"),
    ("rate_limit_reached", r"rate ?limit(?: reached| exceeded)|too many requests"),
    ("insufficient_quota", r"insufficient quota"),
    ("not_logged_in", r"not logged in"),
    ("refresh_failed", r"failed to refresh token|token could not be refreshed"),
    ("token_expired", r"token (?:has )?expired|authentication (?:failed|required|error)"),
)
_SERVER = ("server_overloaded", "http_connection_failed", "response_stream_connection_failed",
           "internal_server_error")


def _classify(message, codes=(), status=None):
    # Use only explicitly selected fields. Never search a serialized event.
    raw = " ".join((*codes, message))
    if status is None:
        match = _STATUS.search(raw)
        if match:
            status = int(match[1] or match[2])
    text = re.sub(r"[_-]+", " ", raw.lower())

    def result(category, reason, scope="account"):
        return DiagnosticResult(category, reason, scope, status)

    if _MCP.search(raw):
        return result("non_retryable", "third_party")
    for reason, pattern in _NON_RETRY:
        if re.search(pattern, text):
            return result("non_retryable", reason)
    deactivated = _DEACTIVATION.search(text)
    spend = _SPEND.search(text)
    if status == 403 and not (deactivated or spend):
        return result("non_retryable", "forbidden")
    if deactivated:
        return result("hard_auth", deactivated[1].replace(" ", "_"))
    if spend:
        scope = {"project": "project", "organization": "org"}.get(spend[1].split()[0], "account")
        return result("hard_auth", spend[1].replace(" ", "_"), scope)
    if _PERMANENT.search(text):
        return result("hard_auth", "refresh_token_revoked_or_reused")
    if status in (401, 402):
        return result("hard_auth", "unauthorized" if status == 401 else "payment_required")
    for reason, pattern in _SOFT:
        if re.search(pattern, text):
            model = _MODEL.search(message) if reason == "usage_limit" else None
            scope = "model:" + model[1].rstrip(".,:") if model else "account"
            return result("soft_quota", reason, scope)
    if status == 429:
        return result("soft_quota", "rate_limit_reached")
    for reason in _SERVER:
        if reason.replace("_", " ") in text:
            return result("transient_server", reason)
    if status and 500 <= status < 600:
        return result("transient_server", "server_error")
    return DiagnosticResult()


def _structured(event):
    """Extract scalar fields from terminal events and tagged CodexErrorInfo variants."""
    error = event.get("error")
    envelopes = [error, event] if isinstance(error, dict) else [event]
    messages = [error] if isinstance(error, str) else []
    codes = []
    status = None
    fields = list(envelopes)
    for envelope in envelopes:
        info = envelope.get("codex_error_info", envelope.get("codexErrorInfo"))
        if isinstance(info, str):
            codes.append(info)
        elif isinstance(info, dict):
            fields.append(info)
            if isinstance(info.get("type"), str):
                codes.append(info["type"])
            for tag, detail in info.items():
                if isinstance(detail, dict):
                    codes.append(tag)
                    fields.append(detail)
    for field in fields:
        message, code = field.get("message"), field.get("code")
        if isinstance(message, str):
            messages.append(message)
        if isinstance(code, str):
            codes.append(code)
        for key in ("http_status", "http_status_code", "httpStatusCode", "status_code",
                    "statusCode", "status", "code"):
            value = field.get(key)
            if (status is None and isinstance(value, (str, int))
                    and re.fullmatch(r"[45][0-9]{2}", str(value))):
                status = int(value)
    codes = [re.sub(r"(?<=[a-z])(?=[A-Z])", "_", code) for code in codes]
    message = "\n".join(messages)
    return _classify(message, codes, status), message


_ACTIONS = ("command_execution", "file_change", "mcp_tool_call")


def _progress(event):
    kind = event.get("type")
    item = event.get("item")
    action = isinstance(item, dict) and item.get("type") in _ACTIONS
    completed = kind == "turn.completed" or (kind == "item.completed" and action)
    pending = kind in ("item.started", "item.updated") and action
    return completed, pending


def _event(line):
    try:
        value = json.loads(line)
        return value if isinstance(value, dict) else None
    except (ValueError, RecursionError):
        return None


_ERROR = re.compile(r"^(?:\d{4}-\d\d-\d\dT\S+[ \t]+)?(?:error|fatal)[ \t]*:[ \t]*", re.I)
_CODEX_LOG = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z[ \t]+ERROR[ \t]+codex_[a-z0-9_:]+:[ \t]*", re.I)
_SECTION = re.compile(r"^(user|prompt(?=:)|assistant|thinking|reasoning|exec|codex|tool(?: output)?|"
                      r"command_execution|file_change|mcp_tool_call|system)(?::.*)?$", re.I)
_QUOTED = re.compile(r"""^(?:[>"'\x60|]|(?:quoted |example|prompt|user|assistant|tool output)\b)""", re.I)


class _Transcript:
    """Track human exec sections. Only unquoted diagnostic lines may leave user text."""
    def __init__(self):
        self.section = ""
        self.header = False
        self.user_text = False
        self.quoted = False
        self.fenced = False

    def diagnostic(self, line, stderr):
        s = line.strip()
        if s.startswith("\x60\x60\x60"):
            self.fenced = not self.fenced
            return None
        if self.fenced:
            return None
        if s == "--------":
            self.header = not self.header
            self.section = ""
            return None
        if self.header:
            return None
        section = _SECTION.fullmatch(s)
        if section:
            self.section = section[1].lower()
            self.user_text = self.quoted = False
            return None
        if not s:
            return None
        prefix = _ERROR.match(s)
        codex_log = _CODEX_LOG.match(line) if stderr and self.section not in ("user", "prompt") else None
        if codex_log and not _QUOTED.match(s) and self.section not in ("codex", "assistant", "thinking", "reasoning"):
            self.section = "system"
            return s[codex_log.end():]
        if self.section in ("user", "prompt"):
            if not prefix or not self.user_text or self.quoted or line[0].isspace():
                self.user_text = True
                self.quoted |= bool(re.search(r"\b(?:quot\w*|example|sample|logs?|diagnostic)\b|:$", s, re.I))
                return None
        elif self.section and self.section != "system":
            return None
        if _QUOTED.match(s):
            return None
        if prefix:
            self.section = "system"
            return s[prefix.end():]
        if stderr:
            return s
        return None


def classify_attempt_files(stdout_path, stderr_path, is_json=False, now=None):
    """Each stream is opened once. Keep the strongest evidence, never raw output."""
    now = int(time.time() if now is None else now)
    best = DiagnosticResult()
    completed = uncertain = False
    for path, stderr in ((stdout_path, False), (stderr_path, True)):
        if not path:
            continue
        transcript = _Transcript()
        previous_limit = False
        try:
            with open(path, encoding="utf-8", errors="replace") as stream:
                for line in stream:
                    stripped = line.strip()
                    if not stripped:
                        continue
                    continuation, previous_limit = previous_limit, False
                    if (is_json and not stderr) or stripped.startswith("{"):
                        if transcript.section not in ("", "system") or transcript.fenced or transcript.header:
                            continue
                        event = _event(stripped)
                        if event is None:
                            uncertain |= is_json and not stderr
                            continue
                        done, pending = _progress(event)
                        completed |= done
                        uncertain |= pending
                        if event.get("type") not in ("error", "turn.failed"):
                            continue
                        candidate, message = _structured(event)
                    else:
                        message = transcript.diagnostic(line, stderr)
                        if transcript.section in ("exec", "tool", "tool output", "command_execution",
                                                  "file_change", "mcp_tool_call"):
                            uncertain = True
                        if not message:
                            continue
                        candidate = _classify(message)
                        if (continuation and candidate.category == "unknown"
                                and re.match(r"^(?:retry-after|try[ \t]+again)\b", message, re.I)):
                            candidate = best
                    rank = _ORDER.index(candidate.category) - _ORDER.index(best.category)
                    if candidate.category in ("hard_auth", "soft_quota"):
                        previous_limit = rank <= 0
                        until, source = parse_retry_time(message, now)
                        candidate = replace(candidate, explicit_retry_until=until, retry_source=source)
                    better_retry = ((candidate.explicit_retry_until or 0) > (best.explicit_retry_until or 0)
                                    or (best.retry_source == "default" and candidate.retry_source != "default"))
                    if rank < 0 or (rank == 0 and better_retry):
                        best = candidate
        except OSError:
            uncertain = True
    return replace(best, completed_side_effects=completed,
                   has_unconfirmed_progress=uncertain and not completed)


def detect_completed_side_effects(stdout_path, is_json, worktree_path=None, base_commit=None):
    """True also blocks replay if the requested git or capture checks fail."""
    if is_json:
        try:
            with open(stdout_path, encoding="utf-8", errors="replace") as stream:
                for line in stream:
                    if not line.strip():
                        continue
                    event = _event(line)
                    if event is None or any(_progress(event)):
                        return True
        except (OSError, TypeError):
            return True
    if worktree_path is not None:
        def git(*args):
            return subprocess.check_output(["git", "--no-optional-locks", *args],
                                           cwd=worktree_path, stderr=subprocess.DEVNULL,
                                           timeout=10).strip()
        try:
            if git("status", "--porcelain", "--untracked-files=normal"):
                return True
            if base_commit and git("rev-parse", "HEAD") != base_commit.encode("ascii"):
                return True
        except (OSError, subprocess.SubprocessError, UnicodeError):
            return True
    return False
