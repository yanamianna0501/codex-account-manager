"""Best-effort, content-free observations of individual worker attempts."""

from dataclasses import asdict, dataclass, field
from datetime import datetime
import heapq
import json
import os
from pathlib import Path
import re
import secrets
import stat
from typing import Optional

from . import discovery, paths, publish


@dataclass
class AttemptTelemetry:
    slot: str
    identity: str
    mode: str
    exit_code: int
    outcome: str
    json_stream: bool
    retry_count: int
    schema_version: int = field(default=1, init=False)
    kind: str = field(default="attempt_telemetry", init=False)
    timestamp: str = field(init=False, default_factory=publish.timestamp)
    attempt_id: str = field(init=False, default_factory=lambda: secrets.token_hex(16))
    account_ref: Optional[str] = None
    duration_ms: Optional[int] = None
    ttft_ms: Optional[int] = None
    requested_model: Optional[str] = None
    observed_model: Optional[str] = None
    requested_effort: Optional[str] = None
    observed_effort: Optional[str] = None
    service_tier: Optional[str] = None
    provider: Optional[str] = None
    input_tokens: Optional[int] = None
    cached_input_tokens: Optional[int] = None
    output_tokens: Optional[int] = None
    reasoning_tokens: Optional[int] = None
    total_tokens: Optional[int] = None
    turn_completed: Optional[bool] = None
    http_status: Optional[int] = None
    classification: Optional[str] = None
    evidence_source: str = "attempt_metadata"
    model_mismatch: bool = False
    effort_mismatch: bool = False
    fallback_detected: bool = False


_IDENTIFIER = re.compile(r"[A-Za-z0-9._:/-]{1,80}")
_TRANSCRIPT = re.compile(
    rb"(?:user|prompt|assistant|codex|thinking|reasoning|exec|tool(?: output)?|"
    rb"command_execution|file_change|mcp_tool_call)(?:\s*:.*)?", re.I)
_LINE_LIMIT = 64 * 1024
_STREAM_LIMIT = 4 * 1024 * 1024
_FALLBACK = {"model.fallback", "model.reroute", "model.rerouted", "model_fallback",
             "model_reroute", "model_rerouted", "turn.fallback", "turn.rerouted", "fallback", "reroute"}
_DELTAS = {"response.output_text.delta", "agent_message.delta"}
_EVENTS = _FALLBACK | _DELTAS | {
    "thread.started", "turn.started", "turn.completed", "turn.failed", "error",
    "response.created", "response.completed", "response.failed", "usage",
}


def _identifier(value):
    return value if isinstance(value, str) and _IDENTIFIER.fullmatch(value) else None


def _number(value):
    return value if type(value) is int and 0 <= value < 2**63 else None


def _object(value):
    return value if isinstance(value, dict) else {}


def _events(path):
    """Read whole JSONL records only. Never parse a suffix of an oversized line."""
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, "rb") as stream:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                return
            remaining = _STREAM_LIMIT
            skipping = fenced = False
            for _ in range(16384):
                line = stream.readline(min(remaining, _LINE_LIMIT + 1))
                if not line:
                    break
                remaining -= len(line)
                if skipping or len(line) > _LINE_LIMIT or not remaining:
                    skipping = not line.endswith(b"\n")
                    continue
                line = line.strip()
                if line.startswith((b"```", b"~~~")):
                    fenced = not fenced
                if fenced:
                    continue
                if not line.startswith(b"{"):
                    if _TRANSCRIPT.fullmatch(line):
                        break  # Human transcripts can quote perfectly valid events.
                    continue
                try:
                    event = json.loads(line.decode("utf-8"))
                except (ValueError, RecursionError):
                    continue
                kind = _object(event).get("type")
                if isinstance(kind, str) and kind in _EVENTS:
                    yield event
    except OSError:
        pass


def _event_time(event):
    if _number(event.get("timestamp_ms")) is not None:
        return event["timestamp_ms"]
    stamp = event.get("timestamp")
    if isinstance(stamp, str) and len(stamp) <= 40:
        try:
            instant = datetime.fromisoformat(stamp.replace("Z", "+00:00"))
            if instant.tzinfo:
                return round(instant.timestamp() * 1000)
        except (ValueError, OverflowError, OSError):
            pass


def _observe(record, data):
    # No recursive search. Items, messages, errors, headers and tool payloads
    # can all contain convincing copies of the same field names.
    for source, target in (("model", "observed_model"), ("effort", "observed_effort"),
                           ("reasoning_effort", "observed_effort"), ("service_tier", "service_tier"),
                           ("provider", "provider"), ("model_provider", "provider")):
        value = _identifier(data.get(source))
        if value:
            setattr(record, target, value)
    if any(data.get(key) is True for key in ("fallback", "fallback_detected", "model_fallback",
                                              "reroute", "rerouted", "model_rerouted", "reroute_detected")):
        record.fallback_detected = True
    if _number(data.get("ttft_ms")) is not None:
        record.ttft_ms = data["ttft_ms"]
    usage = _object(data.get("usage"))
    for key in ("input_tokens", "cached_input_tokens", "output_tokens", "reasoning_tokens", "total_tokens"):
        value = usage.get(key)
        if key == "reasoning_tokens" and value is None:
            value = _object(usage.get("output_tokens_details")).get(key)
        if key == "cached_input_tokens" and value is None:
            value = _object(usage.get("input_tokens_details")).get("cached_tokens")
        if _number(value) is not None:
            setattr(record, key, value)
    for source in (data, _object(data.get("error"))):
        for key in ("http_status", "http_status_code", "status_code", "status"):
            status = _number(source.get(key))
            if status and 100 <= status <= 599:
                record.http_status = status
                break


