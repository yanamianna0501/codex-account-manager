import hashlib
import os
import stat
import threading
import time
from dataclasses import replace

from codex_manager.dispatch_state import DispatchState, pid_signature
from codex_manager.paths import Forbidden, directory_identity_key, valid_slot_name
from support import Isolated


class StateTests(Isolated):
    def test_discovery_and_identity(self):
        for name in ("x", "A.1", "a_-2"):
            self.paths.slot_home(name).mkdir()
        self.assertEqual(self.state.inventory()["order"], ["acc3","acc1","acc2","A.1","a_-2","x"])
        self.state.priority.write_text("# priority\n alias # first\nacc1\n a cc2")
        data = self.state.inventory()
        self.assertEqual(data["order"][:3], ["alias","acc2","acc3"])
        info = self.a.stat()
        self.assertEqual(directory_identity_key(self.alias),
                         hashlib.sha256(f"{info.st_dev}:{info.st_ino}".encode()).hexdigest()[:16])
        self.assertTrue(data["slots"][0]["protected"])
        self.state.save_priority(["acc2","acc1","acc2"])
        self.assertEqual(self.state.priority.read_text(), "acc2\nacc1\n")
        self.assertEqual(stat.S_IMODE(self.state.priority.stat().st_mode), 0o600)
        for bad in ("auto","default","../a",".hidden","/a","acc1\n","a b","",None):
            self.assertFalse(valid_slot_name(bad))
            with self.assertRaises(ValueError):
                self.state.save_priority([bad])

    def test_overrides(self):
        state = DispatchState(replace(self.paths, priority="acc2, acc3\tacc1", disabled="alias,acc3"))
        self.state.priority.write_text("invalid/path")
        data = state.inventory()
        self.assertEqual(data["order"], ["acc2"])
        self.assertEqual(len(data["slots"]), 3)
        self.assertEqual(data["overrides"]["CODEX_DISABLED"], "alias,acc3")
        self.assertTrue(state.set_disabled("acc1",False)["disabledByEnv"])
        with self.assertRaises(ValueError):
            state.pin_slot("acc1")
        with self.assertRaises(ValueError):
            self.state.inventory()

    def test_disabled_alias_comments_and_pin(self):
        s = self.state
        s.pin_slot("alias")
        self.assertEqual(s.pref.read_text(), "acc1\n")
        s.disabled.write_text("# keep\nacc2 # existing\n alias # old\n\n# last")
        s.set_disabled("alias", True)
        self.assertEqual(s.disabled.read_text(), "# keep\nacc2 # existing\n\n# last\nacc1\n")
        self.assertFalse(s.pref.exists())
        self.assertEqual(s.inventory()["order"], ["acc3"])
        for name in ("acc1","alias","acc2"):
            (s.cooldowns / name).write_text("9999999999\n42\n")
        s.set_disabled("acc1",False)
        self.assertEqual([p.name for p in s.cooldowns.iterdir()], ["acc2"])
        self.assertEqual(s.disabled.read_text(), "# keep\nacc2 # existing\n\n# last\n")
        self.assertEqual(s.disabled.stat().st_mode & 0o777, 0o600)
        with self.assertRaises(FileNotFoundError):
            s.pin_slot("missing")

    def test_cooldowns_auto(self):
        s = self.state
        (s.cooldowns / "acc3").write_text("100\n")
        cd = s.cooldowns / "acc1"
        cd.write_text(f"{int(time.time())+90}\n123\n")
        result = s.inventory()
        self.assertFalse((s.cooldowns / "acc3").exists())
        self.assertEqual(result["slots"][1]["cooldown"]["recordedAt"],123)
        self.assertIn(result["slots"][1]["cooldown"]["remainingSec"],(89,90))
        s.pin_slot("acc1")
        self.assertFalse(cd.exists())
        cd.write_text("9999999999\n")
        s.reset_auto(False)
        self.assertTrue(cd.exists())
        self.assertFalse(s.pref.exists())
        s.reset_auto()
        self.assertFalse(cd.exists())

    def test_leases(self):
        pid = os.getpid()
        sig = pid_signature(pid)
        for id_, content in (("good",sig),("old","invalid"),("empty","")):
            (self.state.leases / f"acc3@{pid}.{id_}.lease").write_text(content+"\n")
        (self.state.leases / "acc3@99999999.x.lease").touch()
        item = self.state.inventory()["slots"][0]
        self.assertEqual(item["activeLeaseCount"],2)
        self.assertEqual(item["leases"][0]["pid"],pid)
        if sig:
            self.assertEqual(item["leases"][0]["uid"],os.getuid())
        self.assertTrue((self.state.leases / f"acc3@{pid}.good.lease").exists())

    def test_init_exclusive(self):
        (self.a / "AGENTS.md").touch()
        (self.a / "rules").mkdir()
        self.state.init_slot("dev",fast=True)
        home = self.paths.slot_home("dev")
        self.assertEqual(home.stat().st_mode & 0o777,0o700)
        cfg = home / "config.toml"
        self.assertEqual(cfg.stat().st_mode & 0o777,0o600)
        self.assertEqual(cfg.read_text(),'''cli_auth_credentials_store = "file"
model = "gpt-6.3-astra"
service_tier = "priority"
model_reasoning_effort = "max"
model_provider = "chatgpt-http"

[model_providers.chatgpt-http]
name = "ChatGPT HTTP"
base_url = "https://chatgpt.com/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
''')
        for name in ("AGENTS.md","rules"):
            self.assertTrue((home/name).is_symlink())
        self.state.init_slot("plain",link_shared=False)
        self.assertFalse((self.paths.slot_home("plain") / "rules").exists())
        for name in ("alias","acc1"):
            with self.assertRaises(Forbidden):
                self.state.init_slot(name)
        for name in ("dev","acc3"):
            with self.assertRaises(FileExistsError):
                self.state.init_slot(name)
        with self.assertRaises(ValueError):
            self.state.init_slot("auto")

    def test_lock_and_symlink_rejection(self):
        done=threading.Event()
        with self.state.locked():
            thread=threading.Thread(target=lambda: (self.state.inventory(),done.set()))
            thread.start()
            self.assertFalse(done.wait(.08))
        thread.join(2)
        self.assertTrue(done.is_set())
        lock=self.paths.cache_dir/"state.flock"
        self.assertEqual(lock.stat().st_mode & 0o777,0o600)
        self.state.priority.symlink_to(lock)
        with self.assertRaises(Forbidden):
            self.state.save_priority(["acc1"])
        lock.unlink()
        lock.symlink_to(self.home / "target")
        with self.assertRaises(Forbidden):
            self.state.inventory()
