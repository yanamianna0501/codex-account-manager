"""POSIX worker lifetime, deadline handling and bounded live output."""

import array
from contextlib import ExitStack, nullcontext
from dataclasses import dataclass, replace
import fcntl
import os
import selectors
import signal
import subprocess
import termios
import time

from . import EXIT_TIMEOUT

CHUNK = 65536
TERMINATION_GRACE = 2.0
FINAL_REAP = 0.5


class Signals:
    """Use a self-pipe so both interrupts and leader exit wake an indefinite select."""
    signum = None

    def _wake(self, sig, frame):
        if sig != signal.SIGCHLD and self.signum is None:
            self.signum = sig
        try:
            os.write(self.writer, b"x")
        except BlockingIOError:
            pass

    def __enter__(self):
        with ExitStack() as stack:
            self.reader, self.writer = os.pipe()
            for fd in (self.reader, self.writer):
                stack.callback(os.close, fd)
                os.set_blocking(fd, False)
            for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP, signal.SIGCHLD):
                stack.callback(signal.signal, sig, signal.signal(sig, self._wake))
            self.stack = stack.pop_all()
        return self

    def __exit__(self, *args):
        self.stack.close()

    def drain(self):
        try:
            os.read(self.reader, CHUNK)
        except BlockingIOError:
            pass

    def sleep(self, seconds):
        end = time.monotonic() + seconds
        with selectors.PollSelector() as selector:
            selector.register(self.reader, selectors.EVENT_READ)
            while not self.signum:
                left = end - time.monotonic()
                if left <= 0:
                    break
                if selector.select(min(left, 86400)):
                    self.drain()


@dataclass(frozen=True)
class Result:
    code: int
    timeout: str = ""
    interrupted: int = 0
    unsent: int = 0
    child_signal: int = 0


def _alive(proc):
    proc.poll()
    try:
        os.killpg(proc.pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        # Darwin can return EPERM between signal delivery and waitpid.
        return True
    return True


def _stop_group(proc, pump=None):
    for sig, grace in ((signal.SIGTERM, TERMINATION_GRACE), (signal.SIGKILL, FINAL_REAP)):
        if not _alive(proc):
            return
        try:
            os.killpg(proc.pid, sig)
        except ProcessLookupError:
            proc.poll()
            return
        except PermissionError:
            if proc.poll() is None:
                proc.send_signal(sig)
        end = time.monotonic() + grace
        while _alive(proc):
            delay = min(0.025, end - time.monotonic())
            if delay <= 0:
                break
            (pump or time.sleep)(delay)


def _queued(fd):
    try:
        size = array.array("i", [0])
        fcntl.ioctl(fd, termios.FIONREAD, size)
        return size[0]
    except (OSError, AttributeError):
        # Never follow an orphan that continuously refills the pipe.
        return 16 * CHUNK


class _Stream:
    def __init__(self, stack, selector, capture, target):
        self.selector, self.capture = selector, capture
        self.target = target
        self.sent = self.size = 0
        self.registered = False
        if target is not None:
            blocking = os.get_blocking(target)
            os.set_blocking(target, False)
            stack.callback(os.set_blocking, target, blocking)

    def attach(self, pipe):
        self.pipe = pipe
        os.set_blocking(pipe.fileno(), False)
        self.selector.register(pipe, selectors.EVENT_READ, self)

    def read(self, limit=CHUNK):
        try:
            data = os.read(self.pipe.fileno(), limit)
        except BlockingIOError:
            return 0
        if not data:
            self.selector.unregister(self.pipe)
            self.pipe.close()
            return 0
        if self.capture.write(data) != len(data):
            raise OSError("short worker capture write")
        self.size += len(data)
        if self.target is not None and not self.registered:
            self.forward()
        return len(data)

    def forward(self):
        # The private capture doubles as the queue. Only one chunk lives in
        # memory, even if the reader stops and the child keeps writing.
        data = os.pread(self.capture.fileno(), min(CHUNK, self.size - self.sent), self.sent)
        try:
            self.sent += os.write(self.target, data)
        except BlockingIOError:
            pass
        except OSError:
            if self.registered:
                self.selector.unregister(self.target)
            self.target = None
            self.registered = False
            return
        pending = self.sent < self.size
        if pending and not self.registered:
            self.selector.register(self.target, selectors.EVENT_WRITE, self)
        elif self.registered and not pending:
            self.selector.unregister(self.target)
        self.registered = pending

    def drain(self):
        if not self.pipe.closed:
            remaining = _queued(self.pipe.fileno())
            while remaining > 0:
                received = self.read(min(CHUNK, remaining))
                if not received:
                    break
                remaining -= received


def _capture(stack, path):
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_RDWR, 0o600)
    return stack.enter_context(os.fdopen(fd, "w+b", buffering=0))


