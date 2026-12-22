#!/usr/bin/env bash
set -euo pipefail
umask 077
unset CDPATH

# Resolve each link relative to its own directory, including on BSD/macOS.
SOURCE=${BASH_SOURCE[0]}
while [[ -L "$SOURCE" ]]; do
  DIR=$(cd -P -- "$(dirname "$SOURCE")" && pwd)
  TARGET=$(readlink "$SOURCE")
  case "$TARGET" in
    /*) SOURCE=$TARGET ;;
    *)  SOURCE=$DIR/$TARGET ;;
  esac
done
SCRIPT_DIR=$(cd -P -- "$(dirname "$SOURCE")" && pwd)

# Keep the version probe independent of any inherited bytecode cache.
unset PYTHONPYCACHEPREFIX
if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 not found in PATH (Python >= 3.9 required)" >&2
  exit 1
fi
if ! python3 -B -c 'import sys; sys.exit(sys.version_info < (3, 9))' 2>/dev/null; then
  echo "error: python3 >= 3.9 is required" >&2
  exit 1
fi

CACHE_ROOT="${XDG_CACHE_HOME:-$HOME/.cache}/cli-worker-dispatch"
PY_ARGS=()
if [[ ! -L "$CACHE_ROOT" && ! -L "$CACHE_ROOT/pycache" ]] &&
   mkdir -p "$CACHE_ROOT/pycache" 2>/dev/null &&
   chmod 700 "$CACHE_ROOT" "$CACHE_ROOT/pycache" 2>/dev/null &&
   [[ -w "$CACHE_ROOT/pycache" ]]; then
  export PYTHONPYCACHEPREFIX="$CACHE_ROOT/pycache"
else
  PY_ARGS+=(-B)
fi

exec python3 "${PY_ARGS[@]+"${PY_ARGS[@]}"}" "$SCRIPT_DIR/dispatch_lib" "$@"
