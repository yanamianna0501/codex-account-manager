import tomllib

from codex_manager.config_toml import ConfigStore, Conflict, patch_top_level
from codex_manager.paths import Forbidden
from codex_manager.service import Service
from support import Isolated

RAW = """# 首行
notify = [
  "notify", # nested
]
model = "old#tag"  # keep inline
model_provider = 'special'
service_tier = "priority" # remove value
description = '''
[false.table]
model = "untouched"
'''

[model_providers.special]
name = "Example"
[plugins."a@b"]
enabled = true
[mcp_servers.demo]
args = ["--help"]
[mcp_servers.demo.env]
model = "nested"
[projects."/tmp"]
trust_level = "trusted"
[desktop]
service_tier = "priority"
[tui]
theme = "dark"
"""


class ConfigTests(Isolated):
    def setUp(self):
        super().setUp()
        self.file = self.a / "config.toml"
        self.file.write_text(RAW)
        self.store = ConfigStore(self.paths)

    def test_surgical(self):
        result = self.store.update_quick_config("acc1",dict(model="new",service_tier=None,
                                                             model_reasoning_effort="max"))
        expected = RAW.replace('"old#tag"','"new"').replace('service_tier = "priority" #','#',1)
        expected = expected.replace("[model_providers.special]",'model_reasoning_effort = "max"\n[model_providers.special]')
        self.assertEqual(result["raw"],expected)
        self.assertEqual(result["provider"]["name"],"Example")
        self.assertEqual(result["sectionCount"],5)
        self.assertIsNone(result["quick"]["service_tier"])
        self.assertEqual(self.file.stat().st_mode & 0o777,0o600)
        self.assertEqual(patch_top_level('model="a"',dict(service_tier="priority")),
                         'model="a"\nservice_tier = "priority"\n')
        self.assertEqual(patch_top_level('service_tier="flex"\r\n# note\r\n',dict(service_tier="")),
                         '# note\r\n')

    def test_reject_invalid_conflict_and_symlink(self):
        with self.assertRaises(tomllib.TOMLDecodeError):
            self.store.update_raw_config("acc1","[bad")
        with self.assertRaises(Conflict):
            self.store.update_raw_config("acc1","", "wrong")
        with self.assertRaises(ValueError):
            self.store.update_quick_config("acc1",{"notify":"no"})
        self.assertEqual(self.file.read_text(),RAW)
        self.assertEqual(self.store.list_backups("acc1"),[])
        (self.b/"config.toml").symlink_to(self.file)
        with self.assertRaises(Forbidden):
            self.store.update_raw_config("acc2","")

    def test_restore_and_retention(self):
        data=self.store.update_raw_config("acc1",'model = "new"')
        name=data["backups"][0]
        path=self.paths.manager/"config-backups"/"acc1"/name
        self.assertEqual(path.stat().st_mode & 0o777,0o600)
        self.assertEqual(path.parent.stat().st_mode & 0o777,0o700)
        self.store.restore_backup("acc1",name)
        self.assertEqual(self.file.read_text(),RAW)
        for bad in ("../"+name, "/tmp/x", "file.toml",name+"\n"):
            with self.assertRaises(ValueError):
                self.store.restore_backup("acc1",bad)
        for n in range(22):
            self.store.update_raw_config("acc1",f'n={n}')
        self.assertEqual(len(self.store.list_backups("acc1")),20)
        self.assertFalse(path.exists())

    def test_batch_preserves_tables_comments_and_exact_backups(self):
        svc = Service(self.paths)
        self.addCleanup(svc.close)
        other = self.b / "config.toml"
        other.write_text(RAW)
        broken = self.c / "config.toml"
        broken.write_text("[invalid")
        changes = dict(model="new", service_tier="", model_provider=None)
        result = svc.batch_quick(["acc1", "acc3", "acc2", "acc1"], changes)
        self.assertFalse(result["ok"])
        self.assertEqual([r["slot"] for r in result["updated"]], ["acc1", "acc2"])
        self.assertEqual([r["slot"] for r in result["failed"]], ["acc3"])
        self.assertEqual(broken.read_text(), "[invalid")
        expected = RAW.replace('"old#tag"', '"new"').replace("model_provider = 'special'\n", "")
        expected = expected.replace('service_tier = "priority" #', '#', 1)
        for item, path in zip(result["updated"], (self.file, other)):
            self.assertEqual(path.read_text(), expected)
            backup = self.paths.manager / "config-backups" / item["slot"] / item["backup"]
            self.assertEqual(backup.read_text(), RAW)
            self.assertEqual(backup.stat().st_mode & 0o777, 0o600)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        again = svc.batch_quick(["acc1"], changes)
        self.assertIsNone(again["updated"][0]["backup"])
        self.assertEqual(len(self.store.list_backups("acc1")), 1)
