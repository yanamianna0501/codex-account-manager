import json
import os
import time
from unittest.mock import patch

from codex_manager.codex_rpc import (LoginSessionManager, logout_slot, normalize_limits,
                                     probe_slot, rollout_cache)
from codex_manager.paths import Forbidden
from support import Isolated


def await_status(manager, session):
    for _ in range(100):
        data=manager.get_session(session["sessionId"])
        if data["status"] != "pending":
            return data
        time.sleep(.03)
    raise AssertionError("session did not complete")


class RpcTests(Isolated):
    def setUp(self):
        super().setUp()
        self.finished=[]
        self.sessions=LoginSessionManager(self.binary,self.finished.append)
        self.addCleanup(self.sessions.shutdown_all)

    def test_probe(self):
        data=probe_slot(self.a,self.binary)
        self.assertTrue(data["loggedIn"])
        self.assertEqual(data["account"]["workspaceName"],"示例团队")
        self.assertEqual(data["source"],"rpc")
        self.assertEqual(data["rateLimits"]["weekly"]["usedPercent"],88)
        self.assertEqual(data["rateLimits"]["fiveHour"]["usedPercent"],30)
        self.assertEqual(data["rateLimits"]["credits"]["balance"],"25")
        self.assertIsNone(data["ordinaryUsageAllowed"])
        self.assertEqual(data["rateLimitResetCredits"]["availableCount"],2)
        self.assertEqual(data["rateLimitsByLimitId"]["extra"]["otherWindows"][0]["usedPercent"],70)
        self.assertEqual(data["usage"]["summary"]["lifetimeTokens"],75300000)
        self.assertEqual(data["usage"]["dailyUsageBuckets"][0]["tokens"],12345)
        calls=[json.loads(line) for line in (self.a/"calls").read_text().splitlines()]
        self.assertEqual([c["method"] for c in calls],["initialize","initialized","account/read",
                                                       "account/rateLimits/read","account/usage/read"])
        self.assertIs(calls[2]["params"]["refreshToken"],False)
        (self.a/"usage-error").touch()
        again=probe_slot(self.a,self.binary)
        self.assertEqual(again["source"],"rpc")
        self.assertIsNone(again["usage"])
        self.assertDead(self.a/"pid")

    def test_multiple_pools_no_mixing(self):
        pool={"primary":{"windowDurationMins":300,"usedPercent":4}}
        only=normalize_limits({"rateLimitsByLimitId":{"codex":pool}})
        self.assertEqual(only["rateLimits"]["fiveHour"]["usedPercent"],4)
        both=normalize_limits({"rateLimits":{"limitId":"other","primary":{"windowDurationMins":10080}},
                               "rateLimitsByLimitId":{"codex":pool}})
        self.assertIsNone(both["rateLimits"]["fiveHour"])

    def test_login_complete_and_failure(self):
        for mode,field in (("chatgpt","authUrl"),("chatgptDeviceCode","verificationUrl")):
            result=self.sessions.start_login("acc2",self.b,mode)
            self.assertTrue(result[field].startswith("https://"))
            if mode=="chatgptDeviceCode":
                self.assertEqual(result["userCode"],"EXAMPLE")
            data=await_status(self.sessions,result)
            self.assertEqual(data["status"],"completed")
            self.assertNotIn("userCode",data)
            self.assertEqual(data["authMode"],"chatgpt")
            self.assertDead(self.b/"pid")
        self.assertEqual(self.finished,["acc2","acc2"])
        (self.b/"login-error").touch()
        result=self.sessions.start_login("acc2",self.b)
        self.assertEqual(await_status(self.sessions,result)["status"],"failed")

    def test_login_cancel_ttl_shutdown(self):
        (self.b/"pending").touch()
        result=self.sessions.start_login("acc2",self.b)
        data=self.sessions.cancel_session(result["sessionId"])
        self.assertEqual(data["status"],"canceled")
        self.assertIn("account/login/cancel",(self.b/"calls").read_text())
        self.assertDead(self.b/"pid")
        self.sessions.ttl=.1
        result=self.sessions.start_login("acc2",self.b)
        self.assertEqual(await_status(self.sessions,result)["status"],"canceled")
        self.sessions.ttl=600
        result=self.sessions.start_login("acc2",self.b)
        self.sessions.shutdown_all()
        self.assertEqual(self.sessions.get_session(result["sessionId"])["status"],"canceled")
        self.assertDead(self.b/"pid")

    def test_logout_and_primary(self):
        for mode in ("chatgpt","chatgptDeviceCode"):
            logout_slot(self.a,self.binary)
            self.assertFalse(probe_slot(self.a,self.binary)["loggedIn"])
            result=self.sessions.start_login("acc1",self.a,mode)
            self.assertEqual(await_status(self.sessions,result)["status"],"completed")
            self.assertTrue(probe_slot(self.a,self.binary)["loggedIn"])
        for slot,path in (("alias",self.alias),("alias",self.a),("acc1",self.b)):
            with self.assertRaises(Forbidden):
                logout_slot(path,self.binary,slot=slot)
            with self.assertRaises(Forbidden):
                self.sessions.start_login(slot,path)
        logout_slot(self.b,self.binary)
        self.assertFalse(probe_slot(self.b,self.binary)["loggedIn"])

    def assertDead(self,path):
        pid=int(path.read_text())
        for _ in range(60):
            try:
                os.kill(pid,0)
            except ProcessLookupError:
                return
            time.sleep(.02)
        self.fail(f"live pid {pid}")

    def test_timeout_process_group(self):
        (self.b/"timeout").touch()
        start=time.monotonic()
        data=probe_slot(self.b,self.binary,timeout=.6)
        self.assertLess(time.monotonic()-start,2)
        self.assertIn("超时",data["warning"])
        self.assertDead(self.b/"pid")
        self.assertDead(self.b/"child")

    @patch("codex_manager.codex_rpc.time.time", return_value=1767225660)  # 2026-01-01 00:01 UTC
    def test_rollout_and_status(self, _clock):
        root=self.c/"sessions/2026/01/01"
        root.mkdir(parents=True)
        path=root/"rollout-a.jsonl"
        def event(n):
            return json.dumps(dict(type="event_msg",timestamp="2026-01-01T00:00:00Z",
                payload=dict(type="token_count",rate_limits=None if n is None else
                             dict(primary=dict(used_percent=n,window_minutes=10080,resets_at=2000),
                                  credits=dict(has_credits=True),plan_type="plus"))))
        path.write_text("\n".join([event(5), event(20.25),event(None),"{broken"]))
        (root/"rollout-new.jsonl").write_text(event(None))
        (root/"rollout-link.jsonl").symlink_to(path)
        self.assertEqual(rollout_cache(self.c)["rateLimits"]["credits"]["hasCredits"],True)
        (self.c/"fail").touch()
        data=probe_slot(self.c,self.binary)
        self.assertTrue(data["loggedIn"])
        self.assertEqual(data["source"],"rollout_cache")
        self.assertEqual(data["snapshotTimestamp"],"2026-01-01T00:00:00Z")
        self.assertEqual(data["rateLimits"]["weekly"]["usedPercent"],20.25)
        (self.c/"fail").unlink()
        (self.c/"no-limits").touch()
        self.assertEqual(probe_slot(self.c,self.binary)["account"]["type"],"chatgpt")
