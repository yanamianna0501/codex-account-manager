"""Command handlers and the shared worker attempt lifecycle."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from dataclasses import asdict
import json
import os
from pathlib import Path
import random
import selectors
import shlex
import shutil
import subprocess
import sys
import tempfile
import time

from . import (AllCoolingError, DispatchError, EXIT_EXHAUSTED, EXIT_TIMEOUT,
               PoolExhaustedError, StateError, UsageError, cli, codex_cli,
               diagnostics, discovery, init_slot, publish, state, supervisor, telemetry, worktree)
from .locks import WorkspaceLocks
from .paths import canonical_dir_identity, read_optional_text


def notice(message):
    # stderr can share the same stalled pipe as live worker stdout.
    try:
        fd = sys.stderr.fileno()
        blocking = os.get_blocking(fd)
        try:
            os.set_blocking(fd, False)
            os.write(fd, f"[dispatch] {message}\n".encode(errors="replace"))
        finally:
            os.set_blocking(fd, blocking)
    except OSError:
        pass


def _codex():
    exe = shutil.which("codex")
    if not exe:
        raise DispatchError("'codex' not found in PATH")
    return os.path.abspath(exe)


def _slots(paths, names):
    slots = discovery.discover_slots(paths, include_disabled=True)
    if names:
        selected = {discovery.resolve_account_ref(paths, name, include_disabled=True, slots=slots).identity
                    for name in names}
        slots = [slot for slot in slots if slot.identity in selected]
    return slots


def _enabled(paths, name):
    slot = discovery.resolve_account_ref(paths, name, include_disabled=True)
    if slot.disabled:
        label = name if name in slot.names else slot.name
        raise UsageError(f"codex slot '{label}' is disabled (re-enable via: dispatch.sh account enable {label})")
    return slot


def doctor(paths, args):
    exe = _codex()
    slots = _slots(paths, args.slot)
    counts = state.scan_leases(paths, slots)
    logins = state.probe_logins(paths, slots, jobs=args.jobs, fast=args.fast,
                                refresh=args.refresh, codex_bin=exe)
    preferred = paths.preferred_slot_file
    pref = "" if preferred.is_symlink() else (read_optional_text(preferred) or "").strip()
    version = None
    if not args.fast:
        try:
            proc = subprocess.run([exe, "--version"], capture_output=True, timeout=5,
                                  stdin=subprocess.DEVNULL, text=True, errors="replace")
            if proc.returncode == 0:
                version = proc.stdout.strip()
        except (OSError, subprocess.TimeoutExpired):
            pass

    def report(slot):
        key = slot.identity
        record = logins.get(key)
        cd = state.read_cooldown(paths, slot)
        label = "DISABLED" if slot.disabled else record.label if record else "Unknown"
        row = dict(slot=slot.name, home=str(slot.home), disabled=slot.disabled,
                   identity=key, aliases=slot.aliases, status=label, metadata=slot.metadata,
                   logged_in=record.logged_in if record else None,
                   probe_ms=record.probe_ms if record else None, active_leases=counts[key],
                   cooldown=asdict(cd) if cd else None)
        if args.deep and not slot.disabled:
            try:
                row["doctor"] = codex_cli.doctor_json(exe, slot.home)
            except DispatchError as exc:
                row["doctor"] = {"error": str(exc)}
        return row

    if args.deep:
        with ThreadPoolExecutor(max_workers=args.jobs) as pool:
            rows = list(pool.map(report, slots))
    else:
        rows = list(map(report, slots))
    for row in rows:
        if row["status"] in ("Probe error", "Probe timeout"):
            notice(f"warning: {row['slot']}: {row['status']}")
    if args.json:
        print(json.dumps(dict(codex=exe, version=version, preferred=pref or None, slots=rows)))
        return 0
    print("== Codex Dynamic Multi-Account Dispatch Doctor ==")
    print(f"codex: {exe} ({version or 'version unknown'})")
    print(f"preferred slot override: {pref}" if pref else
          "routing mode: dynamic priority + cooldown auto-recovery + concurrent spread")
    for row in rows:
        name, home = row["slot"], row["home"]
        extra = ""
        if row["disabled"]:
            extra = f" [re-enable via: dispatch.sh account enable {name}]"
        else:
            if row["cooldown"]:
                extra += f" [cooldown: {row['cooldown']['until'] - int(time.time())}s left]"
            if row["active_leases"]:
                extra += f" [active_leases: {row['active_leases']}]"
            if row["logged_in"] is False:
                extra += f" [login via: CODEX_HOME={shlex.quote(home)} codex login]"
        print(f"  - {name} ({home}): {row['status']}{extra}")
        if "doctor" in row:
            print(json.dumps(row["doctor"], indent=2))
    return 0


def account(paths, args):
    name = args.target
    if not name:
        return doctor(paths, cli.parse(["doctor"]))
    if name == "auto":
        state.account_auto(paths)
        print("cleared preferred slot override and cooldowns; dynamic routing active")
    elif name in ("disable", "enable"):
        if paths.disabled_file.is_symlink():
            raise StateError(f"refusing symlink path: {paths.disabled_file}")
        slot = discovery.resolve_account_ref(paths, args.slot, include_disabled=True, allow_missing=True)
        canonical = slot.name if slot else args.slot
        disabled = discovery.set_slot_disabled(paths, canonical, name == "disable")
        target = discovery.slot_home(paths.home, canonical).resolve()
        if target.parent == paths.home.resolve() and target.is_dir():
            if target.name == ".codex":
                canonical = "acc1"
            elif target.name.startswith(".codex-"):
                canonical = target.name[7:]
        if name == "disable":
            print(f"disabled slot '{canonical}'")
        elif disabled:
            print(f"cleared file disablement and cooldown for slot '{canonical}'; still disabled by CODEX_DISABLED")
        else:
            print(f"enabled slot '{canonical}' and cleared its cooldown")
    else:
        slot = _enabled(paths, name)
        state.prioritize_slot(paths, slot)
        print(f"prioritized slot '{slot.name}' ({slot.home}) and cleared its cooldown")
    return 0


def config(paths, args):
    exe = _codex()
    failed = False
    for slot in _slots(paths, args.slot):
        valid = codex_cli.validate_config(exe, slot.home)
        print(f"{slot.name}: {'valid' if valid else 'invalid'}")
        failed |= not valid
    return int(failed)


def _prune(paths):
    try:
        publish.prune_logs(paths, periodic=True)
    except (OSError, StateError) as exc:
        notice(f"warning: cannot prune logs: {exc}")


def logs(paths, args):
    _prune(paths)
    if args.action == "list" and args.json:
        print(json.dumps(publish.list_log_info(paths)))
        return 0
    files = publish.list_logs(paths)
    if args.action == "list":
        for path in files:
            print(path.stem, path)
    else:
        for path in files:
            if args.id in ("latest", path.name, path.stem, path.stem[5:]):
                with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW), "rb") as source:
                    shutil.copyfileobj(source, sys.stdout.buffer)
                break
        else:
            raise UsageError(f"unknown log: {args.id}")
    return 0


class Stopped(DispatchError):
    def __init__(self, code, message):
        self.exit_code = code
        super().__init__(message)


class Dispatch:
    def __init__(self, paths, args, signals):
        self.paths, self.args, self.signals = paths, args, signals
        self.deadline = time.monotonic() + args.total_timeout if args.total_timeout else None
        self.preview = args.command == "route" or args.dry_run
        self.auto = not args.home and args.account == "auto"
        self.workspace = WorkspaceLocks(paths, args.mode, args.dir, args.add_dir)
        self.attempts = []
        self.excluded = set()
        self.pinned = None
        self.home = None
        if args.home:
            if not Path(args.home).is_dir():
                raise UsageError(f"directory does not exist: {args.home}")
            self.home, identity = canonical_dir_identity(args.home)
            self.pinned = discovery.Slot("explicit", self.home, identity)
        elif not self.auto:
            self.pinned = _enabled(paths, args.account)
        if args.command == "codex":
            self.out, self.log = publish.validate_destinations(
                args.out, args.log, mkdir=args.mkdir, dry_run=self.preview)
            self.live = not (args.quiet or args.log) and (not self.auto or args.json)
        self.exe = _codex()

    def remaining(self):
        if self.signals.signum:
            raise Stopped(128 + self.signals.signum, "dispatch interrupted")
        if self.deadline is not None:
            left = self.deadline - time.monotonic()
            if left <= 0:
                raise Stopped(EXIT_TIMEOUT, f"total timed out after {self.args.total_timeout}s")
            return left
        return None

    def wait(self, seconds):
        self.signals.sleep(min(seconds, self.remaining() or seconds))
        self.remaining()

    def probe(self, exe, home, timeout):
        result = codex_cli.probe_login_status(exe, home, min(timeout, self.remaining() or timeout))
        self.remaining()
        return result

    def select(self):
        args = self.args
        self.remaining()
        if self.home:
            if not self.probe(self.exe, self.home, 10).logged_in:
                raise UsageError(f"CODEX_HOME '{self.home}' is not logged in")
            return state.RoutingPlan(self.pinned, 0, time.time_ns(), 0, None)
        select = state.select_routing_plan if self.preview else state.select_and_acquire_lease
        while True:
            try:
                return select(self.paths, [self.pinned] if self.pinned else None,
                              mode=args.mode, cwd=self.workspace.cwd, model=args.model,
                              excluded=self.excluded, no_spread=args.no_spread,
                              codex_bin=self.exe, probe=self.probe, explain=args.command == "route",
                              fail_fast_cooling=args.fail_fast_cooling or (args.wait_ready and not self.preview))
            except AllCoolingError as exc:
                if not args.wait_ready:
                    raise
                self.wait(min(1, max(0, exc.until - time.time())))
            except PoolExhaustedError:
                if self.pinned:
                    raise UsageError(f"codex slot '{self.pinned.name}' ({self.pinned.home}) is not logged in") from None
                if args.command == "codex" and not self.attempts:
                    raise UsageError("no logged-in codex account slots available (run doctor)") from None
                raise

    def argv(self, staged):
        a = self.args
        return codex_cli.build_codex_argv(
            mode=a.mode, cwd=self.workspace.cwd, model=a.model, effort=a.effort,
            network=a.network, web_search=a.web_search, profile=a.profile,
            add_dirs=self.workspace.add_dirs, images=a.image, output_schema=a.output_schema,
            output_last_message=staged, ephemeral=a.ephemeral, is_json=a.json,
            resume=a.resume, resume_id=a.resume_id, resume_all=a.resume_all, fork=a.fork)

    def explain(self):
        a = self.args
        plan = self.select()
        if a.command == "route":
            report = dict(slot=plan.slot.name, home=str(plan.slot.home),
                          active_leases=plan.active_leases,
                          cooldown=asdict(plan.cooldown) if plan.cooldown else None,
                          reason="explicit home" if a.home else "pinned" if self.pinned else
                          "earliest cooldown" if plan.cooldown else "priority" if a.no_spread
                          else "fewest leases, then priority")
            if a.json:
                print(json.dumps(dict(report, candidates=plan.candidates)))
            else:
                print(" ".join(f"{k}={v}" for k, v in report.items()))
                for row in plan.candidates:
                    print("  " + " ".join(f"{k}={v}" for k, v in row.items()))
        else:
            prompt = "<stdin>" if a.prompt == "-" else shlex.quote(a.prompt) if a.show_prompt else "<redacted>"
            print(f"[dry-run] (cd {shlex.quote(str(self.workspace.cwd))} && "
                  f"CODEX_HOME={shlex.quote(str(plan.slot.home))} {shlex.join(self.argv(self.out))}) "
                  f"prompt={prompt}")
        return 0

    def buffer(self, stream):
        if self.args.prompt != "-":
            stream.write(os.fsencode(self.args.prompt))
            return
        with selectors.PollSelector() as selector:
            selector.register(self.signals.reader, selectors.EVENT_READ)
            selector.register(0, selectors.EVENT_READ)
            while True:
                for key, _ in selector.select(self.remaining()):
                    self.remaining()
                    if key.fd == self.signals.reader:
                        self.signals.drain()
                        continue
                    chunk = os.read(0, 65536)
                    if not chunk:
                        return
                    stream.write(chunk)

    def run(self):
        if self.preview:
            return self.explain()
        _prune(self.paths)
        with tempfile.TemporaryDirectory(prefix="dispatch-") as temp, tempfile.TemporaryFile() as prompt:
            self.temp, self.prompt = Path(temp), prompt
            try:
                self.buffer(prompt)
                self.workspace.verify_identities()
                with self.workspace.acquire():
                    return self.loop()
            except DispatchError as exc:
                if self.attempts and self.log:
                    publish.publish_log(self.log, self.attempts)
                elif self.attempts and isinstance(exc, Stopped):
                    self.save_failure_log(exc.exit_code)
                raise

    def loop(self):
        args = self.args
        while True:
            try:
                plan = self.select()
            except PoolExhaustedError as exc:
                if not self.attempts:
                    raise
                if isinstance(exc, AllCoolingError):
                    self.failure(exc.exit_code)
                    raise
                # Preserve the worker status when there was no failover target.
                code = EXIT_EXHAUSTED if len(self.excluded) > 1 else self.attempts[-1].code
                self.failure(code)
                return code
            with plan.lease or nullcontext():
                if self.attempts:
                    previous = self.attempts[-1]
                    notice(f"codex slot '{previous.slot}' hit limit/auth error; "
                           "cooling down and failing over to next healthy slot...")
                for retry in range(3):
                    attempt, safe = self.attempt(plan, retry)
                    if attempt.code == 0:
                        if self.auto:
                            state.clear_cooldown_if_older(self.paths, plan.slot,
                                                          plan.attempt_started_ns, plan.generation)
                        return 0
                    if attempt.classification != "transient_server" or not safe or retry == 2:
                        break
                    self.wait(random.uniform(0.15, 0.35) * 2**retry)
                if attempt.classification == "interrupt":
                    return attempt.code
                if self.auto and attempt.classification in ("soft_quota", "hard_auth"):
                    state.record_cooldown(self.paths, plan.slot, self.diagnostic, plan.generation)
                    if args.mode == "write":
                        notice(f"refusing auto-failover in --mode write after execution on '{attempt.slot}' "
                               "to prevent duplicate mutations")
                    elif args.mode == "worktree" and not safe:
                        notice("refusing auto-failover in --mode worktree after possible side effects; "
                               "inspect with dispatch.sh worktree list")
                    elif not args.no_failover:
                        self.excluded.add(plan.slot.identity)
                        continue
                self.failure()
                return attempt.code

    def save_failure_log(self, final_exit_code=None):
        if self.log:
            publish.publish_log(self.log, self.attempts)
            return self.log
        try:
            return publish.failure_log(self.paths, self.attempts, final_exit_code=final_exit_code)
        except (StateError, OSError) as exc:
            notice(f"warning: cannot save failure log: {exc}")

    def failure(self, final_exit_code=None):
        log = self.save_failure_log(final_exit_code)
        if not self.live:
            last = self.attempts[-1]
            deadline = time.monotonic() if last.code == EXIT_TIMEOUT else self.deadline
            publish.replay(last, jsonl=self.args.json, log=log,
                           signals=self.signals, deadline=deadline)

    def attempt(self, plan, retry):
        a = self.args
        prefix = self.temp / str(len(self.attempts) + 1)
        staged = prefix.with_suffix(".msg") if self.out else None
        argv = self.argv(staged)
        argv[0] = self.exe
        writable = list(self.workspace.add_dirs)
        if a.mode == "write":
            writable.append(self.workspace.cwd)
        bases = worktree.clean_bases(writable)
        self.prompt.seek(0)
        self.remaining()
        self.workspace.verify_identities()
        if canonical_dir_identity(plan.slot.home)[1] != plan.slot.identity:
            raise StateError(f"slot directory replaced: {plan.slot.home}")
        attempt = publish.Attempt(plan.slot.name, a.mode, prefix.with_suffix(".stdout"),
                                  prefix.with_suffix(".stderr"), publish.timestamp())
        self.attempts.append(attempt)
        start = time.monotonic()

        def interrupted(result):
            attempt.code = result.code
            attempt.duration = time.monotonic() - start
            attempt.classification = "interrupt"
            attempt.reason = f"signal_{result.interrupted}"
            self.save_failure_log()

        tracking = (worktree.track_creation(self.paths, self.workspace.cwd, plan.slot.name)
                    if a.mode == "worktree" else nullcontext())
        worker_env = dict(os.environ, CLI_WORKER_DISPATCH_ACTIVE="1", CODEX_HOME=str(plan.slot.home))
        # A Codex host and its worker have distinct thread identities.
        worker_env.pop("CODEX_THREAD_ID", None)
        with tracking as before:
            if a.mode == "worktree" and before is None:
                notice("cannot confirm worktree state, automatic replay disabled")
            result = supervisor.run_worker(
                argv, attempt.stdout, attempt.stderr, stdin=self.prompt, cwd=self.workspace.cwd,
                env=worker_env,
                timeout=a.timeout, idle_timeout=a.idle_timeout, total_deadline=self.deadline,
                live=self.live, signals=self.signals, on_interrupt=interrupted)
        attempt.code, attempt.duration = result.code, time.monotonic() - start
        observation = telemetry.collect(self.paths, plan.slot, a, attempt, result, retry)
        if not result.code:
            telemetry.write_telemetry(self.paths, observation, attempt)
        if not result.code and self.out:
            try:
                publish.publish_out(staged, self.out)
            except (OSError, StateError):
                attempt.code, attempt.classification, attempt.reason = 1, "publication", "invalid_output"
                self.save_failure_log()
                if a.mode == "worktree":
                    worktree.register(self.paths, before, attempt)
                raise
        if result.unsent:
            notice(f"downstream stalled; {result.unsent} bytes of live output not delivered")
        if result.timeout:
            message = {"hard": f"worker timed out after {a.timeout}s",
                       "idle": f"worker idle timed out after {a.idle_timeout}s (no output)",
                       "total": f"total timed out after {a.total_timeout}s"}[result.timeout]
            with attempt.stderr.open("ab") as err:
                err.write(f"[dispatch] {message}\n".encode())
            if self.live:
                notice(message)
            attempt.classification, attempt.reason = "timeout", result.timeout
        elif result.child_signal:
            attempt.classification = "signal"
            attempt.reason = f"signal_{result.child_signal}"
        elif result.code and not result.interrupted:
            self.diagnostic = diagnostics.classify_attempt_files(attempt.stdout, attempt.stderr, a.json)
            attempt.classification = self.diagnostic.category
            attempt.reason = self.diagnostic.reason
            attempt.scope = self.diagnostic.scope
            attempt.http_status = self.diagnostic.http_status
            attempt.retry_source = self.diagnostic.retry_source

        if not result.code:
            if self.log:
                publish.publish_log(self.log, self.attempts)
            if not self.live and not a.quiet:
                publish.replay(attempt, jsonl=a.json, signals=self.signals, deadline=self.deadline)
        else:
            telemetry.write_telemetry(self.paths, observation, attempt)
        safe = not (result.interrupted or result.timeout or result.child_signal)
        if result.code and safe:
            safe = not (self.diagnostic.completed_side_effects or self.diagnostic.has_unconfirmed_progress)
            if safe and writable:
                safe = bases is not None and all(worktree.inspect(path, head) == "clean"
                                                 for path, head in bases.items())
        if a.mode == "worktree":
            entries, clean = worktree.register(self.paths, before, attempt)
            safe = safe and clean
            if result.code:
                for e in entries:
                    notice(f"worktree {e['id']}: {e['worktree_path']} ({e['status']})")
        return attempt, safe


def execute(paths, args):
    if args.command in ("route", "codex"):
        with supervisor.Signals() as signals:
            result = Dispatch(paths, args, signals).run()
            return 128 + signals.signum if signals.signum else result
    handlers = {"doctor": doctor, "account": account, "init": init_slot.command,
                "worktree": worktree.command, "config": config, "logs": logs}
    return handlers[args.command](paths, args)
