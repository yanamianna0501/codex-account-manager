"""Create isolated Codex homes and repair shared instruction links."""

import json
import os
import shlex

from . import DispatchError, UsageError
from .codex_cli import validate_config
from .discovery import slot_home
from .paths import ensure_private_dir, reject_symlink

HTTP_PROVIDER = """model_provider = "chatgpt-http"

[model_providers.chatgpt-http]
name = "ChatGPT HTTP"
base_url = "https://chatgpt.com/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
"""


def command(paths, args):
    home = slot_home(paths.home, args.slot)
    primary = paths.home / ".codex"
    if (home.resolve() == primary.resolve()
            or (primary.exists() and home.exists() and primary.samefile(home))):
        raise UsageError("refusing to overwrite primary ~/.codex")
    reject_symlink(home)
    if args.repair and not home.is_dir():
        raise UsageError(f"slot directory does not exist: {home}")
    ensure_private_dir(home)
    config = home / "config.toml"
    if not args.repair:
        model = json.dumps(args.model or "gpt-6.3-astra", ensure_ascii=False)
        body = f'cli_auth_credentials_store = "file"\nmodel = {model}\n'
        if args.fast or args.tier == "priority":
            body += 'service_tier = "priority"\n'
        body += f'model_reasoning_effort = "{args.effort or "max"}"\n'
        if args.transport != "ws":
            body += HTTP_PROVIDER
        try:
            fd = os.open(config, os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_WRONLY, 0o600)
        except FileExistsError:
            raise UsageError(f"config already exists: {config}") from None
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(body)

    for leaf in ("AGENTS.md", "rules"):
        source = primary / leaf
        if source.exists():
            try:
                (home / leaf).symlink_to(source.absolute())
            except FileExistsError:
                pass
    if args.validate and not validate_config("codex", home):
        raise DispatchError(f"config validation failed: {config}")
    login = f"CODEX_HOME={shlex.quote(str(home))} codex login"
    print(f"{'repaired' if args.repair else 'initialized'} slot '{args.slot}' at {home}")
    print(f"next step: {login}")
    print(f"device login: {login} --device-auth")
    return 0