def run_worker(argv, stdout_path, stderr_path, *, stdin=subprocess.DEVNULL, env=None,
               cwd=None, live=False, stdout_fd=1, stderr_fd=2, timeout=None,
               idle_timeout=None, total_deadline=None, signals=None, on_interrupt=None):
    """Total deadline is absolute monotonic time. Interrupts win over deadlines,
    then an expired deadline wins over exit or bytes observed in the same wakeup.
    """
    with ExitStack() as stack:
        events = stack.enter_context(nullcontext(signals) if signals else Signals())
        selector = stack.enter_context(selectors.PollSelector())
        selector.register(events.reader, selectors.EVENT_READ, None)
        streams = [_Stream(stack, selector, _capture(stack, path), fd if live else None)
                   for path, fd in ((stdout_path, stdout_fd), (stderr_path, stderr_fd))]
        start = last = time.monotonic()
        deadlines = {}
        if total_deadline is not None:
            deadlines["total"] = total_deadline
        if timeout:
            deadlines["hard"] = start + timeout

        def nearest():
            if idle_timeout:
                deadlines["idle"] = last + idle_timeout
            if not deadlines:
                return "", None
            kind = min(deadlines, key=deadlines.get)
            return kind, deadlines[kind] - time.monotonic()

        def pump(delay, running=False):
            nonlocal last
            # poll(2) accepts a signed 32-bit millisecond timeout.
            ready = selector.select(min(delay, 2147483) if delay is not None else None)
            if running:
                _, left = nearest()
                if events.signum or (left is not None and left <= 0):
                    return
            for key, mask in ready:
                if key.data is None:
                    events.drain()
                elif mask & selectors.EVENT_WRITE:
                    key.data.forward()
                elif key.data.read():
                    last = time.monotonic()

        if events.signum or (total_deadline is not None and start >= total_deadline):
            result = Result(EXIT_TIMEOUT, "total")
        else:
            proc = subprocess.Popen(argv, stdin=stdin, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                    cwd=cwd, env=env, start_new_session=True, close_fds=True)
            stopped = False
            try:
                stack.callback(proc.stdout.close)
                stack.callback(proc.stderr.close)
                streams[0].attach(proc.stdout)
                streams[1].attach(proc.stderr)
                while True:
                    kind, left = nearest()
                    if events.signum or (left is not None and left <= 0):
                        result = Result(EXIT_TIMEOUT, kind)
                        break
                    code = proc.poll()
                    if code is not None:
                        result = Result(128 - code, child_signal=-code) if code < 0 else Result(code)
                        break
                    pump(left, running=True)
                for stream in streams:
                    stream.drain()
                _stop_group(proc, pump)
                stopped = True
                for stream in streams:
                    stream.drain()
                # Allow a responsive reader to finish without waiting indefinitely.
                flush_end = time.monotonic() + 0.25
                while not events.signum and not result.timeout and any(s.registered for s in streams):
                    left = flush_end - time.monotonic()
                    if left <= 0:
                        break
                    sent = sum(s.sent for s in streams)
                    pump(left)
                    if sum(s.sent for s in streams) > sent:
                        flush_end = time.monotonic() + 0.25
            finally:
                if not stopped:
                    _stop_group(proc)

        if events.signum:
            result = Result(128 + events.signum, interrupted=events.signum)
            if on_interrupt:
                on_interrupt(result)
        unsent = sum(s.size - s.sent for s in streams if s.registered)
        return replace(result, unsent=unsent)