def parse_events(record, *streams):
    for path in streams:
        started = None
        for event in _events(path):
            kind = event["type"]
            record.evidence_source = "codex_json_events"
            if kind == "turn.started":
                started = _event_time(event)
            elif kind in _DELTAS and started is not None and record.ttft_ms is None:
                first = _event_time(event)
                if first is not None and first >= started:
                    record.ttft_ms = first - started
            elif kind in ("turn.completed", "turn.failed"):
                record.turn_completed = kind == "turn.completed"
            elif kind in _FALLBACK:
                record.fallback_detected = True
            _observe(record, event)
            if isinstance(event.get("response"), dict):
                _observe(record, event["response"])

    def differs(requested, observed):
        return bool(requested and observed and requested.casefold() != observed.casefold())

    record.model_mismatch = differs(record.requested_model, record.observed_model)
    record.effort_mismatch = differs(record.requested_effort, record.observed_effort)
    record.fallback_detected |= record.model_mismatch or record.effort_mismatch


def _account_ref(layout, slot):
    index = paths.read_optional_json_dict(layout.manager_slot_names_file) or {}
    if type(index.get("schemaVersion")) is not int or index["schemaVersion"] != 1:
        return None
    entries = _object(index.get("slots"))
    for name in slot.names:
        entry = _object(entries.get(name))
        ref = _identifier(entry.get("accountRef", entry.get("accountName")))
        if ref:
            return ref


def collect(layout, slot, args, attempt, result, retry_count):
    """Snapshot the worker result before publication or dispatch diagnostics."""
    if layout.env.get("CODEX_TELEMETRY_ENABLED", "1") == "0":
        return None
    try:
        metadata = {} if args.profile else slot.metadata or discovery.read_metadata(slot.home)
        outcome = ("interrupted" if result.interrupted or result.child_signal else
                   "timeout" if result.timeout else "failed" if result.code else "ok")
        record = AttemptTelemetry(
            slot=slot.name, identity=slot.identity, mode=attempt.mode, exit_code=result.code,
            outcome=outcome, json_stream=args.json, retry_count=retry_count,
            duration_ms=round(attempt.duration * 1000),
            account_ref=None if args.home else _account_ref(layout, slot),
            requested_model=_identifier(args.model or metadata.get("model")),
            requested_effort=_identifier(args.effort or metadata.get("model_reasoning_effort")),
            service_tier=_identifier(metadata.get("service_tier")),
            provider=_identifier(metadata.get("model_provider")))
        if args.json:
            parse_events(record, attempt.stdout, attempt.stderr)
        return record
    except Exception:
        # Telemetry must never participate in dispatch error handling.
        return None


def _files(layout):
    paths.reject_symlink(layout.state_dir)
    if not paths.reject_symlink(layout.log_dir):
        return
    with os.scandir(layout.log_dir) as entries:
        for entry in entries:
            if entry.name.startswith("telemetry_") and entry.name.endswith(".json"):
                try:
                    info = entry.stat(follow_symlinks=False)
                except OSError:
                    continue
                if stat.S_ISREG(info.st_mode):
                    yield info.st_mtime_ns, Path(entry.path)


def list_telemetry(layout):
    """Return regular telemetry paths newest first, without opening any payload."""
    return [path for _, path in sorted(_files(layout), reverse=True)]


def _prune(layout):
    raw = layout.env.get("CODEX_TELEMETRY_MAX_FILES", "500")
    limit = int(raw) if re.fullmatch(r"[1-9][0-9]{0,5}", raw) else 500
    newest = []
    removed = 0
    for item in _files(layout):
        if len(newest) < limit:
            heapq.heappush(newest, item)
            continue
        _, path = heapq.heappushpop(newest, item)
        path.unlink(missing_ok=True)
        removed += 1
        if removed >= 512:
            break


def write_telemetry(layout, record, attempt):
    """Reuse the dispatcher's final diagnostic labels without classifying twice."""
    if record is None or layout.env.get("CODEX_TELEMETRY_ENABLED", "1") == "0":
        return None
    try:
        data = asdict(record)
        data["classification"] = _identifier(attempt.classification)
        if _number(attempt.http_status) is not None and 100 <= attempt.http_status <= 599:
            data["http_status"] = attempt.http_status
        for key in ("account_ref", "requested_model", "observed_model", "requested_effort",
                    "observed_effort", "provider", "service_tier"):
            data[key] = _identifier(data[key])
        if data["evidence_source"] not in ("attempt_metadata", "codex_json_events", "rollout_correlated"):
            return None
        paths.ensure_private_dir(layout.state_dir)
        directory = paths.ensure_private_dir(layout.log_dir)
        stamp = record.timestamp.replace(":", "").replace("-", "").replace("+0000", "Z")
        dest = directory / f"telemetry_{stamp}_{record.attempt_id}.json"
        paths.atomic_write_text(dest, json.dumps(data, allow_nan=False) + "\n", fsync=False)
        _prune(layout)
        return dest
    except Exception:
        # No warnings on either worker stream, even on full or read-only disks.
        return None
