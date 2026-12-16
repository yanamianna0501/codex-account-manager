import os
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from codex_manager.dispatch_state import DispatchState
from codex_manager.paths import AppPaths


class Isolated(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.binary = self.home / "codex"
        shutil.copyfile(Path(__file__).with_name("fake_codex.py"), self.binary)
        self.binary.chmod(0o700)
        env = dict(HOME=str(self.home), XDG_CONFIG_HOME=str(self.home / "config"),
                   XDG_CACHE_HOME=str(self.home / "cache"), CODEX_BIN=str(self.binary),
                   CODEX_PRIORITY="", CODEX_DISABLED="", CODEX_THREAD_ID="fake",
                   CLI_WORKER_DISPATCH_ACTIVE="yes", CODEX_HOME=str(self.home / "unused"))
        patcher = patch.dict(os.environ, env)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.paths = AppPaths.from_env()
        self.state = DispatchState(self.paths)
        self.a, self.b, self.c = [self.paths.slot_home("acc" + str(i)) for i in (1, 2, 3)]
        for item in (self.a, self.b, self.c):
            item.mkdir(mode=0o700)
        self.alias = self.paths.slot_home("alias")
        self.alias.symlink_to(self.a)
        self.state.inventory()
