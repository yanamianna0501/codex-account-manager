"""Shared dispatch policy and errors. Importing the package performs no I/O."""

DEFAULT_PRIORITY = ("acc3", "acc1", "acc2")
DEFAULT_COOLDOWN_SEC = 600
HARD_AUTH_COOLDOWN_SEC = 86400
MAX_COOLDOWN_SEC = 604800
MIN_EXPLICIT_RETRY_SEC = 60
DEFAULT_LOGIN_CACHE_TTL_SEC = 60
EXIT_OK = 0
EXIT_ERR = 1
EXIT_EXHAUSTED = 2
EXIT_ALL_COOLING = 75
EXIT_TIMEOUT = 124
DISPATCH_VERSION = "2.0.0"


class DispatchError(Exception):
    exit_code = EXIT_ERR


class UsageError(DispatchError):
    """Invalid arguments or user configuration."""


class StateError(DispatchError):
    """Unsafe or inaccessible dispatcher state."""


class PoolExhaustedError(DispatchError):
    exit_code = EXIT_EXHAUSTED


class AllCoolingError(PoolExhaustedError):
    exit_code = EXIT_ALL_COOLING

    def __init__(self, until):
        self.until = until
        super().__init__(f"all slots cooling until {until}")


class LockContendedError(StateError):
    """The lock was not available before the deadline."""
