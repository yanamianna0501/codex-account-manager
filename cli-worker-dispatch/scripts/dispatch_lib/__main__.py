"""Entry point for python3 scripts/dispatch_lib and python3 -m scripts.dispatch_lib."""

import os
from pathlib import Path
import sys

if __package__ != "dispatch_lib":
    sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from dispatch_lib import DispatchError, EXIT_ERR, UsageError
from dispatch_lib.cli import parse


def main(argv):
    try:
        args = parse(argv)
        # Any agent can be the host. Only workers started by this dispatcher are nested.
        if os.environ.get("CLI_WORKER_DISPATCH_ACTIVE"):
            raise UsageError("refusing recursive dispatch from a cli-worker-dispatch worker")
        os.umask(0o077)
        os.environ.pop("CDPATH", None)
        from dispatch_lib.commands import execute
        from dispatch_lib.paths import DispatchPaths
        return execute(DispatchPaths(), args)
    except KeyboardInterrupt:
        return 130
    except (DispatchError, OSError, ValueError, OverflowError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return getattr(exc, "exit_code", EXIT_ERR)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
