#!/bin/sh
set -eu

main() {
    if [ "$(uname -s):$(uname -m)" != Linux:x86_64 ]; then
        echo 'CFAS installer requires Linux x86_64.' >&2
        return 1
    fi

    base=${CFAS_RELEASE_URL:-https://github.com/evesfect/cfas/releases/latest/download}
    dest=${CFAS_INSTALL_DIR:-"$HOME/.local/bin"}
    asset=cfas-linux-amd64.tar.gz
    work=$(mktemp -d)
    trap 'rm -rf -- "$work"' EXIT
    trap 'exit 1' HUP INT TERM

    curl -fsSL "$base/SHA256SUMS" -o "$work/SHA256SUMS"
    curl -fsSL "$base/$asset" -o "$work/$asset"
    expected=$(awk -v asset="$asset" '$2 == asset { print $1 }' "$work/SHA256SUMS")
    actual=$(sha256sum "$work/$asset")
    if [ "$expected" != "${actual%% *}" ]; then
        echo "SHA-256 mismatch for $asset." >&2
        return 1
    fi

    tar -xzf "$work/$asset" -C "$work" -- cfas workreg validator
    mkdir -p -- "$dest"
    install -m 755 -- "$work/cfas" "$work/workreg" "$work/validator" "$dest/"
    printf 'Installed CFAS to %s\n' "$dest"
    case ":$PATH:" in
        *:"$dest":*) ;;
        *) printf 'Add %s to PATH before running cfas.\n' "$dest" ;;
    esac
}

main
