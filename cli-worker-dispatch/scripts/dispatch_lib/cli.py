"""One argparse grammar for validation and help. No filesystem changes here."""

import argparse
from pathlib import Path
import re

from . import DISPATCH_VERSION, UsageError
from .codex_cli import EFFORTS, WEB_SEARCH_MODES, validate_output_schema
from .discovery import validate_account_ref, validate_slot_name


def nonempty(value):
    if not value.strip():
        raise argparse.ArgumentTypeError("requires a non-empty value")
    return value


def positive(value):
    if not re.fullmatch("[1-9][0-9]{0,8}", value):
        raise argparse.ArgumentTypeError("requires a positive integer")
    return int(value)


class Parser(argparse.ArgumentParser):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, allow_abbrev=False, **kwargs)

    def add_argument(self, *args, **kwargs):
        if kwargs.get("action", "store") in ("store", "append"):
            kwargs.setdefault("type", nonempty)
        return super().add_argument(*args, **kwargs)

    def error(self, message):
        raise UsageError(message)

    def subcommands(self):
        return next((action.choices for action in self._actions
                     if isinstance(action, argparse._SubParsersAction)), {})


def _json(parser):
    parser.add_argument("--json", action="store_true", help="Print machine-readable JSON")


def _slots(parser):
    parser.add_argument("--slot", metavar="NAME", action="append", default=[],
                        help="Limit to this slot or display name (repeatable)")


def _model(parser):
    parser.add_argument("--model", metavar="NAME", help="Override the Codex model")
    parser.add_argument("--effort", "--reasoning", choices=EFFORTS, help="Reasoning effort")


def _routing(parser):
    parser.add_argument("--account", default="auto", metavar="SLOT",
                        help="Use auto (default) or pin a slot by slot name or display name")
    parser.add_argument("--home", metavar="DIR", help="Bypass slots with an explicit CODEX_HOME")
    parser.add_argument("--no-spread", action="store_true", help="Ignore active lease counts")
    parser.add_argument("--no-failover", action="store_true", help="Never switch accounts")
    parser.add_argument("--dir", default=".", metavar="PATH", help="Workspace (default current directory)")
    parser.add_argument("--mode", default="ro", choices=("ro", "write", "worktree"),
                        help="Read only (default), writable, or isolated Git worktree")
    parser.add_argument("--add-dir", action="append", default=[], metavar="DIR",
                        help="Additional writable directory for fresh exec (repeatable)")
    cooling = parser.add_mutually_exclusive_group()
    cooling.add_argument("--fail-fast-cooling", action="store_true",
                         help="Exit 75 if all eligible accounts are cooling")
    cooling.add_argument("--wait-ready", action="store_true", help="Wait for a ready account")
    parser.add_argument("--total-timeout", type=positive, metavar="SECONDS",
                        help="Limit the whole dispatch including waiting and retries")
    _model(parser)
    parser.add_argument("--profile", metavar="NAME", help="Select a Codex profile")


def _worker(parser):
    _routing(parser)
    parser.add_argument("--network", action="store_true", help="Enable shell networking in writable modes")
    search = parser.add_mutually_exclusive_group()
    search.add_argument("--web-search", choices=WEB_SEARCH_MODES, help="Set web search mode")
    search.add_argument("--search", dest="web_search", action="store_const", const="live",
                        help="Alias for --web-search live")
    parser.add_argument("--image", action="append", default=[], metavar="FILE",
                        help="Attach an image (repeatable)")
    parser.add_argument("--output-schema", metavar="FILE", help="Read a JSON schema for the response")
    session = parser.add_mutually_exclusive_group()
    session.add_argument("--resume", metavar="UUID|NAME|last", help="Resume with a pinned account or home")
    session.add_argument("--resume-id", metavar="ID", help="Resume an exact session ID")
    session.add_argument("--fork", metavar="ID", help="Fork an existing session")
    parser.add_argument("--resume-all", action="store_true", help="Search sessions across directories")
    parser.add_argument("--out", metavar="FILE", help="Atomically publish the final message")
    parser.add_argument("--log", metavar="FILE", help="Save stdout and stderr for all attempts")
    parser.add_argument("--mkdir", action="store_true", help="Create missing output and log parents")
    parser.add_argument("--json", action="store_true", help="Emit JSONL events to stdout")
    parser.add_argument("--ephemeral", action="store_true", help="Do not persist session files")
    parser.add_argument("--timeout", type=positive, metavar="SECONDS", help="Limit each attempt (exit 124)")
    parser.add_argument("--idle-timeout", type=positive, metavar="SECONDS", help="Limit silence (exit 124)")
    parser.add_argument("--quiet", "-q", action="store_true", help="Suppress worker output on success")
    parser.add_argument("--prompt", required=True, metavar="TEXT|-", help="Task prompt or '-' for stdin")
    parser.add_argument("--dry-run", action="store_true", help="Preview routing and command without execution")
    parser.add_argument("--show-prompt", action="store_true", help="Include literal prompt in dry run")


