#!/bin/sh
# Install the latest macOS or Linux release without requiring root.
set -eu

fail() {
    printf 'Install failed: %s\n' "$*" >&2
    exit 1
}

main() {
    case "${1:-}" in
        -h|--help)
            printf '%s\n' 'Usage: sh install.sh [--dry-run]' \
                'Set INSTALL_DIR to override $HOME/.local/bin.' \
                '--dry-run prints the download URLs and destination without writing files.'
            return ;;
        --dry-run|'') ;;
        *) fail "unknown option $1 (see --help)" ;;
    esac
    [ "$#" -le 1 ] || fail 'expected at most one option (see --help)'

    case "$(uname -s)" in
        Darwin) os=darwin ;;
        Linux) os=linux ;;
        *) fail 'supported systems are macOS and Linux' ;;
    esac
    case "$(uname -m)" in
        x86_64|amd64) arch=amd64 ;;
        arm64|aarch64) arch=arm64 ;;
        *) fail 'supported architectures are amd64 and arm64' ;;
    esac

    name=codex-account-manager
    base=https://github.com/yanamianna0501/codex-account-manager/releases/latest/download
    asset="$name-$os-$arch"
    dir=${INSTALL_DIR:-"$HOME/.local/bin"}
    case "$dir" in /*) ;; *) dir=$PWD/$dir ;; esac
    dest=$dir/$name
    if [ "${1:-}" = --dry-run ]; then
        printf 'Download %s\nVerify against %s\nInstall to %s\n' "$base/$asset" "$base/SHA256SUMS.txt" "$dest"
        return
    fi

    command -v curl >/dev/null || fail 'curl is required'
    if command -v sha256sum >/dev/null; then
        hash() { sha256sum; }
    elif command -v shasum >/dev/null; then
        hash() { shasum -a 256; }
    else
        fail 'sha256sum or shasum is required'
    fi

    mkdir -p "$dir"
    [ ! -d "$dest" ] || fail "$dest is a directory"
    stage=$(mktemp -d "$dir/.cam-install.XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    trap 'exit 1' HUP INT TERM
    printf 'Downloading %s...\n' "$asset"
    curl -fsSL --proto '=https' "$base/$asset" -o "$stage/$asset"
    curl -fsSL --proto '=https' "$base/SHA256SUMS.txt" -o "$stage/sums"
    expected=$(awk -v file="$asset" '
        { sub(/\r$/, "") }
        $2 == file || $2 == "*" file { count++; digest=$1; fields=NF }
        END {
            if (count != 1 || fields != 2 || length(digest) != 64 || digest ~ /[^a-fA-F0-9]/) exit 1
            print tolower(digest)
        }' "$stage/sums") || fail "missing or invalid SHA-256 entry for $asset"
    actual=$(hash < "$stage/$asset")
    [ "${actual%% *}" = "$expected" ] || fail "SHA-256 mismatch for $asset"

    chmod 755 "$stage/$asset"
    mv -f "$stage/$asset" "$dest"
    printf 'Verified SHA-256 and installed %s\n' "$dest"
    case ":${PATH:-}:" in
        *:"$dir":*) printf 'Run %s --open\n' "$name" ;;
        *) printf 'Add %s to PATH or run "%s" --open\n' "$dir" "$dest" ;;
    esac
}

main "$@"
