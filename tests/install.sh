#!/bin/sh
# Offline release fixtures. Only the temporary PATH and install directory are used.
set -eu
root=$(mktemp -d "${TMPDIR:-/tmp}/cam-test.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
export PATH="$root:$PATH" HOME="$root/home" INSTALL_DIR="$root/my bin"
export RELEASE="$root/release"
mkdir -p "$RELEASE"
cat > "$root/uname" <<'SH'
#!/bin/sh
case "$1" in -s) echo "$SYSTEM" ;; -m) echo "$CPU" ;; *) exit 1 ;; esac
SH
cat > "$root/curl" <<'SH'
#!/bin/sh
set -eu
case "$4" in https://github.com/yanamianna0501/codex-account-manager/releases/latest/download/*) ;; *) exit 1 ;; esac
[ "$5" = -o ]
cp "$RELEASE/${4##*/}" "$6"
SH
chmod +x "$root/curl" "$root/uname"
export SYSTEM CPU
for spec in 'Darwin arm64 darwin-arm64' 'Darwin x86_64 darwin-amd64' \
            'Linux aarch64 linux-arm64' 'Linux x86_64 linux-amd64'; do
    set -- $spec
    SYSTEM=$1 CPU=$2
    sh scripts/install.sh --dry-run | grep -Fq "/codex-account-manager-$3"
done
[ ! -d "$INSTALL_DIR" ]
asset=codex-account-manager-linux-amd64
dest=$INSTALL_DIR/codex-account-manager
sums=$RELEASE/SHA256SUMS.txt
printf 'abc' > "$RELEASE/$asset"
digest=ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
entry="$digest  $asset"
printf '%s\n' "$entry.exe" "$entry" > "$sums"
sh < scripts/install.sh > "$root/log"
grep -q 'to PATH' "$root/log"
[ -x "$dest" ]
cmp "$dest" "$RELEASE/$asset"
printf 'previous' > "$dest"
PATH="$INSTALL_DIR:$PATH" sh scripts/install.sh > "$root/log"
grep -q 'Run codex-account-manager --open' "$root/log"
cmp "$dest" "$RELEASE/$asset"

reject() {
    if sh scripts/install.sh > "$root/log" 2>&1; then
        echo 'Unexpected install success' >&2
        exit 1
    fi
    grep -q 'SHA-256' "$root/log"
    [ "$(cat "$dest")" = abc ]
    [ "$(ls -A "$INSTALL_DIR")" = codex-account-manager ]
}
printf '%s\n' "$entry.exe" > "$sums"
reject
printf '%s\n' "$entry" "$entry" > "$sums"
reject
printf '%s\n' "$entry" > "$sums"
printf 'corrupt' > "$RELEASE/$asset"
reject
echo 'Shell installer tests passed'