def grammar():
    root = Parser(prog="dispatch.sh", description="Dispatch non-interactive Codex workers.")
    root.add_argument("--version", action="version", version=f"cli-worker-dispatch {DISPATCH_VERSION}")
    commands = root.add_subparsers(dest="command", required=True, metavar="COMMAND")
    doctor = commands.add_parser("doctor", help="Inspect account availability and cooldowns")
    _json(doctor)
    _slots(doctor)
    style = doctor.add_mutually_exclusive_group()
    style.add_argument("--fast", action="store_true", help="Use cached login status only")
    style.add_argument("--refresh", action="store_true", help="Ignore cached login status")
    doctor.add_argument("--jobs", type=positive, default=4, metavar="N", help="Parallel probes (1-64, default 4)")
    doctor.add_argument("--deep", action="store_true", help="Include Codex doctor reports")

    account = commands.add_parser("account", help="Inspect, prioritize, enable or disable slots",
                                  usage="dispatch.sh account [auto|SLOT|disable SLOT|enable SLOT]")
    account.add_argument("target", nargs="?", metavar="auto|SLOT|disable|enable")
    account.add_argument("slot", nargs="?", metavar="SLOT")

    init = commands.add_parser("init", help="Create or repair a Codex home")
    init.add_argument("slot")
    tier = init.add_mutually_exclusive_group()
    tier.add_argument("--fast", action="store_true", help="Alias for --tier priority")
    tier.add_argument("--tier", choices=("default", "priority"), help="Service tier")
    _model(init)
    init.add_argument("--transport", choices=("http", "ws"), help="HTTP (default) or native WebSocket")
    init.add_argument("--repair", action="store_true", help="Repair permissions and links without editing config")
    init.add_argument("--validate", action="store_true", help="Run the strict config check")

    route = commands.add_parser("route", help="Explain account selection without reserving a slot")
    route.add_argument("--explain", action="store_true", required=True, help="Display the selected route")
    _json(route)
    _routing(route)
    _worker(commands.add_parser("codex", help="Run a worker (see codex --help for options)"))

    tree = commands.add_parser("worktree", help="Inspect and clean registered Git worktrees")
    actions = tree.add_subparsers(dest="action", required=True)
    _json(actions.add_parser("list", help="List registered worktrees"))
    actions.add_parser("status", help="Inspect a worktree").add_argument("target", metavar="ID|PATH")
    cleanup = actions.add_parser("cleanup", help="Preview removal by default")
    cleanup.add_argument("--repo", metavar="PATH", help="Filter by repository")
    cleanup.add_argument("--apply", action="store_true", help="Perform removal")
    cleanup.add_argument("--force", action="store_true", help="Allow active or modified worktrees")
    logs = commands.add_parser("logs", help="Read automatic failure logs")
    actions = logs.add_subparsers(dest="action", required=True)
    _json(actions.add_parser("list", help="List logs newest first"))
    actions.add_parser("show", help="Show a log").add_argument("id", nargs="?", default="latest")
    config = commands.add_parser("config", help="Validate slot configuration")
    _slots(config.add_subparsers(dest="action", required=True).add_parser("validate"))
    commands.add_parser("help", help="Show help for a command")
    return root


def parse(argv):
    root = grammar()
    if not argv:
        root.print_help()
        raise SystemExit(1)
    if argv[0] == "help":
        # Appending --help to arbitrary argv lets argparse exit before it
        # checks trailing arguments. Only walk actual subcommands here.
        target = root
        for name in argv[1:]:
            target = target.subcommands().get(name)
            if target is None:
                raise UsageError(f"unknown help topic: {name}")
        target.print_help()
        raise SystemExit(0)
    args = root.parse_args(argv)
    if any(isinstance(value, str) and not value.strip() for value in vars(args).values()):
        raise UsageError("expected a non-empty option value")
    if args.command == "account":
        if (args.target in ("disable", "enable")) != bool(args.slot):
            raise UsageError("usage: dispatch.sh account [auto|<slot>|disable <slot>|enable <slot>]")
        if args.target and args.target != "auto":
            validate_account_ref(args.slot or args.target)
    elif args.command in ("doctor", "config"):
        for name in args.slot:
            validate_account_ref(name)
        if args.command == "doctor" and args.jobs > 64:
            raise UsageError("--jobs must be between 1 and 64")
        if args.command == "doctor" and args.fast and args.deep:
            raise UsageError("--fast cannot be combined with --deep")
    elif args.command == "init":
        validate_slot_name(args.slot)
        if args.repair and any((args.model, args.effort, args.transport, args.fast, args.tier)):
            raise UsageError("--repair cannot change config options")
    elif args.command in ("route", "codex"):
        if args.account != "auto":
            validate_account_ref(args.account)
            if args.home:
                raise UsageError(f"--home cannot be combined with explicit --account '{args.account}'")
        if args.mode == "ro" and args.add_dir:
            raise UsageError("--add-dir requires --mode write or --mode worktree")
        if args.command == "codex":
            _validate_worker(args)
    return args


def _file(raw, option):
    path = Path(raw).resolve()
    if not path.is_file():
        raise UsageError(f"{option} requires an existing regular file: {raw}")
    return path


def _validate_worker(args):
    if args.show_prompt and not args.dry_run:
        raise UsageError("--show-prompt requires --dry-run")
    if args.network and args.mode == "ro":
        raise UsageError("--network requires --mode write or --mode worktree; "
                         "for read-only web lookup use --web-search live")
    if args.resume_all and not (args.resume or args.resume_id):
        raise UsageError("--resume-all requires --resume or --resume-id")
    if args.resume or args.resume_id or args.fork:
        option = "--fork" if args.fork else "--resume"
        if args.add_dir:
            raise UsageError(f"--add-dir cannot be combined with {option}")
        if args.account == "auto" and not args.home:
            raise UsageError(f"{option} requires explicit --account <slot> or --home <dir> to match session history")
    if args.mode == "worktree" and (args.resume or args.resume_id or args.ephemeral):
        raise UsageError("--mode worktree cannot be combined with --resume or --ephemeral")
    args.image = [_file(raw, "--image") for raw in args.image]
    if args.output_schema:
        args.output_schema = _file(args.output_schema, "--output-schema")
        validate_output_schema(args.output_schema)
