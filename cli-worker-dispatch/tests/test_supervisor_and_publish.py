"""Real process groups, private capture files and atomic publication."""

import io
import json
import os
from pathlib import Path
import signal
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

from scripts.dispatch_lib import StateError, UsageError, paths, publish, supervisor

RUNNER = Path(__file__).resolve().parents[1] / "scripts/dispatch_lib"


class Fixture(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.stdout = self.root / "stdout"
        self.stderr = self.root / "stderr"
        self.log = self.root / "log"
        self.out = self.root / "result"
        self.layout = paths.DispatchPaths({"HOME": str(self.root)})


class SupervisorTests(Fixture):
    def worker(self, script, **options):
        return supervisor.run_worker([sys.executable, "-c", script], self.stdout, self.stderr,
                                     cwd=self.root, **options)

    def test_hard_timeout_stalled_live_consumer(self):
        reader, writer = os.pipe()
        self.addCleanup(os.close, reader)
        self.addCleanup(os.close, writer)
        start = time.monotonic()
        result = self.worker("import os,time; os.write(1,b'x'*2000000); time.sleep(5)",
                             live=True, stdout_fd=writer, timeout=0.6)
        self.assertEqual((result.code, result.timeout), (124, "hard"))
        self.assertLess(time.monotonic() - start, 2.5)
        self.assertTrue(os.get_blocking(writer))
        self.assertGreater(result.unsent, 0)
        self.assertEqual(self.stdout.stat().st_size, 2000000)
        self.assertEqual(stat.S_IMODE(self.stdout.stat().st_mode), 0o600)

    def test_idle_timeout_renews_on_either_pipe_without_newlines(self):
        start = time.monotonic()
        result = self.worker("import os,time\nfor i in (1,2,1,2):\n"
                             " os.write(i,b'x'); time.sleep(.12)\ntime.sleep(5)",
                             timeout=3, idle_timeout=0.35)
        self.assertEqual((result.code, result.timeout), (124, "idle"))
        self.assertGreaterEqual(time.monotonic() - start, 0.65)
        self.assertEqual(self.stdout.read_bytes(), b"xx")
        self.assertEqual(self.stderr.read_bytes(), b"xx")

    def test_total_beats_hard_and_idle(self):
        result = self.worker("import time; time.sleep(5)", total_deadline=time.monotonic() + 0.25,
                             timeout=4, idle_timeout=2)
        self.assertEqual((result.code, result.timeout), (124, "total"))

    def test_expired_total_prevents_launch(self):
        result = self.worker("open('ran','w')", total_deadline=time.monotonic() - 1)
        self.assertEqual(result.code, 124)
        self.assertFalse((self.root / "ran").exists())

    def test_escalate_term_to_kill(self):
        with patch.object(supervisor, "TERMINATION_GRACE", .2), patch.object(
                os, "killpg", wraps=os.killpg) as kill:
            result = self.worker("import signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); "
                                 "time.sleep(6)", timeout=0.5)
        self.assertEqual(result.code, 124)
        self.assertEqual([c.args[1] for c in kill.call_args_list if c.args[1]],
                         [signal.SIGTERM, signal.SIGKILL])

    def test_child_signal_return_code(self):
        result = self.worker("import os,signal; os.kill(os.getpid(),signal.SIGTERM)")
        self.assertEqual(result.code, 143)
        self.assertFalse(result.interrupted)

    def test_fionread_fallback(self):
        for failure in (OSError(), AttributeError()):
            with self.subTest(failure=failure), patch.object(
                    supervisor.fcntl, "ioctl", side_effect=failure) as ioctl:
                self.assertEqual(supervisor._queued(1), 16 * supervisor.CHUNK)
                result = self.worker("import os; os.write(1,b'last bytes')")
                self.assertTrue(ioctl.called)
                self.assertEqual(result.code, 0)
                self.assertEqual(self.stdout.read_bytes(), b"last bytes")
                self.stdout.unlink()
                self.stderr.unlink()

    def test_supervisor_exception_terminates_group(self):
        real = subprocess.Popen
        workers = []

        def launch(*args, **kwargs):
            workers.append(real(*args, **kwargs))
            return workers[-1]

        with patch.object(subprocess, "Popen", side_effect=launch), patch.object(
                supervisor._Stream, "read", side_effect=OSError("disk full")):
            with self.assertRaisesRegex(OSError, "disk full"):
                self.worker("import time; print('go',flush=True); time.sleep(6)")
        self.assertIsNotNone(workers[0].poll())


class CommandSupervisorTests(Fixture):
    def setUp(self):
        super().setUp()
        (self.root / ".codex").mkdir()
        self.ready = self.root / "ready"
        self.exe = self.root / "codex"
        self.env = dict(HOME=str(self.root), PATH=str(self.root) + os.pathsep + os.defpath,
                        CLI_WORKER_DISPATCH_WLOCK_DIR=str(self.root / "locks"),
                        PYTHONDONTWRITEBYTECODE="1")

    def start(self, code, *args):
        self.exe.write_text(f"#!{sys.executable}\nimport sys,os,time,signal\n"
                            "from pathlib import Path\n"
                            "if sys.argv[1:] == ['login','status']:\n"
                            " print('Logged in'); sys.exit(0)\n" + code)
        self.exe.chmod(0o700)
        proc = subprocess.Popen([sys.executable, "-B", RUNNER, "codex", "--prompt", "p", *args],
                                env=self.env, cwd=self.root, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.finish, proc)
        return proc

    @staticmethod
    def finish(proc):
        if proc.poll() is None:
            proc.terminate()
        proc.communicate(timeout=7)

    def test_interrupts_publish_before_cleanup(self):
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                self.ready.unlink(missing_ok=True)
                self.log.unlink(missing_ok=True)
                proc = self.start("print('worker output',flush=True)\nPath('ready').touch()\ntime.sleep(15)",
                                  "--log", str(self.log))
                deadline = time.monotonic() + 5
                while not self.ready.exists() and proc.poll() is None and time.monotonic() < deadline:
                    time.sleep(.01)
                self.assertTrue(self.ready.exists())
                proc.send_signal(sig)
                _, err = proc.communicate(timeout=6)
                self.assertEqual(proc.returncode, 128 + sig, err)
                log = self.log.read_text()
                self.assertIn("worker output", log)
                self.assertIn(f"exit_code={128 + sig}", log)
                self.assertEqual(log.count("classification=interrupt"), 1)
                self.assertFalse(list(self.layout.lease_dir.glob("*.lease")))

    def test_normal_exit_terminates_inherited_pipe_descendants_all_modes(self):
        for mode in ("ro", "write", "worktree"):
            with self.subTest(mode=mode):
                self.ready.unlink(missing_ok=True)
                stopped = self.root / "stopped"
                stopped.unlink(missing_ok=True)
                proc = self.start("""
if os.fork() == 0:
    def stop(*args):
        Path('stopped').touch()
        os._exit(0)
    signal.signal(signal.SIGTERM,stop)
    Path('ready').touch()
    time.sleep(12)
    os._exit(0)
while not Path('ready').exists():
    time.sleep(.01)
print('done')
""", "--mode", mode)
                out, err = proc.communicate(timeout=7)
                self.assertEqual(proc.returncode, 0, err)
                self.assertEqual(out, b"done\n")
                self.assertTrue(stopped.exists())

    def test_broken_pipe_preserves_output_and_exit(self):
        proc = self.start("Path(sys.argv[sys.argv.index('-o')+1]).write_text('answer')\n"
                          "print('x'*200000)", "--out", str(self.out))
        proc.stdout.close()
        self.assertEqual(proc.wait(timeout=6), 0, proc.stderr.read())
        self.assertEqual(self.out.read_text(), "answer")

    def test_publication_survives_cooldown_cleanup_error(self):
        proc = self.start("""
Path(sys.argv[sys.argv.index('-o')+1]).write_text('answer')
state = Path('.cache/cli-worker-dispatch')
(state / 'cooldowns').symlink_to(Path.cwd())
""", "--out", str(self.out), "--log", str(self.log))
        _, err = proc.communicate(timeout=6)
        self.assertEqual(proc.returncode, 1)
        self.assertIn(b"symlink", err)
        self.assertEqual(self.out.read_text(), "answer")
        self.assertIn("exit_code=0", self.log.read_text())

    def test_retry_has_full_log_and_rewinds_stdin(self):
        proc = self.start("""
assert sys.stdin.buffer.read() == b'p'
print('ERROR: server_overloaded', file=sys.stderr)
sys.exit(4)
""", "--log", str(self.log))
        _, err = proc.communicate(timeout=8)
        self.assertEqual(proc.returncode, 4, err)
        self.assertEqual(self.log.read_text().count("classification=transient_server"), 3)
        self.assertFalse(list(self.layout.cooldown_dir.glob("*.json")))

    def test_automatic_log_includes_each_failed_account(self):
        (self.root / ".codex-acc3").mkdir()
        proc = self.start("print('ERROR: usage limit',file=sys.stderr); sys.exit(1)")
        _, err = proc.communicate(timeout=6)
        self.assertEqual(proc.returncode, 2, err)
        log, = publish.list_logs(self.layout)
        data = log.read_text()
        self.assertLess(data.index("attempt 1 | slot=acc3"), data.index("attempt 2 | slot=acc1"))
        self.assertEqual(data.count("classification=soft_quota"), 2)

    def test_transient_with_completed_work_is_not_replayed(self):
        proc = self.start("""
print('{"type":"item.completed","item":{"type":"command_execution"}}')
print('{"type":"error","message":"server_overloaded"}')
sys.exit(4)
""", "--json", "--log", str(self.log))
        out, err = proc.communicate(timeout=6)
        self.assertEqual(proc.returncode, 4, err)
        self.assertEqual(len(out.splitlines()), 2)
        self.assertEqual(self.log.read_text().count("classification=transient_server"), 1)

    def test_total_timeout_includes_stdin(self):
        self.exe.write_text("#!/bin/sh\nexit 1\n")
        self.exe.chmod(0o700)
        proc = subprocess.Popen([sys.executable, "-B", RUNNER, "codex", "--prompt", "-",
                                 "--total-timeout", "1"], cwd=self.root, env=self.env,
                                stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.finish, proc)
        self.assertEqual(proc.wait(timeout=4), 124, proc.stderr.read())
        self.assertFalse(self.layout.lease_dir.exists())


class PublishTests(Fixture):
    def attempt(self, out, err=b""):
        self.stdout.write_bytes(out)
        self.stderr.write_bytes(err)
        return publish.Attempt("acc1", "ro", self.stdout, self.stderr, publish.timestamp(),
                               1, "soft_quota", "usage_limit", .5)

    def test_refuse_symlink_directory_and_collisions(self):
        self.out.symlink_to(self.root / "missing")
        for option in ("out", "log"):
            with self.assertRaises(StateError):
                publish.validate_destinations(**{option: self.out})
            with self.assertRaises(UsageError):
                publish.validate_destinations(**{option: self.root})
        with patch.object(paths, "_case_sensitive", return_value=False):
            with self.assertRaisesRegex(UsageError, "distinct"):
                publish.validate_destinations(self.root / "ABC", self.root / "abc")

    def test_missing_parents_and_dry_run(self):
        dest = self.root / "sub" / "msg"
        with self.assertRaisesRegex(UsageError, "parent directory"):
            publish.validate_destinations(dest)
        publish.validate_destinations(dest, mkdir=True, dry_run=True)
        self.assertFalse(dest.parent.exists())
        publish.validate_destinations(dest, mkdir=True)
        self.assertTrue(dest.parent.is_dir())

    def test_empty_missing_and_symlink_output_preserve_old_result(self):
        self.out.write_bytes(b"old")
        for state in ("missing", "empty", "symlink"):
            if state == "empty":
                self.stdout.touch()
            elif state == "symlink":
                self.stdout.unlink()
                self.stdout.symlink_to(self.out)
            with self.assertRaises((StateError, OSError)):
                publish.publish_out(self.stdout, self.out)
            self.assertEqual(self.out.read_bytes(), b"old")

    def test_atomic_replace_and_recheck_destination(self):
        self.out.write_bytes(b"old")
        self.stdout.write_bytes(b"answer")
        with self.out.open("rb") as old:
            publish.publish_out(self.stdout, self.out)
            self.assertEqual(old.read(), b"old")
        self.assertEqual(self.out.read_bytes(), b"answer")
        self.assertEqual(self.out.stat().st_mode & 0o777, 0o600)
        self.out.unlink()
        self.out.symlink_to(self.stdout)
        with self.assertRaises(StateError):
            publish.publish_out(self.stdout, self.out)
        self.assertTrue(self.out.is_symlink())

    def test_log_boundaries_and_all_attempts(self):
        first = self.attempt(b"out1", b"err1")
        last = publish.Attempt("acc2", "ro", self.out, self.stderr, publish.timestamp())
        self.out.write_bytes(b"out2")
        publish.publish_log(self.log, [first, last])
        data = self.log.read_text()
        self.assertIn("[stdout]\nout1\n[stderr]\nerr1\n=== end attempt 1", data)
        self.assertLess(data.index("classification=soft_quota"), data.index("attempt 2 | slot=acc2"))
        self.assertIn("reason=usage_limit | duration=0.500s", data)
        self.assertEqual(self.log.stat().st_mode & 0o777, 0o600)
        auto = publish.failure_log(self.layout, [first, last])
        self.assertEqual(auto.read_bytes(), self.log.read_bytes())
        self.layout.env["CODEX_DISABLE_AUTO_LOGS"] = "1"
        self.assertIsNone(publish.failure_log(self.layout, [first]))
        self.assertEqual(publish.list_logs(self.layout), [auto])

    def test_failure_sidecar_write_failure_keeps_log(self):
        attempt = self.attempt(b"output", b"error")
        with patch.object(paths, "atomic_write_text", side_effect=OSError("full")):
            log = publish.failure_log(self.layout, [attempt])
        self.assertIn("output", log.read_text())
        self.assertFalse(log.with_suffix(".json").exists())
        self.assertIsNone(publish.list_log_info(self.layout)[0]["sidecar"])

    def test_failure_sidecar_symlink_is_never_followed(self):
        folder = self.layout.log_dir
        folder.mkdir(parents=True)
        target = self.root / "untouched"
        target.write_text("unchanged")
        sibling = folder / f"fail_fixed_{os.getpid()}_abcd.json"
        sibling.symlink_to(target)
        with patch.object(time, "strftime", return_value="fail_fixed_"), \
                patch.object(publish.secrets, "token_hex", return_value="abcd"):
            log = publish.failure_log(self.layout, [self.attempt(b"output")])
        self.assertEqual(log.with_suffix(".json"), sibling)
        self.assertTrue(log.is_file())
        self.assertIsNone(publish.list_log_info(self.layout)[0]["sidecar"])
        old = time.time() - 8 * 86400
        os.utime(log, (old, old))
        publish.prune_logs(self.layout)
        self.assertFalse(log.exists())
        self.assertTrue(sibling.is_symlink())
        self.assertEqual(target.read_text(), "unchanged")

    def test_periodic_age_and_count_pruning_without_new_failure(self):
        folder = self.layout.log_dir
        folder.mkdir(parents=True)
        for i in range(55):
            file = folder / f"fail_{i}.log"
            file.touch()
            file.with_suffix(".json").touch()
            os.utime(file, (time.time() - i, time.time() - i))
        unrelated = folder / "keep.log"
        unrelated.touch()
        orphan = folder / "fail_orphan.json"
        orphan.touch()
        link = folder / "fail_link.json"
        link.symlink_to(unrelated)
        publish.prune_logs(self.layout, periodic=True)
        self.assertEqual(len(publish.list_logs(self.layout)), 50)
        self.assertFalse((folder / "fail_50.log").exists())
        self.assertFalse((folder / "fail_50.json").exists())
        self.assertTrue((folder / "fail_49.json").exists())
        self.assertFalse(orphan.exists())
        self.assertTrue(link.is_symlink())
        old = time.time() - 8 * 86400
        os.utime(folder / "fail_0.log", (old, old))
        os.utime(folder / ".last-prune", (old, old))
        publish.prune_logs(self.layout, periodic=True)
        self.assertEqual(len(publish.list_logs(self.layout)), 49)
        self.assertFalse((folder / "fail_0.json").exists())
        self.assertTrue(unrelated.exists())

    def test_jsonl_tail_discards_partial_events_and_keeps_notices_off_stdout(self):
        lines = [json.dumps({"event": n, "payload": "y" * 200}).encode() + b"\n" for n in range(200)]
        attempt = self.attempt(b"".join(lines) + b'{"incomplete":', b"err\n" * 100)
        out, err = io.BytesIO(), io.BytesIO()
        publish.replay(attempt, stdout=out, stderr=err, jsonl=True)
        events = [json.loads(row) for row in out.getvalue().splitlines()]
        self.assertEqual(events[-1]["event"], 199)
        self.assertLessEqual(len(out.getvalue()), 10240)
        self.assertLessEqual(len(events), 80)
        self.assertEqual(err.getvalue().count(b"err\n"), 80)
        self.assertIn(b"failure output truncated", err.getvalue())

    def test_thresholds_and_stream_budgets(self):
        for length, truncated in ((80, False), (81, True)):
            attempt = self.attempt(b"a\n" * length, b"b\n" * length)
            out, err = io.BytesIO(), io.BytesIO()
            publish.replay(attempt, stdout=out, stderr=err)
            self.assertEqual(out.getvalue(), b"a\n" * 80)
            self.assertEqual(b"truncated" in err.getvalue(), truncated)
        self.attempt(b"a" * 20481)
        self.assertEqual(len(publish.tail(self.stdout)), 10240)

    def test_timeout_replay_skips_full_pipe(self):
        attempt = self.attempt(b"payload")
        reader, writer = os.pipe()
        self.addCleanup(os.close, reader)
        with os.fdopen(writer, "wb") as stream, supervisor.Signals() as signals:
            os.set_blocking(writer, False)
            with self.assertRaises(BlockingIOError):
                while True:
                    os.write(writer, b"x" * 4096)
            os.set_blocking(writer, True)
            start = time.monotonic()
            publish.replay(attempt, stdout=stream, signals=signals, deadline=start)
            self.assertLess(time.monotonic() - start, 0.5)
            self.assertTrue(os.get_blocking(writer))
