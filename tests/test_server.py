import hashlib
import http.client
import json
import os
import socket
import stat
import sys
import threading
import time
from dataclasses import replace
from types import SimpleNamespace
from unittest.mock import patch

from codex_manager.codex_rpc import logout_slot
from codex_manager.dispatch_state import DispatchState
from codex_manager.server import Handler, Server
from codex_manager.service import Service
from support import Isolated


class HttpTests(Isolated):
    def setUp(self):
        super().setUp()
        self.svc=Service(self.paths)
        try:
            self.server=Server(("127.0.0.1",0),self.svc)
        except PermissionError:
            # In a no-bind sandbox, exercise HTTP framing and the same handler
            # over a connected pair. No bypasses in the production server.
            self.server=SimpleNamespace(service=self.svc,server_port=4319)
            self.host="127.0.0.1:4319"
            self.addCleanup(self.svc.close)
            return
        self.host="127.0.0.1:"+str(self.server.server_port)
        self.thread=threading.Thread(target=self.server.serve_forever,kwargs={"poll_interval":.01})
        self.thread.start()
        self.addCleanup(self.close)

    def close(self):
        self.server.shutdown()
        self.thread.join()
        self.server.server_close()

    def call(self,path,method="GET",body=None,status=200,headers=None):
        conn=http.client.HTTPConnection("127.0.0.1",self.server.server_port,timeout=8)
        worker=None
        if not isinstance(self.server,Server):
            conn.sock,peer=socket.socketpair()
            conn.sock.settimeout(8)
            def serve():
                with peer:
                    Handler(peer,("127.0.0.1",12345),self.server)
            worker=threading.Thread(target=serve)
            worker.start()
        opts={"Host":self.host,"Content-Type":"application/json"}
        if headers is None and method!="GET":
            opts["Origin"]="http://"+self.host
        opts.update(headers or {})
        try:
            conn.request(method,path,None if body is None else json.dumps(body),opts)
            response=conn.getresponse()
            data=response.read()
            self.assertEqual(response.status,status,(path,data[:240]))
            self.assertIn("no-store",response.getheader("Cache-Control"))
            if response.getheader("Content-Type").startswith("application/json"):
                return json.loads(data)
            return data.decode()
        finally:
            conn.close()
            if worker:
                worker.join()

    def test_loopback_origin_host(self):
        with self.assertRaises(ValueError):
            Server(("0.0.0.0",0),self.svc)
        for method in ("POST","PUT","PATCH","DELETE"):
            for headers in ({},{"Origin":"null"},{"Origin":"http://outside.invalid"},
                            {"Origin":"http://127.0.0.1:1"},{"Host":"outside.invalid","Origin":"http://outside.invalid"}):
                self.call("/api/routing/auto",method,{},403,headers)
        self.call("/api/health",status=403,headers={"Host":"127.0.0.1.evil.invalid"})
        self.call("/api/overview",status=403,headers={"Sec-Fetch-Site":"cross-site"})
        self.assertTrue(self.call("/api/health")["ok"])
        self.assertIn("账号管理",self.call("/"))
        self.assertIn("render",self.call("/js/app.js"))
        self.call("/../app.py",status=404)
        self.call("/api/slots/..%2fetc/config",status=400)

    def test_sentinel_and_primary_alias_guards(self):
        # A mode-000 kernel FIFO is born inaccessible. No open or chmod, even at setup.
        sentinel=self.a/"auth.json"
        os.mkfifo(sentinel,0)
        before=sentinel.lstat()
        self.assertEqual(stat.S_IMODE(before.st_mode),0)
        attempts=[]
        watching=threading.Event()
        def audit(event,args):
            if watching.is_set() and event in ("open","os.chmod","os.remove","os.rename","shutil.copyfile"):
                for arg in args[:2]:
                    if isinstance(arg,(str,bytes)) and os.path.basename(os.fsdecode(arg)).lower()=="auth.json":
                        attempts.append(event)
                        raise AssertionError("forbidden sentinel access")
        sys.addaudithook(audit)
        watching.set()
        try:
            self.assertEqual(len(self.call("/api/overview?refresh=1")["slots"]),3)
            self.assertTrue(self.call("/api/slots/acc1/refresh","POST")["protected"])
            self.call("/api/slots/acc1/config")
            self.call("/api/slots/acc1/config/quick","PUT",{"changes":{"model":"example"}})
            for slot in ("acc1","alias"):
                path="/api/slots/"+slot
                for suffix in ("/login/start","/logout"):
                    msg=self.call(path+suffix,"POST",{},403)
                    self.assertTrue(msg["error"])
                self.call("/api/slots","POST",{"slot":slot},403)
                self.call(path,"DELETE",{},403)
                with patch("codex_manager.service.logout_slot") as logout:
                    self.call(path,"DELETE",{"confirmSlot":slot,"autoLogout":True},403)
                    logout.assert_not_called()
            self.assertEqual(attempts,[])
            after=sentinel.lstat()
            self.assertEqual((before.st_ino,before.st_mode,before.st_ctime_ns),
                             (after.st_ino,after.st_mode,after.st_ctime_ns))
        finally:
            watching.clear()

    def slot_fixture(self):
        self.svc.state = DispatchState(replace(self.paths, priority="acc20, acc2", disabled="acc2\tacc3"))
        s = self.state
        s.priority.write_text("# order\nacc3\n acc2  # first\nacc2 # duplicate\nacc20\nacc1\n")
        s.disabled.write_text("# disabled\nacc2 # manual\n\nacc3 # untouched\nacc2\n")
        s.pref.write_text("acc2\n")
        (s.cooldowns / "acc2").write_text("9999999999\n100\n")
        (s.leases / "acc2@99999999.old.lease").touch()
        (s.leases / "acc20@99999999.old.lease").touch()
        (self.b / "config.toml").write_text('model="old"')
        cfg = self.call("/api/slots/acc2/config/quick","PUT",{"changes":{"model":"new"}})
        self.call("/api/overview")
        self.assertIn("acc2", self.svc.cache)
        return self.paths.manager / "config-backups" / "acc2" / cfg["backups"][0]

    def assert_changed(self, result):
        self.assertTrue(result["ok"])
        self.assertFalse(self.b.exists())
        self.assertNotIn("acc2", self.svc.cache)
        self.assertFalse((self.state.cooldowns / "acc2").exists())
        self.assertEqual([p.name for p in self.state.leases.iterdir()], ["acc20@99999999.old.lease"])
        for path in (self.state.priority, self.state.disabled):
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
        self.assertEqual(len(result["warnings"]), 2)
        for key in ("CODEX_PRIORITY", "CODEX_DISABLED"):
            self.assertTrue(any(key in msg and "acc2" in msg for msg in result["warnings"]))

    def test_rename_migrates_state_and_cached_probe(self):
        backup = self.slot_fixture()
        s = self.state
        alias = self.paths.slot_home("work")
        alias.symlink_to(self.b)
        s.priority.write_text(s.priority.read_text()+"work # alias\nteam.A_2-x\n")
        new = "team.A_2-x"
        dest = self.paths.slot_home(new)
        before = self.b.stat()
        result = self.call("/api/slots/acc2/rename","POST",{"newSlot":new})
        self.assert_changed(result)
        self.assertTrue(os.path.samestat(before,dest.stat()))
        self.assertEqual(s.priority.read_text(),
                         "# order\nacc3\n team.A_2-x  # first\n# duplicate\nacc20\nacc1\n# alias\n")
        self.assertEqual(s.disabled.read_text(),"# disabled\nteam.A_2-x # manual\n\nacc3 # untouched\n")
        self.assertEqual(s.pref.read_text(),new+"\n")
        self.assertEqual(stat.S_IMODE(s.pref.stat().st_mode),0o600)
        self.assertEqual((s.cooldowns / new).read_text(),"9999999999\n100\n")
        self.assertFalse(backup.parent.exists())
        self.assertEqual((backup.parent.parent / new / backup.name).read_text(),'model="old"')
        item = next(i for i in self.call("/api/overview")["slots"] if i["slot"] == new)
        self.assertEqual(item["canonical"],new)
        self.assertEqual(item["home"],str(dest))
        self.assertIn(str(dest),item["command"])
        self.assertEqual((dest/"calls").read_text().count("account/read"),1)
        self.assertIn(new,self.svc.cache)

    def test_rename_merge_keeps_history_and_longest_cooldown(self):
        backup = self.slot_fixture()
        folder = backup.parent.parent / "next"
        folder.mkdir()
        (folder / backup.name).write_text("existing")
        (folder / ".lock").touch()
        later = self.state.cooldowns / "next"
        later.write_text("10000000000\n200\n")
        self.call("/api/slots/acc2/rename","POST",{"newSlot":"next"})
        self.assertEqual(later.read_text(),"10000000000\n200\n")
        self.assertFalse(backup.parent.exists())
        self.assertEqual((folder / backup.name).read_text(),"existing")
        self.assertEqual({p.read_text() for p in folder.glob("*.toml")},{"existing",'model="old"'})
        earlier = self.state.cooldowns / "last"
        earlier.write_text("9999999999\n")
        result = self.call("/api/slots/next/rename","POST",{"newSlot":"last"})
        self.assertEqual(earlier.read_text(),"10000000000\n200\n")
        self.assertEqual(result["warnings"],[])

    def test_delete_cleans_state_preserves_history_and_link_targets(self):
        backup = self.slot_fixture()
        (self.b / "rules").symlink_to(self.a)
        outside = self.a / "keep"
        outside.write_text("safe")
        (self.b / "link").symlink_to(outside)
        readonly = self.b / "readonly"
        readonly.mkdir()
        (readonly / "file").touch(mode=0o400)
        readonly.chmod(0o500)
        result = self.call("/api/slots/acc2","DELETE",{"confirmSlot":"acc2","deleteBackups":False})
        self.assert_changed(result)
        self.assertEqual(outside.read_text(),"safe")
        self.assertEqual(backup.read_text(),'model="old"')
        self.assertFalse(self.state.pref.exists())
        self.assertEqual(self.state.priority.read_text(),"# order\nacc3\n # first\n# duplicate\nacc20\nacc1\n")
        self.assertEqual(self.state.disabled.read_text(),"# disabled\n# manual\n\nacc3 # untouched\n")
        self.assertNotIn("acc2",[s["slot"] for s in self.call("/api/overview")["slots"]])

    def test_delete_auto_logout(self):
        body = {"confirmSlot":"acc2","autoLogout":True}
        marker = self.b / "logout-error"
        marker.touch()
        lexists = os.path.lexists

        def exists(path):
            return path == self.b / "auth.json" or lexists(path)

        with patch("os.path.lexists", side_effect=exists):
            self.call("/api/slots/acc2","DELETE",body,502)
            self.assertTrue(marker.exists())
            marker.unlink()
            with patch("codex_manager.service.logout_slot", wraps=logout_slot) as logout:
                result = self.call("/api/slots/acc2","DELETE",body)
                logout.assert_called_once_with(self.b, self.paths.codex_bin, slot="acc2", primary=self.a)
        self.assertTrue(result["deleted"])
        self.assertFalse(self.b.exists())

    def test_delete_backups_opt_in(self):
        backup = self.slot_fixture()
        (backup.parent / "link").symlink_to(self.c)
        self.call("/api/slots/acc2","DELETE",{"confirmSlot":"acc2","deleteBackups":True})
        self.assertFalse(backup.parent.exists())
        self.assertTrue(self.c.is_dir())

    def assert_blocked(self,slot,status):
        path = "/api/slots/"+slot
        for url,method,body in ((path+"/rename","POST",{"newSlot":"new"}),
                                (path,"DELETE",{"confirmSlot":slot})):
            msg = self.call(url,method,body,status)
            self.assertTrue(msg["error"])
        self.assertFalse(self.paths.slot_home("new").exists())

    def test_change_primary_identity_symlink_missing(self):
        self.assert_blocked("acc1",403)
        self.assert_blocked("alias",403)
        self.assert_blocked("missing",404)
        link = self.paths.slot_home("link")
        link.symlink_to(self.c)
        (self.c/"keep").touch()
        self.assert_blocked("link",403)
        self.assertTrue(link.is_symlink())
        self.assertTrue((self.c/"keep").exists())
        # A real non-link slot can itself be the target of the primary directory.
        self.a.rmdir()
        self.a.symlink_to(self.b)
        self.assert_blocked("acc2",403)
        self.assertTrue(self.b.is_dir())

    def test_change_body_and_target_guards(self):
        self.paths.slot_home("broken").symlink_to(self.home/"missing")
        path = "/api/slots/acc2"
        for value in (None,"","acc1","auto","default","acc2","acc3","broken",".x","../x",
                      "a b","a\n","x"*249,False,[]):
            self.call(path+"/rename","POST",{"newSlot":value},400)
        for body in (None,{},{"confirmSlot":"acc3"},{"confirmSlot":"acc2 "},
                     {"confirmSlot":"acc2","deleteBackups":"true"},
                     {"confirmSlot":"acc2","autoLogout":1}):
            self.call(path,"DELETE",body,400)
        self.call(path+"/config","DELETE",{"confirmSlot":"acc2"},404)
        self.assertTrue(self.b.is_dir())
        self.assertTrue(self.c.is_dir())

    def test_change_active_lease_and_interactive_login(self):
        for name in ("acc2","work"):
            if name == "work":
                self.paths.slot_home(name).symlink_to(self.b)
            lease = self.state.leases / f"{name}@{os.getpid()}.live.lease"
            lease.touch()
            self.assert_blocked("acc2",409)
            lease.unlink()
        (self.b/"pending").touch()
        session = self.call("/api/slots/acc2/login/start","POST",{})
        self.assert_blocked("acc2",409)
        self.call("/api/login-sessions/"+session["sessionId"]+"/cancel","POST")
        self.assertTrue(self.b.is_dir())
        self.call("/api/slots/acc2/rename","POST",{"newSlot":"new"})

    def test_change_csrf(self):
        path = "/api/slots/acc2"
        for headers in ({},{"Origin":"https://outside.invalid"},
                        {"Host":"outside.invalid","Origin":"http://outside.invalid"},
                        {"Origin":"http://"+self.host,"Sec-Fetch-Site":"cross-site"}):
            self.call(path,"DELETE",{"confirmSlot":"acc2"},403,headers)
            self.call(path+"/rename","POST",{"newSlot":"new"},403,headers)
            self.call(path+"/activate-default","POST",{},403,headers)
            self.call("/api/auto-balance","PUT",{"enabled":True},403,headers)
            self.call("/api/auto-balance/run","POST",{},403,headers)
            self.call("/api/config/batch-quick","POST",{"slots":["acc1"],"changes":{"model":"x"}},403,headers)
            for action in ("login/start","logout"):
                self.call("/api/slots/acc1/"+action,"POST",{},403,headers)
        self.assertTrue(self.b.is_dir())

    def test_weekly_reset_and_automatic_refresh_api(self):
        settings = self.call("/api/auto-balance", "PUT", {"mode": "weeklyReset", "runNow": True})
        self.assertEqual(settings["mode"], "weeklyReset")
        self.assertEqual(self.call("/api/auto-balance"), settings)
        self.assertIsNone(settings["lastError"])
        path = "/api/slots/acc2/refresh"
        self.call(path, "POST", {"automatic": 1}, 400)
        with patch.object(self.svc, "_probe", return_value={"warning": "retry"}) as mock:
            stale = self.call(path, "POST")
            self.assertTrue(stale["stale"])
            self.assertEqual(stale["probeError"], "retry")
            self.assertEqual(self.call(path, "POST", {"automatic": True}), stale)
            self.assertEqual(mock.call_count, 1)
            self.call(path, "POST", {})
            self.assertEqual(mock.call_count, 2)

    def test_switch_keyring_preflight_before_credential_access(self):
        path = "/api/slots/acc2/activate-default"
        source, primary = self.b / "config.toml", self.a / "config.toml"
        setting = 'cli_auth_credentials_store = "keyring"'
        source.write_text(setting)
        with patch("codex_manager.paths._credential", side_effect=AssertionError("credential opened")):
            for mode in ("copy", "swap"):
                self.assertIn("来源", self.call(path, "POST", dict(mode=mode), 400)["error"])
            source.write_text("[profile]\n" + setting)
            primary.write_text(setting)
            for mode in ("swap", "copy"):
                self.assertIn("acc1", self.call(path, "POST", dict(mode=mode), 400)["error"])
            for home in (self.a, self.b):
                (home / "auth.json").touch(mode=0o600)
            self.assertIn("keyring", self.call(path, "POST", {}, 400)["error"])
        self.assertFalse(self.paths.switch_journal.exists())
        self.assertTrue(self.call(path, "POST", dict(mode="copy"))["ok"])

    def test_preview_and_optimistic_batch_partial_conflict(self):
        path = "/api/config/batch-quick"
        orig = 'model = "old" # keep\nservice_tier = "priority"\n[plugins]\nx = true\n'
        (self.a / "config.toml").write_text(orig)
        (self.b / "config.toml").write_text('model="new"')
        body = dict(slots=["acc1","acc2","acc3","acc1"], changes=dict(model="new", service_tier=""))
        data = self.call(path + "/preview", "POST", body)
        self.assertTrue(data["ok"])
        a, b, c = data["items"]
        self.assertEqual(a["revision"], hashlib.sha256(orig.encode()).hexdigest())
        self.assertEqual(a["diffs"], [dict(key="model", before="old", after="new", action="set"),
                                      dict(key="service_tier", before="priority", after=None, action="delete")])
        self.assertFalse(b["changed"])
        self.assertEqual(b["diffs"], [])
        self.assertIsNone(c["diffs"][0]["before"])
        self.assertEqual((self.a / "config.toml").read_text(), orig)
        self.assertFalse(self.paths.manager.exists())
        self.assertFalse((self.c / "config.toml").exists())
        (self.a / "config.toml").write_text(orig + "# concurrent edit")
        revisions = {i["slot"]: i["revision"] for i in data["items"]}
        applied = self.call(path, "POST", dict(body, revisions=revisions))
        self.assertEqual([i["slot"] for i in applied["updated"]], ["acc2","acc3"])
        self.assertEqual(applied["failed"][0]["slot"], "acc1")
        self.assertIn("修改", applied["failed"][0]["error"])
        self.assertEqual((self.a / "config.toml").read_text(), orig + "# concurrent edit")
        self.assertEqual((self.c / "config.toml").read_text(), 'model = "new"\n')
        for invalid in (None, [], "bad"):
            self.call(path, "POST", dict(body, revisions=invalid), 400)
        failed = self.call(path, "POST", dict(body, revisions={"acc1": None}), 400)
        self.assertEqual(len(failed["failed"]), 3)

    def test_preview_errors_headers_and_unsafe_links(self):
        path = "/api/config/batch-quick/preview"
        (self.a / "config.toml").write_text("[invalid")
        (self.b / "config.toml").symlink_to(self.a / "config.toml")
        body = dict(slots=["acc1","acc2","alias","missing","acc3"], changes={"model":None})
        self.call(path, "POST", body, 403, {"Origin":"null"})
        self.call(path, "POST", dict(body, changes={}), 400)
        self.call(path, "POST", dict(body, slots=["../bad"]), 400)
        items = self.call(path, "POST", body)["items"]
        self.assertTrue(items[-1]["ok"])
        self.assertFalse(items[-1]["changed"])
        for item in items[:-1]:
            self.assertFalse(item["ok"])
            self.assertTrue(item["error"])
            self.assertEqual(item["diffs"], [])
        self.assertFalse(self.paths.manager.exists())

    def test_auto_balance_api(self):
        path = "/api/auto-balance"
        defaults = self.call(path)
        self.assertFalse(defaults["enabled"])
        self.assertEqual(defaults["intervalSec"], 300)
        self.assertEqual(defaults, self.call("/api/overview")["autoBalance"])
        for bad in ({"runNow":1}, {"enabled":"false"}, {"intervalSec":3601}, {"mode":"bad"}):
            self.call(path, "PUT", bad, 400)
        status = self.call(path, "PUT", dict(enabled=True, mode="weekly", runNow=True))
        self.assertTrue(status["lastChanged"])
        self.assertEqual(status["lastOrder"], ["acc3","acc1","acc2"])
        self.assertEqual(status, self.call(path))
        self.assertEqual(status, self.call("/api/overview")["autoBalance"])
        self.call(path, "PUT", {"enabled":False})
        result = self.call(path+"/run", "POST", {})
        self.assertFalse(result["enabled"])
        self.assertFalse(result["lastChanged"])
        self.assertIsNone(result["lastError"])
        self.assertEqual((self.b/"calls").read_text().count("account/read"), 3)

    def test_batch_quick_api_partial_failure_validation_and_links(self):
        path = "/api/config/batch-quick"
        changes = dict(model="new")
        for slots in ([], None, "acc1", [True], ["acc1","../bad"], ["acc1", "default"]):
            self.call(path, "POST", dict(slots=slots, changes=changes), 400)
        for invalid in ({}, None, [], {"other":"x"}, {"model":False}, {"model":"a\nb"}):
            self.call(path, "POST", dict(slots=["acc1"], changes=invalid), 400)
        self.assertFalse((self.a/"config.toml").exists())
        (self.a/"config.toml").write_text('model="old"')
        (self.b/"config.toml").symlink_to(self.a/"config.toml")
        (self.c/"config.toml").write_text("[invalid")
        failed = self.call(path, "POST", dict(slots=["acc2","alias","missing"], changes=changes), 400)
        self.assertFalse(failed["ok"])
        self.assertEqual([f["slot"] for f in failed["failed"]], ["acc2","alias","missing"])
        self.assertEqual((self.a/"config.toml").read_text(), 'model="old"')
        result = self.call(path, "POST", dict(slots=["acc3","acc1","acc1"], changes=changes))
        self.assertFalse(result["ok"])
        self.assertEqual(result["failed"][0]["slot"], "acc3")
        self.assertEqual(len(result["updated"]), 1)
        self.assertTrue(result["updated"][0]["backup"].endswith(".toml"))
        self.assertEqual((self.a/"config.toml").read_text(), 'model="new"')
        success = self.call(path, "POST", dict(slots=["acc1"], changes=dict(model=None)))
        self.assertTrue(success["ok"])
        self.assertEqual((self.a/"config.toml").read_text(), "")

    def test_unsafe_backup_or_state_aborts_before_removal(self):
        backup = self.paths.manager / "config-backups" / "acc2"
        backup.parent.mkdir(parents=True)
        backup.symlink_to(self.c)
        body = {"confirmSlot":"acc2","deleteBackups":True}
        self.call("/api/slots/acc2","DELETE",body,403)
        self.call("/api/slots/acc2/rename","POST",{"newSlot":"other"},403)
        self.assertTrue(self.c.is_dir())
        self.assertTrue(self.b.is_dir())
        backup.unlink()
        self.state.priority.symlink_to(self.state.pref)
        self.assert_blocked("acc2",403)
        self.assertTrue(self.b.is_dir())

    def test_routing_and_config(self):
        self.call("/api/slots","POST",{"slot":"new","fast":True,"linkShared":False})
        self.call("/api/slots","POST",{"slot":"new"},409)
        self.call("/api/slots","POST",{"slot":"../other"},400)
        self.call("/api/priority","PUT",{"slots":["new","acc2"]})
        self.call("/api/slots/acc1/pin","POST")
        self.assertEqual(self.call("/api/overview")["preferred"],"acc1")
        self.call("/api/routing/auto","POST",{"clearCooldowns":False})
        self.assertEqual(self.call("/api/overview")["order"][0],"new")
        for action in ("disable","enable","cooldown/clear"):
            self.call("/api/slots/new/"+action,"POST")
        path="/api/slots/new/config"
        cfg=self.call(path)
        self.assertEqual(cfg["quick"]["service_tier"],"priority")
        self.call(path+"/raw","PUT",{"raw":"["},400)
        data=self.call(path+"/quick","PUT",{"changes":{"service_tier":None}})
        self.call(path+"/raw","PUT",{"raw":"","revision":cfg["revision"]},409)
        self.call(path+"/raw","PUT",{"raw":"model='x'"})
        self.call(path+"/restore","POST",{"filename":"../a"},400)
        restored=self.call(path+"/restore","POST",{"filename":data["backups"][0]})
        self.assertEqual(restored["raw"],cfg["raw"])

    def test_cache_and_login(self):
        first=self.call("/api/overview")
        self.assertEqual(first["version"],"codex-cli 0.177.3")
        self.assertNotIn("raw",first["slots"][0]["config"])
        self.call("/api/overview?refresh=0")
        self.assertEqual((self.b/"calls").read_text().count("account/read"),1)
        self.call("/api/slots/acc2/refresh","POST")
        self.assertEqual((self.b/"calls").read_text().count("account/read"),2)
        (self.b/"pending").touch()
        start="/api/slots/acc2/login/start"
        data=self.call(start,"POST",{"mode":"chatgptDeviceCode"})
        path="/api/login-sessions/"+data["sessionId"]
        self.assertEqual(self.call(path)["status"],"pending")
        self.assertEqual(self.call(path+"/cancel","POST")["status"],"canceled")
        (self.b/"pending").unlink()
        data=self.call(start,"POST",{})
        for _ in range(50):
            session=self.call("/api/login-sessions/"+data["sessionId"])
            if session["status"]=="completed":
                break
            time.sleep(.02)
        self.assertEqual(session["status"],"completed")
        self.call("/api/slots/acc2/logout","POST")
        acc2=next(s for s in self.call("/api/overview")["slots"] if s["slot"]=="acc2")
        self.assertFalse(acc2["loggedIn"])

    def test_primary_auth_and_directory_protection(self):
        for mode in ("chatgpt", "chatgptDeviceCode"):
            self.call("/api/slots/acc1/logout", "POST")
            self.assertFalse(self.call("/api/slots/acc1/refresh", "POST")["loggedIn"])
            data = self.call("/api/slots/acc1/login/start", "POST", {"mode":mode})
            for _ in range(100):
                result = self.call("/api/login-sessions/" + data["sessionId"])
                if result["status"] != "pending":
                    break
                time.sleep(.02)
            self.assertEqual(result["status"], "completed")
            self.assertTrue(self.call("/api/slots/acc1/refresh", "POST")["loggedIn"])
        self.paths.slot_home("link").symlink_to(self.b)
        for name in ("acc1", "alias", "link"):
            self.assert_blocked(name, 403)
            self.call("/api/slots", "POST", {"slot":name}, 403)
            if name != "acc1":
                for action in ("login/start", "logout"):
                    msg = self.call(f"/api/slots/{name}/{action}", "POST", {}, 403)
                    self.assertIn("acc1", msg["error"])

    def test_activate_private_backup_and_daemon(self):
        path = "/api/slots/acc2/activate-default"
        (self.a / "auth.json").write_bytes(b"private-original")
        (self.b / "auth.json").write_bytes(b"private-incoming")
        self.call("/api/overview")
        result = self.call(path, "POST")
        self.assertEqual(result, dict(ok=True, slot="acc2", primary="acc1", mode="swap",
                                      daemonRestarted=False, daemonNote=None))
        self.assertEqual(set(self.svc.cache), {"acc3"})
        self.assertFalse((self.a / "daemon-restarted").exists())
        folder = self.paths.manager / "auth-backups"
        backup, = folder.iterdir()
        self.assertTrue(backup.name.endswith("_acc1.auth.bak"))
        for url in ("/auth-backups/", "/api/auth-backups/", "/api/slots/acc1/config/",
                    "/js/../../auth-backups/"):
            self.call(url + backup.name, status=404)
        self.call("/api/slots/acc1/config/restore", "POST", {"filename":backup.name}, 400)
        for url in ("/api/overview", "/api/slots/acc1/config", "/api/slots/acc2/config"):
            response = json.dumps(self.call(url))
            self.assertNotIn("private-", response)
            self.assertNotIn(backup.name, response)
        body = {"mode":"copy", "restartDaemon":True}
        with patch.dict(os.environ, OPENAI_API_KEY="fixture"):
            self.assertTrue(self.call(path, "POST", body)["daemonRestarted"])
        self.assertTrue((self.a / "daemon-restarted").exists())
        (self.a / "daemon-error").touch()
        (self.b / "auth.json").write_bytes(b"new")
        result = self.call(path, "POST", body)
        self.assertTrue(result["ok"])
        self.assertFalse(result["daemonRestarted"])
        self.assertTrue(result["daemonNote"])
        self.assertNotIn("private", json.dumps(result))
        self.assertTrue((self.a / "auth.json").read_bytes() == b"new")

    def test_activate_invalid_requests(self):
        path = "/api/slots/acc2/activate-default"
        for name in ("acc1", "alias", "link"):
            if name == "link":
                self.paths.slot_home(name).symlink_to(self.b)
            self.call(f"/api/slots/{name}/activate-default", "POST", {}, 403)
        self.call("/api/slots/missing/activate-default", "POST", {}, 404)
        self.assertIn("请先登录", self.call(path, "POST", {}, 400)["error"])
        (self.b / "auth.json").touch()
        for body in ({"mode":None}, {"mode":[]}, {"mode":"move"},
                     {"restartDaemon":0}, {"restartDaemon":"true"}, {"restartDaemon":None}):
            self.call(path, "POST", body, 400)
        self.a.rmdir()
        self.call(path, "POST", {}, 404)
        self.a.symlink_to(self.b)
        self.call(path, "POST", {}, 403)
        self.call("/api/slots", "POST", {"slot":"acc2"}, 403)
        self.assert_blocked("acc2", 403)
        for name in ("acc1", "acc2"):
            for action in ("login/start", "logout"):
                self.call(f"/api/slots/{name}/{action}", "POST", {}, 403)

    def test_activate_conflicts_on_either_home(self):
        path = "/api/slots/acc2/activate-default"
        (self.b / "auth.json").touch()
        for name in ("acc1", "acc2", "alias"):
            lease = self.state.leases / f"{name}@{os.getpid()}.live.lease"
            lease.touch()
            self.call(path, "POST", {}, 409)
            lease.unlink()
        for name in ("acc1", "acc2"):
            (self.paths.slot_home(name) / "pending").touch()
            session = self.call(f"/api/slots/{name}/login/start", "POST")
            self.call(path, "POST", {}, 409)
            self.call("/api/login-sessions/" + session["sessionId"] + "/cancel", "POST")
        self.assertFalse((self.a / "auth.json").exists())

    def test_reject_unsafe_credentials_and_backup_links(self):
        path = "/api/slots/acc2/activate-default"
        target = self.home / "outside"
        target.touch(mode=0o600)
        for home in (self.b, self.a):
            auth = home / "auth.json"
            for make in (lambda: auth.symlink_to(target), lambda: os.mkfifo(auth),
                         lambda: os.link(target, auth), lambda: auth.mkdir()):
                make()
                self.call(path, "POST", {}, 403)
                if auth.is_dir():
                    auth.rmdir()
                else:
                    auth.unlink()
            auth.touch(mode=0o600)
        root = self.paths.manager
        for folder in (root, root / "auth-backups"):
            folder.symlink_to(self.c)
            self.call(path, "POST", {}, 403)
            self.assertFalse(list(self.c.iterdir()))
            folder.unlink()
            folder.mkdir()
        (folder / "20261201T030000.000000Z_acc1.auth.bak").symlink_to(target)
        self.call(path, "POST", {}, 403)
