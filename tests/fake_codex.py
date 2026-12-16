#!/usr/bin/env python3
"""Isolated protocol fixture. No credential storage."""
import json
import os
import signal
import subprocess
import sys
import time
from pathlib import Path

home = Path(os.environ["CODEX_HOME"])
assert "CODEX_THREAD_ID" not in os.environ
assert "CLI_WORKER_DISPATCH_ACTIVE" not in os.environ
if sys.argv[1:] == ["--version"]:
    print("codex-cli 0.177.3")
    sys.exit()
assert home.parent == Path(os.environ["HOME"])
if sys.argv[1:] == ["app-server", "daemon", "restart"]:
    assert home.name == ".codex"
    assert "OPENAI_API_KEY" not in os.environ
    (home / "daemon-restarted").touch()
    print("private daemon output")
    sys.exit(int((home / "daemon-error").exists()))
if sys.argv[1:] == ["login", "status"]:
    sys.exit(int((home / "logged-out").exists()))
assert sys.argv[1:] == ["app-server", "--listen", "stdio://"]
(home / "pid").write_text(str(os.getpid()))
if (home / "timeout").exists():
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    child = subprocess.Popen([sys.executable, "-c", "import time;time.sleep(30)"])
    (home / "child").write_text(str(child.pid))
    time.sleep(30)
if (home / "fail").exists():
    sys.exit(1)


def send(**msg):
    print(json.dumps({"jsonrpc": "2.0", **msg}), flush=True)


stage = 0
for line in sys.stdin:
    msg = json.loads(line)
    m = msg["method"]
    p = msg.get("params")
    with (home / "calls").open("a") as out:
        print(line.strip(), file=out)
    assert msg["jsonrpc"] == "2.0"
    if stage == 0:
        assert m == "initialize"
        assert p["capabilities"] is None
        assert set(p["clientInfo"]) == {"name", "title", "version"}
        result = dict(userAgent="fake", codexHome=str(home), platformFamily="unix", platformOs="macos")
    elif stage == 1:
        assert m == "initialized" and "id" not in msg and "params" not in msg
        stage += 1
        continue
    elif m == "account/read":
        assert p == {"refreshToken": False} and p["refreshToken"] is False
        result = dict(account=dict(type="chatgpt", email="test@example.invalid", planType="business",
                                   workspaceName="示例团队"), userId="1", requiresOpenaiAuth=True)
        if (home / "logged-out").exists():
            result["account"] = None
    elif m == "account/rateLimits/read":
        assert p == {"excludeResetCreditDetails": False}
        if (home / "no-limits").exists():
            send(id=msg["id"], error={"code": -1, "message": "offline"})
            continue
        pool = dict(limitId="codex", primary=dict(windowDurationMins=10080, usedPercent=88, resetsAt=2000000000),
                    secondary=dict(windowDurationMins=300, usedPercent=30, resetsAt=2000000000),
                    credits=dict(hasCredits=True, unlimited=False, balance="25"),
                    planType="business", spendControlReached=False, individualLimit={"remainingPercent": 10},
                    rateLimitReachedType=None)
        other = dict(limitId="extra", primary=dict(windowDurationMins=30, usedPercent=70))
        result = dict(rateLimits=pool, rateLimitsByLimitId={"codex": pool, "extra": other},
                      rateLimitResetCredits=dict(availableCount=2), ordinaryUsageAllowed=None)
    elif m == "account/usage/read":
        assert p == {}
        if (home / "usage-error").exists():
            send(id=msg["id"], error={"code": -1, "message": "unavailable"})
            continue
        result = dict(summary=dict(lifetimeTokens=75300000, peakDailyTokens=1300000,
                                   longestRunningTurnSec=1039, currentStreakDays=3, longestStreakDays=7),
                      dailyUsageBuckets=[dict(startDate="2026-12-10", tokens=12345)])
    elif m == "account/login/start":
        assert list(p) == ["type"]
        result = dict(type=p["type"], loginId="login-1")
        if p["type"] == "chatgpt":
            result.update(authUrl="https://example.invalid/authorize")
        else:
            assert p["type"] == "chatgptDeviceCode"
            result.update(verificationUrl="https://example.invalid/device", userCode="EXAMPLE")
        send(id=msg["id"], result=result)
        send(method="account/updated", params=dict(authMode="chatgpt", planType="plus", reason=None))
        if not (home / "pending").exists():
            if not (home / "login-error").exists():
                (home / "logged-out").unlink(missing_ok=True)
            send(method="account/login/completed",
                 params=dict(loginId="login-1", success=not (home / "login-error").exists(), error=None))
        continue
    elif m == "account/login/cancel":
        assert p == {"loginId": "login-1"}
        result = dict(status="canceled")
    elif m == "account/logout":
        assert "params" not in msg
        if (home / "logout-error").exists():
            send(id=msg["id"], error={"code": -1, "message": "logout failed"})
            continue
        (home / "logged-out").touch()
        result = {}
    else:
        raise AssertionError(m)
    stage += 1
    send(id=msg["id"], result=result)
